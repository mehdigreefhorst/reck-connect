package chats

import (
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

type fakeSource struct {
	projects []proto.Project
	panes    map[string][]PaneView
	sessions map[string][]sessions.Entry
	// transcripts maps "<project>/<session>" to a file path.
	transcripts map[string]string
}

func (f *fakeSource) TranscriptPath(projectID, sessionID string) (string, bool) {
	p, ok := f.transcripts[projectID+"/"+sessionID]
	return p, ok
}

func (f *fakeSource) Projects() []proto.Project         { return f.projects }
func (f *fakeSource) Panes(projectID string) []PaneView { return f.panes[projectID] }
func (f *fakeSource) Sessions(projectID string) ([]sessions.Entry, error) {
	return f.sessions[projectID], nil
}
func (f *fakeSource) SessionLabel(_ string, e sessions.Entry) string {
	if e.DisplayName != "" {
		return e.DisplayName
	}
	return e.Name
}

var t0 = time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

func ago(d time.Duration) time.Time { return t0.Add(-d) }

// byState mirrors "hibernation on": Claude awake unless hibernated.
func listerWith(src Source, byState bool) *Lister {
	return &Lister{
		Src:     src,
		Machine: "station",
		Now:     func() time.Time { return t0 },
		Awake:   func() (bool, time.Duration) { return byState, 75 * time.Minute },
	}
}

func baseSource() *fakeSource {
	return &fakeSource{
		projects: []proto.Project{{ID: "p1", Name: "Project One"}},
		panes: map[string][]PaneView{"p1": {
			{ID: "pa", SessionID: "s-run", Name: "runner", Kind: proto.PaneKindClaude, State: proto.PaneStateRunning, LastActivity: ago(3 * time.Hour)},
			{ID: "pb", SessionID: "s-sleep", Name: "sleeper", Kind: proto.PaneKindClaude, State: proto.PaneStateHibernated, LastActivity: ago(2 * time.Hour)},
			{ID: "pc", Name: "sh", Kind: proto.PaneKindShell, State: proto.PaneStateRunning, LastActivity: ago(time.Minute)},
			{ID: "pd", Name: "codex-new", Kind: proto.PaneKindCodex, State: proto.PaneStateRunning, LastActivity: ago(10 * time.Minute)},
			{ID: "pe", Name: "codex-old", Kind: proto.PaneKindCodex, State: proto.PaneStateRunning, LastActivity: ago(3 * time.Hour)},
		}},
		sessions: map[string][]sessions.Entry{"p1": {
			{SessionID: "s-run", Name: "runner", Kind: proto.PaneKindClaude, LastActiveAt: ago(3 * time.Hour)},
			{SessionID: "s-closed", Name: "old chat", Kind: proto.PaneKindClaude, LastActiveAt: ago(48 * time.Hour)},
		}},
	}
}

func find(t *testing.T, cs []proto.Chat, name string) proto.Chat {
	t.Helper()
	for _, c := range cs {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("chat %q not listed; got %+v", name, cs)
	return proto.Chat{}
}

func TestList_StatesAndAwake(t *testing.T) {
	cs, err := listerWith(baseSource(), true).List(Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(cs); got != 5 {
		t.Fatalf("want 5 chats (shell excluded, live session listed once), got %d: %+v", got, cs)
	}
	run := find(t, cs, "runner")
	if run.State != proto.ChatStateRunning || !run.Awake || run.PaneID != "pa" {
		t.Errorf("runner: %+v", run)
	}
	if run.ID != "station|p1|s:s-run" {
		t.Errorf("claude chat id must be session-keyed, got %q", run.ID)
	}
	sl := find(t, cs, "sleeper")
	if sl.State != proto.ChatStateAsleep || sl.Awake {
		t.Errorf("sleeper: %+v", sl)
	}
	if c := find(t, cs, "codex-new"); !c.Awake || c.ID != "station|p1|p:pd" {
		t.Errorf("codex-new: %+v", c)
	}
	if c := find(t, cs, "codex-old"); c.Awake {
		t.Errorf("codex-old should not be awake: %+v", c)
	}
	cl := find(t, cs, "old chat")
	if cl.State != proto.ChatStateClosed || cl.PaneID != "" || cl.SessionID != "s-closed" || cl.Awake {
		t.Errorf("closed: %+v", cl)
	}
	if cs[0].Name != "codex-new" {
		t.Errorf("want newest activity first, got %q", cs[0].Name)
	}
	if cs[0].Machine != "station" || cs[0].ProjectName != "Project One" {
		t.Errorf("machine/project name not filled: %+v", cs[0])
	}
}

func TestList_AwakeWhenHibernationOff(t *testing.T) {
	cs, _ := listerWith(baseSource(), false).List(Filter{})
	if c := find(t, cs, "runner"); c.Awake {
		t.Errorf("hibernation off: a running Claude chat quiet for 3h must not be awake: %+v", c)
	}
}

// The orchestrator lives in a hidden project, but its chats are chats:
// listed, and found by id, like any other (#222).
func TestList_OrchestratorChatIsAddressable(t *testing.T) {
	src := baseSource()
	src.projects = append(src.projects, proto.Project{ID: "__reck_orchestrator__", Name: "Orchestrator"})
	src.panes["__reck_orchestrator__"] = []PaneView{{ID: "po", SessionID: "s-o", Name: "orchestrator", Kind: proto.PaneKindClaude, State: proto.PaneStateRunning, LastActivity: t0}}
	l := listerWith(src, true)
	cs, _ := l.List(Filter{})
	var got *proto.Chat
	for i := range cs {
		if cs[i].ProjectID == "__reck_orchestrator__" {
			got = &cs[i]
		}
	}
	const id = "station|__reck_orchestrator__|s:s-o"
	if got == nil || got.ID != id || got.ProjectName != "Orchestrator" || got.PaneID != "po" {
		t.Fatalf("the orchestrator's chat must be listed: %+v", got)
	}
	if c, err := l.Find(id); err != nil || c.PaneID != "po" {
		t.Fatalf("Find(%s) = %+v, %v", id, c, err)
	}
}

func TestList_Filter(t *testing.T) {
	src := baseSource()
	src.projects = append(src.projects, proto.Project{ID: "p2", Name: "Two"})
	src.panes["p2"] = []PaneView{{ID: "pz", SessionID: "s-z", Name: "other", Kind: proto.PaneKindClaude, State: proto.PaneStateRunning, LastActivity: t0}}
	l := listerWith(src, true)

	cs, _ := l.List(Filter{ProjectID: "p2"})
	if len(cs) != 1 || cs[0].Name != "other" {
		t.Errorf("project filter: %+v", cs)
	}
	cs, _ = l.List(Filter{States: []proto.ChatState{proto.ChatStateClosed}})
	if len(cs) != 1 || cs[0].Name != "old chat" {
		t.Errorf("state filter: %+v", cs)
	}
	cs, _ = l.List(Filter{AwakeOnly: true})
	for _, c := range cs {
		if !c.Awake {
			t.Errorf("awake filter leaked %+v", c)
		}
	}
	if len(cs) != 3 { // runner, codex-new, other
		t.Errorf("awake filter: want 3, got %d: %+v", len(cs), cs)
	}
}

func TestList_ArchivedProjectChatsMarked(t *testing.T) {
	src := baseSource()
	src.projects[0].Archived = true
	src.panes["p1"] = nil
	cs, _ := listerWith(src, true).List(Filter{})
	if len(cs) != 2 {
		t.Fatalf("want both sessions as closed chats, got %+v", cs)
	}
	for _, c := range cs {
		if !c.Archived || c.State != proto.ChatStateClosed {
			t.Errorf("archived project chat: %+v", c)
		}
	}
}

func TestList_DisplayNamePreferredForProject(t *testing.T) {
	src := baseSource()
	src.projects[0].DisplayName = "Shown Name"
	cs, _ := listerWith(src, true).List(Filter{})
	if cs[0].ProjectName != "Shown Name" {
		t.Errorf("want display name, got %q", cs[0].ProjectName)
	}
}

func TestIDRoundTrip(t *testing.T) {
	id := MakeID("local:ab12cd34", "p1", "", "sess-1")
	m, p, pane, sess, err := ParseID(id)
	if err != nil || m != "local:ab12cd34" || p != "p1" || pane != "" || sess != "sess-1" {
		t.Fatalf("round trip: %q %q %q %q %v", m, p, pane, sess, err)
	}
	if _, _, pane, sess, err = ParseID(MakeID("station", "p1", "pane9", "")); err != nil || pane != "pane9" || sess != "" {
		t.Fatalf("pane id form: %q %q %v", pane, sess, err)
	}
	for _, bad := range []string{"", "station|p1", "station|p1|x:1", "station|p1|s:", "a|b|c|d"} {
		if _, _, _, _, err := ParseID(bad); err == nil {
			t.Errorf("ParseID(%q) should fail", bad)
		}
	}
}

func TestList_CarriesKeepAwake(t *testing.T) {
	src := baseSource()
	src.projects = append(src.projects, proto.Project{ID: "p2", Name: "Two"})
	src.panes["p2"] = []PaneView{
		{ID: "pk", SessionID: "s-k", Name: "kept", Kind: proto.PaneKindClaude, State: proto.PaneStateRunning, LastActivity: t0, KeepAwake: true},
		{ID: "pn", SessionID: "s-n", Name: "normal", Kind: proto.PaneKindClaude, State: proto.PaneStateRunning, LastActivity: t0},
	}
	cs, _ := listerWith(src, true).List(Filter{ProjectID: "p2"})
	if !find(t, cs, "kept").KeepAwake || find(t, cs, "normal").KeepAwake {
		t.Fatalf("keep-awake must follow the pane: %+v", cs)
	}
}

func TestList_CarriesLastSleep(t *testing.T) {
	src := baseSource()
	src.projects = append(src.projects, proto.Project{ID: "p2", Name: "Two"})
	rec := &proto.SleepRecord{SleptAt: t0, Reason: proto.SleepReasonMemoryFloor, AvailableMB: 2900, TotalMB: 16000, FloorPercent: 25}
	src.panes["p2"] = []PaneView{
		{ID: "pa", SessionID: "s-a", Name: "asleep", Kind: proto.PaneKindClaude, State: proto.PaneStateHibernated, LastActivity: t0, LastSleep: rec},
		{ID: "pn", SessionID: "s-n", Name: "never", Kind: proto.PaneKindClaude, State: proto.PaneStateRunning, LastActivity: t0},
	}
	cs, _ := listerWith(src, true).List(Filter{ProjectID: "p2"})
	if got := find(t, cs, "asleep").LastSleep; got == nil || got.Reason != proto.SleepReasonMemoryFloor || got.FloorPercent != 25 {
		t.Fatalf("asleep chat last_sleep = %+v", got)
	}
	if find(t, cs, "never").LastSleep != nil {
		t.Fatal("a chat that never slept has no record")
	}
}
