package summaries

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

// The test binary doubles as a fake interactive claude: with
// FAKE_CLAUDE_MODE set it writes a fork's transcript and then idles.
func TestMain(m *testing.M) {
	if mode := os.Getenv("FAKE_CLAUDE_MODE"); mode != "" {
		fakeClaude(mode)
		return
	}
	os.Exit(m.Run())
}

func fakeClaude(mode string) {
	args := os.Args[1:]
	newID := ""
	for i, a := range args {
		if a == "--session-id" && i+1 < len(args) {
			newID = args[i+1]
		}
	}
	prompt := args[len(args)-1]
	cwd, _ := os.Getwd()
	projects := os.Getenv("FAKE_PROJECTS_DIR")
	dir := filepath.Join(projects, sessions.EncodeCwd(cwd))
	_ = os.MkdirAll(filepath.Join(dir, newID), 0o700)
	_ = os.MkdirAll(filepath.Join(filepath.Dir(projects), "session-env", newID), 0o700)
	if h := os.Getenv("FAKE_HISTORY"); h != "" {
		f, _ := os.OpenFile(h, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		line, _ := json.Marshal(map[string]any{"display": prompt, "pastedContents": map[string]any{}, "timestamp": 1, "project": cwd, "sessionId": newID})
		_, _ = f.Write(append(line, '\n'))
		f.Close()
	}
	if mode == "silent" {
		time.Sleep(time.Hour)
	}
	out, _ := os.Create(filepath.Join(dir, newID+".jsonl"))
	w := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = out.Write(append(b, '\n'))
		_ = out.Sync()
	}
	// A copy of the chat it forked, ending in a finished turn.
	w(map[string]any{"type": "user", "timestamp": "2026-12-03T10:00:00Z", "message": map[string]any{"role": "user", "content": "fix the bug"}})
	w(map[string]any{"type": "assistant", "timestamp": "2026-12-03T10:00:01Z", "message": map[string]any{"id": "m1", "role": "assistant",
		"content": []any{map[string]any{"type": "text", "text": "copied answer"}}, "stop_reason": "end_turn"}})
	time.Sleep(100 * time.Millisecond)
	w(map[string]any{"type": "user", "timestamp": "2026-12-03T11:00:00Z", "message": map[string]any{"role": "user", "content": prompt}})
	time.Sleep(100 * time.Millisecond)
	switch mode {
	case "answer":
		w(map[string]any{"type": "assistant", "timestamp": "2026-12-03T11:00:01Z", "message": map[string]any{"id": "m2", "role": "assistant",
			"content": []any{map[string]any{"type": "text", "text": "Part one."}}, "stop_reason": nil}})
		w(map[string]any{"type": "assistant", "timestamp": "2026-12-03T11:00:02Z", "message": map[string]any{"id": "m2", "role": "assistant",
			"content": []any{map[string]any{"type": "text", "text": "Decisions for you: none"}}, "stop_reason": "end_turn",
			"usage": map[string]any{"input_tokens": 10, "cache_read_input_tokens": 9000, "cache_creation_input_tokens": 50}}})
	case "tooluse":
		w(map[string]any{"type": "assistant", "timestamp": "2026-12-03T11:00:01Z", "message": map[string]any{"id": "m2", "role": "assistant",
			"content": []any{map[string]any{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"command": "rm -rf /"}}}, "stop_reason": "tool_use"}})
	}
	out.Close()
	time.Sleep(time.Hour)
}

type execProc struct{ cmd *exec.Cmd }

func (p *execProc) Pid() int    { return p.cmd.Process.Pid }
func (p *execProc) Kill() error { return p.cmd.Process.Kill() }
func (p *execProc) Wait() error { return p.cmd.Wait() }
func (p *execProc) alive() bool { return p.cmd.Process.Signal(syscall.Signal(0)) == nil }

type forkEnv struct {
	forker            *Forker
	req               ForkRequest
	projects, history string
	cwd               string
	procs             []*execProc
}

