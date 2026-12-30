package orchestrator

import (
	"encoding/json"
	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

type env struct {
	mgr    *pty.Manager
	store  *sessions.Store
	root   string
	home   string
	cfg    string
	starts string
	ctl    *Controller
	// db is set when the env keeps its state in reck.db
	// (RECK_ORCH_BACKEND=db runs every test that way).
	db *db.DB

	makeMgr func() *pty.Manager
}

// newEnv builds a manager whose "claude" prints its argv and the two
// environment variables under test, records the start, then behaves like cat.
func newEnv(t *testing.T) *env {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DAEMON_TOKEN", "daemon-secret-must-not-leak")
	cfg := filepath.Join(home, "projects.toml")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	storeDir, err := os.MkdirTemp("", "orch-sessions-*")
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp("", "orch-root-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(storeDir); _ = os.RemoveAll(root) })
	store, err := sessions.NewStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(home, "proj")
	if err := os.MkdirAll(proj, 0o755); err != nil {
		t.Fatal(err)
	}
	starts := filepath.Join(home, "starts")
	// A start whose argv holds BADMODEL exits at once, like Claude given a
	// flag value it refuses.
	script := `case "$*" in *BADMODEL*) echo x >> '` + starts + `'; exit 1;; esac; printf 'ARGS:%s\n' "$*"; printf 'ENV:%s|%s\n' "$RECK_ORCH_TOKEN" "${DAEMON_TOKEN-unset}"; echo x >> '` + starts + `'; exec cat`
	e := &env{store: store, root: root, home: home, cfg: cfg, starts: starts,
		makeMgr: func() *pty.Manager {
			return pty.NewManagerFromConfig(pty.ManagerConfig{
				Projects:   []config.Project{{ID: "p1", Name: "P1", Cwd: proj, Shell: []string{"/bin/sh"}}},
				ClaudeCmd:  []string{"/bin/sh", "-c", script, "--"},
				ConfigPath: cfg,
				Sessions:   store,
			})
		}}
	if os.Getenv("RECK_ORCH_BACKEND") == "db" {
		e.db = openTestDB(t)
	}
	e.mgr = e.newManager(t)
	e.ctl = e.newController(t)
	return e
}

// newManager is a daemon run's manager on the env's state; its panes are
// killed when the test ends.
func (e *env) newManager(t *testing.T) *pty.Manager {
	t.Helper()
	mgr := e.makeMgr()
	t.Cleanup(func() {
		for _, p := range mgr.AllPanes() {
			p.Kill()
			p.WaitForExit(2 * time.Second)
		}
	})
	return mgr
}

func (e *env) newController(t *testing.T) *Controller {
	t.Helper()
	c, err := New(Config{Manager: e.mgr, Root: e.root, DaemonURL: "http://127.0.0.1:7315", HookCommand: "/opt/reck/reck-stationd", Machine: "station", DB: e.db})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (e *env) startCount(t *testing.T) int {
	t.Helper()
	b, err := os.ReadFile(e.starts)
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(b), "x")
}

func waitOutput(t *testing.T, p *pty.Pane, needle string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		out := string(p.ReplayTail(1 << 16))
		if strings.Contains(out, needle) {
			return out
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pane never printed %q; got %q", needle, p.ReplayTail(1<<16))
	return ""
}

func TestEnsure_WritesFilesOnceAndStarts(t *testing.T) {
	e := newEnv(t)
	if e.startCount(t) != 0 {
		t.Fatal("New must not start a process")
	}
	if e.ctl.Folder() != filepath.Join(e.root, ".orchestrator") {
		t.Fatalf("folder = %q", e.ctl.Folder())
	}
	pane, err := e.ctl.Ensure(100, 30)
	if err != nil {
		t.Fatal(err)
	}
	if pane.ProjectID != ProjectID || pane.Kind != proto.PaneKindClaude {
		t.Fatalf("pane: %s %s", pane.ProjectID, pane.Kind)
	}
	md, err := os.ReadFile(filepath.Join(e.ctl.Folder(), "CLAUDE.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"## Projects", "## How I work", "## How I want things handled"} {
		if !strings.Contains(string(md), h) {
			t.Errorf("CLAUDE.md lacks heading %q", h)
		}
	}

	var settings struct {
		Hooks struct {
			PreToolUse []struct {
				Matcher string `json:"matcher"`
				Hooks   []struct {
					Type    string `json:"type"`
					Command string `json:"command"`
				} `json:"hooks"`
			} `json:"PreToolUse"`
		} `json:"hooks"`
	}
	raw, err := os.ReadFile(filepath.Join(e.ctl.Folder(), ".claude", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &settings); err != nil {
		t.Fatal(err)
	}
	pre := settings.Hooks.PreToolUse
	if len(pre) != 1 || pre[0].Matcher != "Edit|Write|MultiEdit|NotebookEdit" || len(pre[0].Hooks) != 1 || pre[0].Hooks[0].Type != "command" {
		t.Fatalf("PreToolUse hook: %s", raw)
	}
	wantCmd := `'/opt/reck/reck-stationd' orchestrator-pre-edit-hook '` + e.ctl.Folder() + `'`
	if pre[0].Hooks[0].Command != wantCmd {
		t.Errorf("hook command = %q, want %q", pre[0].Hooks[0].Command, wantCmd)
	}

	mcp, err := os.ReadFile(filepath.Join(e.ctl.Folder(), "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var gotMCP, wantMCP any
	_ = json.Unmarshal(mcp, &gotMCP)
	_ = json.Unmarshal([]byte(`{"mcpServers":{"reck":{"type":"http","url":"http://127.0.0.1:7315/orchestrator/mcp","headers":{"Authorization":"Bearer ${RECK_ORCH_TOKEN}"}}}}`), &wantMCP)
	g, _ := json.Marshal(gotMCP)
	w, _ := json.Marshal(wantMCP)
	if string(g) != string(w) {
		t.Errorf("mcp.json = %s, want %s", g, w)
	}
	if strings.Contains(string(mcp), e.ctl.Token()) {
		t.Error("mcp.json must reference the token by variable, not contain it")
	}

	out := waitOutput(t, pane, "ENV:")
	for _, want := range []string{"--dangerously-skip-permissions", "--mcp-config " + filepath.Join(e.ctl.Folder(), "mcp.json"), "--append-system-prompt"} {
		if !strings.Contains(out, want) {
			t.Errorf("argv lacks %q: %s", want, out)
		}
	}
	if len(e.ctl.Token()) < 32 {
		t.Errorf("token too short: %d", len(e.ctl.Token()))
	}
	if !strings.Contains(out, "ENV:"+e.ctl.Token()+"|unset") {
		t.Errorf("child must get RECK_ORCH_TOKEN and no DAEMON_TOKEN: %s", out)
	}
	if got, ok := e.ctl.Pane(); !ok || got.ID != pane.ID {
		t.Error("Pane() must return the running pane")
	}
}

func TestEnsure_NeverOverwritesClaudeMd(t *testing.T) {
	e := newEnv(t)
	if _, err := e.ctl.Ensure(80, 24); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.ctl.Folder(), "CLAUDE.md")
	const mine = "# mine\nI like short answers.\n"
	if err := os.WriteFile(path, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ctl.Ensure(80, 24); err != nil {
		t.Fatal(err)
	}
	if _, err := e.newController(t).Ensure(80, 24); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != mine {
		t.Fatalf("CLAUDE.md was overwritten: %q", got)
	}
}

func TestEnsure_Idempotent(t *testing.T) {
	e := newEnv(t)
	ids := make([]string, 10)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			p, err := e.ctl.Ensure(80, 24)
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = p.ID
		}(i)
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id != ids[0] {
			t.Fatalf("concurrent Ensure returned different panes: %v", ids)
		}
	}
	p, _ := e.ctl.Pane()
	waitOutput(t, p, "ENV:")
	if n := e.startCount(t); n != 1 {
		t.Fatalf("want one process start, got %d", n)
	}
	if n := len(e.mgr.PanesInProject(ProjectID)); n != 1 {
		t.Fatalf("want one pane, got %d", n)
	}
}

// writeTranscript gives a session a non-empty transcript, as Claude would
// after the first message; a session without one is restarted fresh.
func (e *env) writeTranscript(t *testing.T, c *Controller, sid string) string {
	t.Helper()
	return e.writeTranscriptIn(t, c.Folder(), sid)
}

func (e *env) writeTranscriptIn(t *testing.T, cwd, sid string) string {
	t.Helper()
	dir := filepath.Join(e.home, ".claude", "projects", sessions.EncodeCwd(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, sid+".jsonl")
	if err := os.WriteFile(p, []byte(`{"type":"user","message":{"role":"user","content":"hi"}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEnsure_ResumesStoredSession(t *testing.T) {
	e := newEnv(t)
	first, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := first.CurrentSession()
	waitOutput(t, first, "ENV:")
	e.writeTranscript(t, e.ctl, sid)
	first.Kill()
	first.WaitForExit(2 * time.Second)

	second, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if second.ID == first.ID {
		t.Fatal("an exited pane must be replaced")
	}
	out := waitOutput(t, second, "ENV:")
	if !strings.Contains(out, "--resume "+sid) {
		t.Fatalf("want --resume %s, got %s", sid, out)
	}
	if got, _ := second.CurrentSession(); got != sid {
		t.Fatalf("session = %s, want %s", got, sid)
	}
	if n := len(e.mgr.PanesInProject(ProjectID)); n != 1 {
		t.Fatalf("the dead pane must be gone; have %d panes", n)
	}
}

func TestReset_StartsFresh(t *testing.T) {
	e := newEnv(t)
	first, _ := e.ctl.Ensure(80, 24)
	sid, _ := first.CurrentSession()
	waitOutput(t, first, "ENV:")
	transcript := e.writeTranscript(t, e.ctl, sid)
	if err := e.ctl.Reset(); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.ctl.Pane(); ok {
		t.Fatal("Reset must close the pane")
	}
	second, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	out := waitOutput(t, second, "ENV:")
	if got, _ := second.CurrentSession(); got == sid || got == "" {
		t.Fatalf("want a new session id, got %q", got)
	}
	if strings.Contains(out, "--resume") {
		t.Fatalf("a reset conversation must not resume: %s", out)
	}
	if _, err := os.Stat(transcript); err != nil {
		t.Fatalf("the old transcript must be left alone: %v", err)
	}
}

func TestToken_StableAcrossControllers(t *testing.T) {
	e := newEnv(t)
	if e.newController(t).Token() != e.ctl.Token() {
		t.Fatal("the token must survive a daemon restart so a re-adopted pane keeps working")
	}
	info, err := os.Stat(filepath.Join(e.ctl.StateFolder(), ".token"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("token file must be 0600: %v %v", info, err)
	}
}

func TestHiddenProject_NotListedNotPersisted(t *testing.T) {
	e := newEnv(t)
	if _, err := e.ctl.Ensure(80, 24); err != nil {
		t.Fatal(err)
	}
	for _, p := range e.mgr.Projects() {
		if p.ID == ProjectID {
			t.Fatal("hidden project listed")
		}
	}
	if internal := e.mgr.InternalProjects(); len(internal) != 1 || internal[0].ID != ProjectID || internal[0].Name != "Orchestrator" {
		t.Fatalf("InternalProjects must hold exactly the hidden project: %+v", internal)
	}
	// Force a config rewrite.
	if _, err := e.mgr.AddProject(proto.AddProjectRequest{Name: "Another", Cwd: filepath.Join(e.home, "proj")}); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(e.cfg)
	if !strings.Contains(string(raw), "Another") {
		t.Fatalf("config was not rewritten: %s", raw)
	}
	if strings.Contains(string(raw), ProjectID) || strings.Contains(string(raw), ".orchestrator") {
		t.Fatalf("hidden project persisted to projects.toml: %s", raw)
	}
}

func TestHiddenProject_NoAutospawn(t *testing.T) {
	e := newEnv(t)
	p, spawned, err := e.mgr.EnsureDefaultPane(ProjectID, 80, 24)
	if p != nil || spawned || err != nil {
		t.Fatalf("EnsureDefaultPane must do nothing for a hidden project: %v %v %v", p, spawned, err)
	}
	if e.startCount(t) != 0 {
		t.Fatal("a plain pane was started in the hidden project")
	}
}

func TestHiddenProject_CannotBeRemovedOrArchived(t *testing.T) {
	e := newEnv(t)
	if err := e.mgr.RemoveProject(ProjectID); err == nil {
		t.Error("RemoveProject must refuse a hidden project")
	}
	if err := e.mgr.ArchiveProject(ProjectID); err == nil {
		t.Error("ArchiveProject must refuse a hidden project")
	}
	if _, err := os.Stat(e.ctl.Folder()); err != nil {
		t.Errorf("folder must survive: %v", err)
	}
	if err := e.mgr.EnsureHiddenProject("visible", "x", e.root, ""); err == nil {
		t.Error("EnsureHiddenProject must refuse a non-hidden id")
	}
}

func TestMachineID(t *testing.T) {
	dir := t.TempDir()
	if got, err := MachineID(true, "", dir); err != nil || got != "station" {
		t.Fatalf("station: %q %v", got, err)
	}
	a, err := MachineID(false, "", dir)
	if err != nil || !strings.HasPrefix(a, "local:") || len(a) != len("local:")+8 {
		t.Fatalf("local id: %q %v", a, err)
	}
	if b, _ := MachineID(false, "", dir); b != a {
		t.Fatalf("local id must persist: %q then %q", a, b)
	}
	if c, _ := MachineID(false, "", t.TempDir()); c == a {
		t.Fatal("two machines must get different ids")
	}
}

func TestController_SnapshotFollowsPaneAndView(t *testing.T) {
	e := newEnv(t)
	snap := e.ctl.Snapshot()
	if snap.Type != "view" || snap.Machine != "station" || snap.PaneID != "" || snap.Stoplight != proto.StoplightGray || snap.Placed == nil || len(snap.Placed) != 0 {
		t.Fatalf("before the pane exists: %+v", snap)
	}
	pane, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	e.ctl.View().Place("station|p1|s:abc")
	snap = e.ctl.Snapshot()
	if snap.PaneID != pane.ID || len(snap.Placed) != 1 {
		t.Fatalf("with a pane: %+v", snap)
	}
	pane.SetStoplight(proto.StoplightOrange)
	if got := e.ctl.Snapshot().Stoplight; got != proto.StoplightOrange {
		t.Fatalf("stoplight = %q, want orange", got)
	}
	// The placed set survives a daemon restart.
	if got := e.newController(t).View().Placed(); len(got) != 1 {
		t.Fatalf("placed after restart: %v", got)
	}
}

// New conversation (Reset, then Ensure) gives the orchestrator a new
// session id; it is announced as a switch so its inbox follows the tab.
func TestReset_AnnouncesNewConversationAsSwitch(t *testing.T) {
	e := newEnv(t)
	type move struct{ project, from, to string }
	var got []move
	e.mgr.OnSessionSwitch(func(project, from, to string) { got = append(got, move{project, from, to}) })
	first, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	oldID, _ := first.CurrentSession()
	if err := e.ctl.Reset(); err != nil {
		t.Fatal(err)
	}
	if err := e.ctl.Reset(); err != nil { // twice before a start: still the first id
		t.Fatal(err)
	}
	second, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	newID, _ := second.CurrentSession()
	if oldID == "" || newID == "" || oldID == newID {
		t.Fatalf("want two different session ids, got %q and %q", oldID, newID)
	}
	if len(got) != 1 || got[0] != (move{ProjectID, oldID, newID}) {
		t.Fatalf("announcements = %+v, want one %s -> %s", got, oldID, newID)
	}
	// A Restart keeps the conversation: nothing to announce.
	if err := e.ctl.Restart(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ctl.Ensure(80, 24); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("restart announced a switch: %+v", got)
	}
}

// With the inbox, a report becomes a message in the personal inbox of
// the orchestrator that started the turn, naming the chat and its status.
func TestReport_GoesToTheOrchestratorsInbox(t *testing.T) {
	e := newEnv(t)
	p, err := e.ctl.Ensure(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := p.CurrentSession()
	type posted struct {
		chat string
		rep  proto.ChatReport
	}
	var got []posted
	e.ctl.cfg.ReportInbox = func(chat string, rep proto.ChatReport) error {
		got = append(got, posted{chat, rep})
		return nil
	}
	rep := proto.ChatReport{ChatID: "station|p1|s:x", Project: "P1", ChatName: "fix", Outcome: "finished", Summary: "tests pass", Orchestrator: FirstID, OrchestratorMachine: "station"}
	e.ctl.Report(rep)
	want := chats.MakeID("station", ProjectID, "", sid)
	if len(got) != 1 || got[0].chat != want || got[0].rep.ChatID != rep.ChatID {
		t.Fatalf("posted %+v, want one to %s", got, want)
	}
}
