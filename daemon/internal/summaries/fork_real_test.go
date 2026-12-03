package summaries

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

// TestFork_RealClaude forks a live chat with the real claude binary and
// checks the cache hit and the cleanup. Run on the station only:
//
//	RECK_REAL_CLAUDE=1 RECK_REAL_PID=<pid of a pane's claude> go test ./internal/summaries -run RealClaude -v
//
// The pane's argv and cwd come from /proc/<pid>; RECK_REAL_SESSION and
// RECK_REAL_CWD override the session and the directory.
func TestFork_RealClaude(t *testing.T) {
	if os.Getenv("RECK_REAL_CLAUDE") != "1" {
		t.Skip("set RECK_REAL_CLAUDE=1 (and RECK_REAL_PID) to fork a real chat")
	}
	pid := os.Getenv("RECK_REAL_PID")
	if pid == "" {
		t.Fatal("RECK_REAL_PID is required")
	}
	raw, err := os.ReadFile(filepath.Join("/proc", pid, "cmdline"))
	if err != nil {
		t.Fatal(err)
	}
	argv := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	session := os.Getenv("RECK_REAL_SESSION")
	for i, a := range argv {
		if (a == "--session-id" || a == "--resume" || a == "-r") && i+1 < len(argv) && session == "" {
			session = argv[i+1]
		}
	}
	cwd := os.Getenv("RECK_REAL_CWD")
	if cwd == "" {
		if cwd, err = os.Readlink(filepath.Join("/proc", pid, "cwd")); err != nil {
			t.Fatal(err)
		}
	}
	if session == "" {
		t.Fatal("no session id in the pane's argv; set RECK_REAL_SESSION")
	}
	projects, err := sessions.DefaultClaudeProjectsDir()
	if err != nil {
		t.Fatal(err)
	}
	transcript := filepath.Join(projects, sessions.EncodeCwd(cwd), session+".jsonl")
	if _, err := os.Stat(transcript); err != nil {
		t.Fatalf("transcript: %v", err)
	}
	history := filepath.Join(filepath.Dir(projects), "history.jsonl")
	projDir := filepath.Dir(transcript)
	envDir := filepath.Join(filepath.Dir(projects), "session-env")
	beforeProj, beforeEnv := names(t, projDir), names(t, envDir)
	beforeHist, _ := os.ReadFile(history)

	// Each guard combination forks once, so the cache cost of each guard
	// shows. RECK_REAL_VARIANTS=all runs every one; by default only the
	// production one (both guards).
	type variant struct {
		name           string
		noMode, noHook bool
	}
	known := map[string]variant{
		"none": {"no guards", true, true}, "mode": {"permission mode", false, true},
		"hook": {"deny hook", true, false}, "both": {"both guards", false, false},
	}
	// RECK_REAL_VARIANTS is a comma list run in order, e.g.
	// none,none,hook,none,mode: a repeat of "none" warms the cache with
	// the pane's own prefix, so the next variant shows what it changes.
	variants := []variant{known["both"]}
	if list := os.Getenv("RECK_REAL_VARIANTS"); list != "" {
		variants = nil
		for _, name := range strings.Split(list, ",") {
			v, ok := known[strings.TrimSpace(name)]
			if !ok {
				t.Fatalf("unknown variant %q", name)
			}
			variants = append(variants, v)
		}
	}
	production := DefaultForkGuards()
	for _, vr := range variants {
		f := &Forker{
			StateFile:        filepath.Join(t.TempDir(), "forks.json"),
			NoPermissionMode: vr.noMode,
			NoDenyHook:       vr.noHook,
			Spawn: func(argv []string, cwd string, env []string) (Proc, error) {
				return pty.SpawnDetached(argv, cwd, env, 120, 40)
			},
		}
		start := time.Now()
		res, err := f.Run(context.Background(), ForkRequest{
			PaneArgv: argv, Cwd: cwd, Env: pty.ForkEnv(), SessionID: session,
			Model: LastModel(transcript), ProjectsDir: projects, HistoryPath: history,
		})
		if err != nil {
			t.Errorf("%s: fork: %v", vr.name, err)
			continue
		}
		total := res.CacheRead + res.InputTokens + res.CacheWrite
		t.Logf("%s: answered in %s: cache read %d, input %d, cache write %d (%.1f%% from cache)", vr.name,
			time.Since(start).Round(100*time.Millisecond), res.CacheRead, res.InputTokens, res.CacheWrite,
			100*float64(res.CacheRead)/float64(max(total, 1)))
		t.Logf("%s: summary:\n%s", vr.name, res.Text)
		if strings.TrimSpace(res.Text) == "" {
			t.Errorf("%s: no answer", vr.name)
		}
		if vr.noMode == production.NoPermissionMode && vr.noHook == production.NoDenyHook && float64(res.CacheRead) <= 0.9*float64(total) {
			t.Errorf("%s: cache read %d of %d: under 90%%", vr.name, res.CacheRead, total)
		}
	}
	if got := names(t, projDir); !equal(got, beforeProj) {
		t.Errorf("fork files left in %s: before %v, after %v", projDir, beforeProj, got)
	}
	if got := names(t, envDir); !equal(got, beforeEnv) {
		t.Errorf("session-env left: before %v, after %v", beforeEnv, got)
	}
	afterHist, _ := os.ReadFile(history)
	if bytes.Contains(afterHist[min(len(beforeHist), len(afterHist)):], []byte(SummaryPrompt[:40])) {
		t.Error("the fork's request is still in history.jsonl")
	}
}

func names(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	sort.Strings(out)
	return out
}

func equal(a, b []string) bool { return strings.Join(a, "\x00") == strings.Join(b, "\x00") }