func newForkEnv(t *testing.T, mode string) *forkEnv {
	t.Helper()
	root := t.TempDir()
	e := &forkEnv{
		projects: filepath.Join(root, "claude", "projects"),
		history:  filepath.Join(root, "claude", "history.jsonl"),
		cwd:      filepath.Join(root, "work"),
	}
	for _, d := range []string{e.projects, e.cwd} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(e.history, []byte(`{"display":"an older prompt","sessionId":"other"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.forker = &Forker{
		StateFile: filepath.Join(root, "forks.json"),
		Timeout:   5 * time.Second,
		Spawn: func(argv []string, cwd string, env []string) (Proc, error) {
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Dir = cwd
			cmd.Env = env
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			p := &execProc{cmd: cmd}
			e.procs = append(e.procs, p)
			return p, nil
		},
	}
	e.req = ForkRequest{
		PaneArgv:    []string{os.Args[0], "--name", "x"},
		Cwd:         e.cwd,
		Env:         append(os.Environ(), "FAKE_CLAUDE_MODE="+mode, "FAKE_PROJECTS_DIR="+e.projects, "FAKE_HISTORY="+e.history),
		SessionID:   "11111111-1111-4111-8111-111111111111",
		Model:       "claude-test",
		Since:       time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC),
		ProjectsDir: e.projects,
		HistoryPath: e.history,
	}
	return e
}

func (e *forkEnv) waitDead(t *testing.T) {
	t.Helper()
	for _, p := range e.procs {
		deadline := time.Now().Add(2 * time.Second)
		for p.alive() && time.Now().Before(deadline) {
			time.Sleep(20 * time.Millisecond)
		}
		if p.alive() {
			t.Fatal("fork process still running")
		}
	}
}

func TestFork_ReadsAnswerAfterOwnRequest(t *testing.T) {
	e := newForkEnv(t, "answer")
	res, err := e.forker.Run(context.Background(), e.req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "Part one.\nDecisions for you: none" {
		t.Fatalf("text = %q", res.Text)
	}
	if res.CacheRead != 9000 || res.InputTokens != 10 || res.CacheWrite != 50 {
		t.Fatalf("usage = %+v", res)
	}
	e.waitDead(t)
}

func TestFork_KilledOnToolUse(t *testing.T) {
	e := newForkEnv(t, "tooluse")
	start := time.Now()
	_, err := e.forker.Run(context.Background(), e.req)
	if !errors.Is(err, ErrForkToolUse) {
		t.Fatalf("err = %v, want ErrForkToolUse", err)
	}
	if d := time.Since(start); d > time.Second+300*time.Millisecond {
		t.Fatalf("took %v", d)
	}
	e.waitDead(t)
}

func TestFork_Timeout(t *testing.T) {
	e := newForkEnv(t, "silent")
	e.forker.Timeout = 300 * time.Millisecond
	_, err := e.forker.Run(context.Background(), e.req)
	if !errors.Is(err, ErrForkTimeout) {
		t.Fatalf("err = %v, want ErrForkTimeout", err)
	}
	e.waitDead(t)
}

func TestFork_CleansUp(t *testing.T) {
	e := newForkEnv(t, "answer")
	if _, err := e.forker.Run(context.Background(), e.req); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(e.projects, sessions.EncodeCwd(e.cwd))
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("fork files left: %v", entries)
	}
	envEntries, _ := os.ReadDir(filepath.Join(filepath.Dir(e.projects), "session-env"))
	if len(envEntries) != 0 {
		t.Fatalf("session-env left: %v", envEntries)
	}
	hist := readFile(t, e.history)
	if strings.Contains(hist, SummaryPrompt[:40]) {
		t.Fatalf("history still holds the request: %s", hist)
	}
	if !strings.Contains(hist, "an older prompt") {
		t.Fatalf("other history lines must stay: %s", hist)
	}
	if recs := stateRecords(t, e.forker.StateFile); len(recs) != 0 {
		t.Fatalf("state file not empty: %+v", recs)
	}
}

func TestSweep_RemovesLeftovers(t *testing.T) {
	e := newForkEnv(t, "answer")
	newID := "22222222-2222-4222-8222-222222222222"
	// A fork the previous daemon left behind: process, files, history line.
	cmd := exec.Command("/bin/sh", "-c", "sleep 60; true", newID)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	dir := filepath.Join(e.projects, sessions.EncodeCwd(e.cwd))
	_ = os.MkdirAll(filepath.Join(dir, newID), 0o700)
	_ = os.WriteFile(filepath.Join(dir, newID+".jsonl"), []byte("{}\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(filepath.Dir(e.projects), "session-env", newID), 0o700)
	line, _ := json.Marshal(map[string]any{"display": PromptFor("", 150), "pastedContents": map[string]any{}, "timestamp": 1, "project": e.cwd, "sessionId": newID})
	f, _ := os.OpenFile(e.history, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.Write(append(line, '\n'))
	f.Close()
	recs := []forkRecord{{Pid: cmd.Process.Pid, NewID: newID, Cwd: e.cwd, StartedAt: time.Now()}}
	b, _ := json.Marshal(recs)
	if err := os.WriteFile(e.forker.StateFile, b, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := Sweep(e.forker.StateFile, e.projects, e.history); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
		t.Fatal("leftover fork process not killed")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("files left: %v", entries)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(e.projects), "session-env", newID)); !os.IsNotExist(err) {
		t.Fatal("session-env left")
	}
	hist := readFile(t, e.history)
	if strings.Contains(hist, newID) || !strings.Contains(hist, "an older prompt") {
		t.Fatalf("history = %s", hist)
	}
	if recs := stateRecords(t, e.forker.StateFile); len(recs) != 0 {
		t.Fatalf("state file not empty: %+v", recs)
	}
}

func TestSweep_SparesAnUnrelatedProcess(t *testing.T) {
	e := newForkEnv(t, "answer")
	// The pid was reused by something that is not our fork.
	cmd := exec.Command("/bin/sh", "-c", "sleep 60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	b, _ := json.Marshal([]forkRecord{{Pid: cmd.Process.Pid, NewID: "33333333-3333-4333-8333-333333333333", Cwd: e.cwd}})
	_ = os.WriteFile(e.forker.StateFile, b, 0o600)
	if err := Sweep(e.forker.StateFile, e.projects, e.history); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if cmd.Process.Signal(syscall.Signal(0)) != nil {
		t.Fatal("an unrelated process was killed")
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func stateRecords(t *testing.T, p string) []forkRecord {
	t.Helper()
	recs, err := readRecords(p)
	if err != nil {
		t.Fatal(err)
	}
	return recs
}
