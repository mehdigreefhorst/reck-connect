package hooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool/spooltest"
)

// Phase 5: the real hook and statusline scripts spool a failed POST when,
// and only when, the pane env names a spool (holder panes).

const testPane = "p_0123456789ab"

func spoolEnv(t *testing.T, url string) (spooltest.Env, string) {
	t.Helper()
	dir := hookspool.Dir(spooltest.HolderDir(t))
	path := filepath.Join(dir, testPane+".jsonl")
	return spooltest.Env{PaneID: testPane, ProjectID: "proj1", DaemonURL: url, Spool: path}, path
}

func TestHookScript_failedPostIsSpooled(t *testing.T) {
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-claude-hook.sh", hookShimContent)
	env, path := spoolEnv(t, spooltest.ClosedURL(t))
	if d := spooltest.Run(t, script, env, `{"session_id":"s1","hook_event_name":"Stop"}`, "stop"); d > 5*time.Second {
		t.Fatalf("hook took %v", d)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("no spool: %v", err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("spool mode = %v, want 0600", fi.Mode().Perm())
	}
	di, _ := os.Stat(filepath.Dir(path))
	if di.Mode().Perm() != 0o700 {
		t.Fatalf("spool dir mode = %v, want 0700", di.Mode().Perm())
	}
	got, err := hookspool.Take(filepath.Dir(path), testPane)
	if err != nil || got.Skipped != 0 || len(got.Entries) != 1 {
		t.Fatalf("Take = %+v, %v", got, err)
	}
	e := got.Entries[0]
	if e.Route != hookspool.RouteAgentEvent || e.Kind != "stop" || e.Agent != "claude-code" {
		t.Fatalf("entry = %+v", e)
	}
	if !spooltest.Signed(e) {
		t.Fatal("spooled signature does not match the spooled body")
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(e.Body), &body); err != nil || body["project_id"] != "proj1" || body["session_id"] != "s1" {
		t.Fatalf("body = %s (%v)", e.Body, err)
	}
	if now := time.Now().UnixMilli(); e.AtMs > now || e.AtMs < now-10_000 {
		t.Fatalf("at_ms = %d, now %d", e.AtMs, now)
	}
}

// Switch off: no RECK_EVENT_SPOOL, so a failed POST is dropped as before
// and nothing is written anywhere.
func TestHookScript_noSpoolWithoutTheEnv(t *testing.T) {
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-claude-hook.sh", hookShimContent)
	env, path := spoolEnv(t, spooltest.ClosedURL(t))
	holderDir := filepath.Dir(filepath.Dir(path))
	env.Spool = ""
	spooltest.Run(t, script, env, `{}`, "stop")
	if ents, _ := os.ReadDir(holderDir); len(ents) != 0 {
		t.Fatalf("holder dir written with the switch off: %v", ents)
	}
}

// A POST that succeeds is sent exactly as before and never spooled.
func TestHookScript_successfulPostNotSpooled(t *testing.T) {
	spooltest.Require(t)
	var (
		mu  sync.Mutex
		got []*http.Request
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, r)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	script := spooltest.WriteScript(t, "reck-claude-hook.sh", hookShimContent)
	env, path := spoolEnv(t, srv.URL)
	spooltest.Run(t, script, env, `{}`, "user_prompt")
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].URL.Path != "/panes/"+testPane+"/agent-event" || got[0].URL.Query().Get("kind") != "user_prompt" ||
		got[0].Header.Get("X-Reck-Hook-Sig") == "" {
		t.Fatalf("requests = %+v", got)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("spooled after a successful POST: %v", err)
	}
}

