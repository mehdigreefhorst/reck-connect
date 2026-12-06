package pty

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLaunchPermissionMode(t *testing.T) {
	cases := []struct {
		argv []string
		want string
	}{
		{[]string{"claude", "--resume", "x"}, "default"},
		{[]string{"claude", "--dangerously-skip-permissions", "--resume", "x"}, "bypassPermissions"},
		{[]string{"claude", "--permission-mode", "plan"}, "plan"},
		{[]string{"claude", "--permission-mode=acceptEdits"}, "acceptEdits"},
	}
	for _, c := range cases {
		if got := launchPermissionMode(c.argv, "", ""); got != c.want {
			t.Fatalf("%v: mode = %q, want %q", c.argv, got, c.want)
		}
	}
	// No flag: the settings' defaultMode, the project's over the user's.
	home, cwd := t.TempDir(), t.TempDir()
	write := func(path, body string) {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "settings.json"), `{"permissions":{"defaultMode":"auto"}}`)
	if got := launchPermissionMode([]string{"claude"}, home, cwd); got != "auto" {
		t.Fatalf("user settings: mode = %q", got)
	}
	write(filepath.Join(cwd, ".claude", "settings.local.json"), `{"permissions":{"defaultMode":"acceptEdits"}}`)
	if got := launchPermissionMode([]string{"claude"}, home, cwd); got != "acceptEdits" {
		t.Fatalf("local settings: mode = %q", got)
	}
}

// Review N3: each mode this run used is compared with the one a wake
// starts with.
func TestSessionState_permissionModeAgainstLaunch(t *testing.T) {
	started := time.Now().Add(-time.Hour)
	at := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano)
	one := func(mode string) string {
		return `{"timestamp":"` + at + `","type":"user","message":{"content":"hi"}}` + "\n" +
			`{"type":"permission-mode","permissionMode":"` + mode + `"}` + "\n"
	}
	scan := func(body string) sessionScan {
		r, err := scanSessionState(strings.NewReader(body), started, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if why := scan(one("plan")).hold("default"); !strings.Contains(why, "permission mode") {
		t.Fatalf("plan in a default launch: hold = %q", why)
	}
	if why := scan(one("bypassPermissions")).hold("bypassPermissions"); why != "" {
		t.Fatalf("an orchestrator's bypass: hold = %q", why)
	}
	// Review N1: the first prompt of this run is found.
	r := scan(one("default"))
	if r.firstPrompt.IsZero() || r.firstPrompt.Format(time.RFC3339Nano) != at {
		t.Fatalf("first prompt = %v, want %s", r.firstPrompt, at)
	}
	before := `{"timestamp":"` + started.Add(-time.Minute).UTC().Format(time.RFC3339Nano) + `","type":"user","message":{"content":"old"}}` + "\n"
	if r := scan(before); !r.firstPrompt.IsZero() {
		t.Fatalf("a prompt before this run counted: %v", r.firstPrompt)
	}
}

// Review N4: the scan is cached by path, size, mtime and the run's start.
func TestSessionState_cached(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"user"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var c transcriptScanCache
	started := time.Now().Add(-time.Hour)
	n0 := transcriptScans.Load()
	for i := 0; i < 3; i++ {
		if _, err := c.scan(path, started, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	if d := transcriptScans.Load() - n0; d != 1 {
		t.Fatalf("scans = %d, want 1 (cached)", d)
	}
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	_, _ = f.WriteString(`{"type":"user"}` + "\n")
	_ = f.Close()
	if _, err := c.scan(path, started, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.scan(path, started.Add(time.Second), time.Now()); err != nil {
		t.Fatal(err)
	}
	if d := transcriptScans.Load() - n0; d != 3 {
		t.Fatalf("scans = %d, want 3 (new size, new start)", d)
	}
}

// Review N5: subagent writes stay right through the cache, the write
// to an older file included.
func TestNewestSubagentWrite_cachedAndRight(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s.jsonl")
	sub := filepath.Join(dir, "s", "subagents")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(sub, "agent-a.jsonl"), filepath.Join(sub, "agent-b.jsonl")
	t1, t2, t3 := time.Now().Add(-3*time.Hour), time.Now().Add(-2*time.Hour), time.Now().Add(-time.Hour)
	for _, f := range []string{a, b} {
		if err := os.WriteFile(f, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Chtimes(a, t1, t1)
	_ = os.Chtimes(b, t2, t2)
	if got := newestSubagentWrite(path); !got.Equal(t2) {
		t.Fatalf("newest = %v, want %v", got, t2)
	}
	reads := subagentDirReads.Load()
	_ = os.Chtimes(a, t3, t3) // the older one is written again
	if got := newestSubagentWrite(path); !got.Equal(t3) {
		t.Fatalf("after a write to the older file: newest = %v, want %v", got, t3)
	}
	if d := subagentDirReads.Load() - reads; d != 0 {
		t.Fatalf("dir read %d times, want 0 (listing cached)", d)
	}
}
