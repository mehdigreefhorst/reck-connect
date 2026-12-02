package chats_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestManagerSource_ListsShellAsNothingAndClosedSession(t *testing.T) {
	dir := t.TempDir()
	// The session list hides Claude sessions whose transcript is gone, so
	// the closed chat needs one. HOME is redirected so nothing touches the
	// real ~/.claude.
	t.Setenv("HOME", dir)
	const sid = "11111111-1111-4111-8111-111111111111"
	tdir := filepath.Join(dir, ".claude", "projects", sessions.EncodeCwd(dir))
	if err := os.MkdirAll(tdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tdir, sid+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(dir, "projects.toml")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The store lives outside t.TempDir: a pane's exit handler writes to it
	// asynchronously, and TempDir's strict cleanup fails the test when a
	// write lands mid-removal.
	storeDir, err := os.MkdirTemp("", "chats-sessions-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(storeDir) })
	store, err := sessions.NewStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	mgr := pty.NewManager(
		[]config.Project{{ID: "p1", Name: "P1", Cwd: dir, DefaultPane: "shell", Shell: []string{"/bin/sh"}, Available: true}},
		[]string{"/bin/echo", "placeholder"}, cfg, store)
	t.Cleanup(func() {
		for _, p := range mgr.AllPanes() {
			p.Kill()
			p.WaitForExit(2 * time.Second)
		}
	})
	if _, err := mgr.CreatePane("p1", proto.PaneKindShell, 80, 24); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	if err := store.Upsert("p1", sessions.Entry{
		SessionID: "11111111-1111-4111-8111-111111111111", Name: "old chat", Cwd: dir,
		Kind: proto.PaneKindClaude, CreatedAt: when, LastActiveAt: when,
	}); err != nil {
		t.Fatal(err)
	}

	l := chats.NewManagerLister(mgr, "station")
	cs, err := l.List(chats.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cs) != 1 {
		t.Fatalf("want only the closed Claude session (shell pane is not a chat), got %+v", cs)
	}
	c := cs[0]
	if c.State != proto.ChatStateClosed || c.Name != "old chat" || c.ProjectName != "P1" ||
		c.ID != "station|p1|s:11111111-1111-4111-8111-111111111111" || c.LastActiveAt != when.Format(time.RFC3339) {
		t.Errorf("closed chat: %+v", c)
	}
}