// The spool stays bounded: at the cap usage samples go first, then the
// oldest events; the new event is always kept.
func TestHookScript_spoolIsCapped(t *testing.T) {
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-claude-hook.sh", hookShimContent)
	env, path := spoolEnv(t, spooltest.ClosedURL(t))
	if err := hookspool.EnsureDir(filepath.Dir(path)); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	mk := func(route, kind, nonce string, at int64, pad int) {
		e := hookspool.Entry{V: 1, AtMs: at, PaneID: testPane, Route: route, Kind: kind, Agent: "claude-code",
			Path: "/panes/" + testPane + "/" + route, Body: `{"project_id":"proj1","pad":"` + strings.Repeat("x", pad) + `"}`,
			Sig: strings.Repeat("a", 64), Ts: "1", Nonce: nonce}
		b, _ := json.Marshal(e)
		buf.Write(append(b, '\n'))
	}
	mk(hookspool.RouteAgentEvent, "user_prompt", "oldest", 1, 100)
	for i := 0; buf.Len() < hookspool.MaxFileBytes-2000; i++ {
		mk(hookspool.RouteUsageSample, "", fmt.Sprintf("u%d", i), int64(2+i), 4000)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	spooltest.Run(t, script, env, `{"pad":"`+strings.Repeat("z", 3000)+`"}`, "stop")
	fi, _ := os.Stat(path)
	if fi.Size() > hookspool.MaxFileBytes {
		t.Fatalf("spool is %d bytes, cap %d", fi.Size(), hookspool.MaxFileBytes)
	}
	got, err := hookspool.Take(filepath.Dir(path), testPane)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	usage := 0
	for _, e := range got.Entries {
		if e.Route == hookspool.RouteUsageSample {
			usage++
			continue
		}
		kinds = append(kinds, e.Kind)
	}
	if strings.Join(kinds, ",") != "user_prompt,stop" || usage != 1 {
		t.Fatalf("after the cap: events %v, %d usage samples; want user_prompt,stop and the newest sample", kinds, usage)
	}
}

// An event too large for one spool line is dropped; the hook still exits 0.
func TestHookScript_oversizedEventNotSpooled(t *testing.T) {
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-claude-hook.sh", hookShimContent)
	env, path := spoolEnv(t, spooltest.ClosedURL(t))
	spooltest.Run(t, script, env, `{"out":"`+strings.Repeat("y", hookspool.MaxLineBytes)+`"}`, "post_tool")
	if fi, err := os.Stat(path); err == nil && fi.Size() > 0 {
		t.Fatalf("oversized event spooled (%d bytes)", fi.Size())
	}
}

// A spool dir others can write to (or a symlink) is not used.
func TestHookScript_unsafeSpoolDirNotUsed(t *testing.T) {
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-claude-hook.sh", hookShimContent)
	env, path := spoolEnv(t, spooltest.ClosedURL(t))
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Dir(path), 0o777); err != nil {
		t.Fatal(err)
	}
	spooltest.Run(t, script, env, `{}`, "stop")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("spooled into a world-writable dir: %v", err)
	}
}

// Hooks firing while the daemon drains: every event is taken exactly once.
func TestHookScript_concurrentHooksAndDrain(t *testing.T) {
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-claude-hook.sh", hookShimContent)
	env, path := spoolEnv(t, spooltest.ClosedURL(t))
	dir := filepath.Dir(path)
	const n = 16
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			spooltest.Run(t, script, env, fmt.Sprintf(`{"i":%d}`, i), "pre_tool")
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	seen := map[string]int{}
	drain := func() {
		got, err := hookspool.Take(dir, testPane)
		if err != nil {
			t.Error(err)
		}
		for _, e := range got.Entries {
			seen[e.Body]++
		}
	}
	for running := true; running; {
		select {
		case <-done:
			running = false
		case <-time.After(15 * time.Millisecond):
		}
		drain()
	}
	drain()
	if len(seen) != n {
		t.Fatalf("took %d distinct events, want %d", len(seen), n)
	}
	for b, c := range seen {
		if c != 1 {
			t.Fatalf("event %s taken %d times", b, c)
		}
	}
}

func TestStatusLineScript_failedForwardIsSpooled(t *testing.T) {
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-statusline.sh", statusLineShimContent)
	env, path := spoolEnv(t, spooltest.ClosedURL(t))
	spooltest.Run(t, script, env, `{"session_id":"s1","model":{"display_name":"Opus"}}`)
	spooltest.WaitFile(t, path, 10*time.Second)
	got, err := hookspool.Take(filepath.Dir(path), testPane)
	if err != nil || len(got.Entries) != 1 {
		t.Fatalf("Take = %+v, %v", got, err)
	}
	e := got.Entries[0]
	if e.Route != hookspool.RouteUsageSample || e.Kind != "" || e.Agent != "claude-code" || !spooltest.Signed(e) {
		t.Fatalf("entry = %+v", e)
	}
}

func TestStatusLineScript_noSpoolWithoutTheEnv(t *testing.T) {
	spooltest.Require(t)
	script := spooltest.WriteScript(t, "reck-statusline.sh", statusLineShimContent)
	env, path := spoolEnv(t, spooltest.ClosedURL(t))
	holderDir := filepath.Dir(filepath.Dir(path))
	env.Spool = ""
	spooltest.Run(t, script, env, `{"session_id":"s1"}`)
	time.Sleep(3 * time.Second) // the forward runs in the background
	if ents, _ := os.ReadDir(holderDir); len(ents) != 0 {
		t.Fatalf("holder dir written with the switch off: %v", ents)
	}
}

// The spool block is the same in every Reck hook script.
func TestSpoolBlock_identicalInEveryScript(t *testing.T) {
	codex, err := os.ReadFile(filepath.Join("..", "codexhooks", "reck-codex-hook.sh"))
	if err != nil {
		t.Fatal(err)
	}
	block := func(name string, b []byte) string {
		s := string(b)
		i := strings.Index(s, "# --- reck-spool v1 begin")
		j := strings.Index(s, "# --- reck-spool v1 end ---")
		if i < 0 || j < i {
			t.Fatalf("%s has no spool block", name)
		}
		return s[i:j]
	}
	want := block("hook", hookShimContent)
	if block("statusline", statusLineShimContent) != want || block("codex", codex) != want {
		t.Fatal("spool blocks differ between the scripts")
	}
}
