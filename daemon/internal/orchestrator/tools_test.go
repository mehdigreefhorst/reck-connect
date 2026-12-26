package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/proto"
)

// fakeBackend is one machine's daemon as the tools see it.
type fakeBackend struct {
	machine  string
	chats    []proto.Chat
	projects []proto.Project
	hits     []proto.ChatSearchHit
	down     error // returned by every call when set
	queued   bool
	sendErr  error
	calls    []string
	started  []proto.ChatStart
	// onUnarchive lets a test change state the way a real unarchive does.
	onUnarchive func()
	summaries   []proto.ChatSummary
	lastOrch    string // the orchestrator the last Send was made as
	question    *proto.ChatQuestion
	answerErr   error
	modelRes    proto.ChatModelResponse
	modelErr    error
	recorded    map[string]string
}

func (f *fakeBackend) log(format string, a ...any) {
	f.calls = append(f.calls, fmt.Sprintf(format, a...))
}
func (f *fakeBackend) Machine() string { return f.machine }
func (f *fakeBackend) ListChats(_ context.Context, flt chats.Filter) ([]proto.Chat, error) {
	if f.down != nil {
		return nil, f.down
	}
	var out []proto.Chat
	for _, c := range f.chats {
		wanted := len(flt.States) == 0
		for _, st := range flt.States {
			wanted = wanted || st == c.State
		}
		if wanted && (flt.ProjectID == "" || c.ProjectID == flt.ProjectID) {
			out = append(out, c)
		}
	}
	return out, nil
}
func (f *fakeBackend) SearchChats(_ context.Context, q string, limit int, projects []string) ([]proto.ChatSearchHit, bool, error) {
	if f.down != nil {
		return nil, false, f.down
	}
	if projects == nil {
		f.log("search %s %d all", q, limit)
		return f.hits, false, nil
	}
	f.log("search %s %d %v", q, limit, projects)
	var out []proto.ChatSearchHit
	for _, h := range f.hits {
		if slices.Contains(projects, h.Chat.ProjectID) {
			out = append(out, h)
		}
	}
	return out, false, nil
}
func (f *fakeBackend) ReadChat(_ context.Context, id string, n int) (proto.ChatReadResponse, error) {
	if f.down != nil {
		return proto.ChatReadResponse{}, f.down
	}
	f.log("read %s %d", id, n)
	for _, c := range f.chats {
		if c.ID == id {
			return proto.ChatReadResponse{Chat: c, Messages: []proto.ChatMessage{{Role: "user", Text: "fix it"}, {Role: "assistant", Text: "Fixed."}}, Terminal: "$ done",
				Summaries: f.summaries, Question: f.question}, nil
		}
	}
	return proto.ChatReadResponse{}, chats.ErrNotFound
}
func (f *fakeBackend) ListProjects(context.Context) ([]proto.Project, error) {
	return f.projects, f.down
}
func (f *fakeBackend) CreatePane(_ context.Context, projectID, name string, start *proto.ChatStart) (string, error) {
	if f.down != nil {
		return "", f.down
	}
	f.log("create %s as %s", projectID, name)
	if start != nil {
		f.started = append(f.started, *start)
	}
	c := proto.Chat{ID: chats.MakeID(f.machine, projectID, "", "new-sess"), Machine: f.machine, ProjectID: projectID, ProjectName: projectID,
		Name: name, Kind: proto.PaneKindClaude, State: proto.ChatStateRunning, PaneID: "new-pane", SessionID: "new-sess", LastActiveAt: time.Now().UTC().Format(time.RFC3339)}
	f.chats = append(f.chats, c)
	return "new-pane", nil
}
func (f *fakeBackend) ResumeChat(_ context.Context, chatID string) (string, error) {
	if f.down != nil {
		return "", f.down
	}
	f.log("resume %s", chatID)
	for i := range f.chats {
		if f.chats[i].ID == chatID {
			f.chats[i].State, f.chats[i].PaneID = proto.ChatStateRunning, "resumed-pane"
		}
	}
	return "resumed-pane", nil
}
func (f *fakeBackend) ClosePane(_ context.Context, projectID, paneID string) error {
	f.log("close %s %s", projectID, paneID)
	return f.down
}
func (f *fakeBackend) Send(_ context.Context, chatID, text, orch string, interrupt bool) (bool, error) {
	if f.down != nil {
		return false, f.down
	}
	f.lastOrch = orch
	verb := "send"
	if interrupt {
		verb = "send!"
	}
	f.log("%s %s %q", verb, chatID, text)
	return f.queued, f.sendErr
}
func (f *fakeBackend) Attach(_ context.Context, chatID, orch string) error {
	if f.down != nil {
		return f.down
	}
	f.log("attach %s %s", chatID, orch)
	return nil
}
func (f *fakeBackend) Answer(_ context.Context, req proto.ChatAnswerRequest) (map[string]string, error) {
	if f.down != nil {
		return nil, f.down
	}
	f.lastOrch = req.Orchestrator
	f.log("answer %s %s %v", req.ChatID, req.QuestionID, req.Answers)
	return f.recorded, f.answerErr
}
func (f *fakeBackend) SetModel(_ context.Context, req proto.ChatModelRequest) (proto.ChatModelResponse, error) {
	if f.down != nil {
		return proto.ChatModelResponse{}, f.down
	}
	f.log("model %s %q %q %v", req.ChatID, req.Model, req.Effort, req.Anyway)
	return f.modelRes, f.modelErr
}
func (f *fakeBackend) UnarchiveProject(_ context.Context, projectID string) error {
	if f.down != nil {
		return f.down
	}
	f.log("unarchive %s", projectID)
	for i := range f.projects {
		if f.projects[i].ID == projectID {
			f.projects[i].Archived = false
		}
	}
	for i := range f.chats {
		if f.chats[i].ProjectID == projectID {
			f.chats[i].Archived = false
		}
	}
	if f.onUnarchive != nil {
		f.onUnarchive()
	}
	return nil
}

func chat(machine, project, name string, state proto.ChatState, ago time.Duration) proto.Chat {
	c := proto.Chat{Machine: machine, ProjectID: project, ProjectName: strings.ToUpper(project), Name: name,
		Kind: proto.PaneKindClaude, State: state, SessionID: "s-" + name, LastActiveAt: time.Now().Add(-ago).UTC().Format(time.RFC3339)}
	if state != proto.ChatStateClosed {
		c.PaneID = "pane-" + name
	}
	c.ID = chats.MakeID(machine, project, "", c.SessionID)
	return c
}

type toolEnv struct {
	station, local *fakeBackend
	view           *View
	tools          *Tools
	known          []string
}

func newToolEnv(t *testing.T) *toolEnv {
	t.Helper()
	e := &toolEnv{
		station: &fakeBackend{machine: "station",
			chats: []proto.Chat{
				chat("station", "web", "escape-fix", proto.ChatStateRunning, 2*time.Minute),
				chat("station", "web", "old-work", proto.ChatStateClosed, 50*time.Hour),
				chat("station", "api", "sleeper", proto.ChatStateAsleep, 3*time.Hour),
			},
			projects: []proto.Project{{ID: "web", Name: "Website"}, {ID: "api", Name: "API"}, {ID: "attic", Name: "Attic", Archived: true}},
		},
		local: &fakeBackend{machine: "local:mbp",
			chats:    []proto.Chat{chat("local:mbp", "notes", "mac-chat", proto.ChatStateRunning, 30*time.Second)},
			projects: []proto.Project{{ID: "notes", Name: "notes"}, {ID: "web", Name: "web"}},
		},
		known: []string{"local:mbp"},
	}
	v, err := NewView(filepath.Join(t.TempDir(), "view.json"))
	if err != nil {
		t.Fatal(err)
	}
	e.view = v
	e.tools = &Tools{
		Local: e.station,
		View:  v,
		Remote: func() ([]Backend, []string) {
			var live []Backend
			var missing []string
			for _, m := range e.known {
				if m == e.local.machine && e.local.down == nil || m != e.local.machine {
					live = append(live, e.local)
				} else {
					missing = append(missing, m)
				}
			}
			return live, missing
		},
	}
	return e
}

var ctx = context.Background()

func TestListChats_MergesMachines(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.ListChats(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 {
		t.Fatalf("want 4 chats, got:\n%s", out)
	}
	if !strings.Contains(lines[0], "mac-chat") || !strings.Contains(lines[1], "escape-fix") || !strings.Contains(lines[3], "old-work") {
		t.Fatalf("newest activity first across machines:\n%s", out)
	}
	for _, want := range []string{"WEB / escape-fix", "running", "2m ago", "id: station|web|s:s-escape-fix"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("line lacks %q: %s", want, lines[1])
		}
	}
	if !strings.Contains(lines[0], "on the Mac") {
		t.Errorf("a chat on the other machine must say so: %s", lines[0])
	}

	out, _ = e.tools.ListChats(ctx, "website", []string{"closed"}) // project by name; state filter
	if !strings.Contains(out, "old-work") || strings.Contains(out, "escape-fix") || strings.Contains(out, "mac-chat") {
		t.Fatalf("filters:\n%s", out)
	}
	if out, _ = e.tools.ListChats(ctx, "nothing-like-this", nil); !strings.Contains(out, "No chats") {
		t.Fatalf("empty result must say so: %q", out)
	}
	if _, err = e.tools.ListChats(ctx, "", []string{"bogus"}); err == nil {
		t.Fatal("an unknown state must be an error the model can read")
	}
}

func TestListChats_PeerDown(t *testing.T) {
	e := newToolEnv(t)
	e.local.down = ErrPeerUnavailable
	out, err := e.tools.ListChats(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "escape-fix") {
		t.Fatalf("station chats must still be listed:\n%s", out)
	}
	if !strings.HasSuffix(strings.TrimSpace(out), "Note: local:mbp is not connected; its chats are not included.") {
		t.Fatalf("missing the not-connected note:\n%s", out)
	}
	// A machine that is connected but fails mid-request reads the same.
	e.known = []string{"local:other"}
	e.local.machine, e.local.down = "local:other", context.DeadlineExceeded
	e.tools.Remote = func() ([]Backend, []string) { return []Backend{e.local}, nil }
	out, _ = e.tools.ListChats(ctx, "", nil)
	if !strings.Contains(out, "Note: local:other is not connected; its chats are not included.") {
		t.Fatalf("a failing peer must be reported, not fatal:\n%s", out)
	}
}

func TestListChats_Capped(t *testing.T) {
	e := newToolEnv(t)
	e.station.chats = nil
	for i := 0; i < 80; i++ {
		e.station.chats = append(e.station.chats, chat("station", "web", fmt.Sprintf("c%02d", i), proto.ChatStateClosed, time.Duration(i)*time.Hour))
	}
	out, _ := e.tools.ListChats(ctx, "web", nil)
	if n := strings.Count(out, "id: "); n != maxListLines {
		t.Fatalf("want %d lines, got %d", maxListLines, n)
	}
	if !strings.Contains(out, "30 more") {
		t.Fatalf("the cut must be stated:\n%s", out[len(out)-200:])
	}
}

func TestSearch_MergesAndCaps(t *testing.T) {
	e := newToolEnv(t)
	for i := 0; i < 15; i++ {
		c := chat("station", "attic", fmt.Sprintf("hit%02d", i), proto.ChatStateClosed, time.Duration(i+1)*time.Hour)
		c.Archived = i == 0
		e.station.hits = append(e.station.hits, proto.ChatSearchHit{Chat: c, Snippet: "…the Escape key closed the popup…"})
	}
	for i := 0; i < 15; i++ {
		e.local.hits = append(e.local.hits, proto.ChatSearchHit{Chat: chat("local:mbp", "notes", fmt.Sprintf("mac%02d", i), proto.ChatStateClosed, time.Duration(i+1)*time.Minute), MatchedName: true})
	}
	out, err := e.tools.SearchChats(ctx, "escape")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "id: "); n != maxSearchLines {
		t.Fatalf("want at most %d results, got %d", maxSearchLines, n)
	}
	if first := strings.SplitN(out, "\n", 2)[0]; !strings.Contains(first, "mac00") {
		t.Fatalf("name matches first, newest first: %s", first)
	}
	if !strings.Contains(out, "(archived project)") || !strings.Contains(out, "Escape key closed the popup") {
		t.Fatalf("archived mark and snippet expected:\n%s", out)
	}
	if !strings.Contains(out, "more matched") {
		t.Fatalf("the cut must be stated:\n%s", out)
	}
	if _, err := e.tools.SearchChats(ctx, "  "); err == nil {
		t.Fatal("empty query must be refused")
	}
	e.station.hits, e.local.hits = nil, nil
	if out, _ := e.tools.SearchChats(ctx, "zzz"); !strings.Contains(out, "No chats match") {
		t.Fatalf("no results: %q", out)
	}
}

func TestReadChat(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.ReadChat(ctx, "station|web|s:s-escape-fix", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"WEB / escape-fix", "user: fix it", "assistant: Fixed.", "$ done"} {
		if !strings.Contains(out, want) {
			t.Errorf("read lacks %q:\n%s", want, out)
		}
	}
	if e.station.calls[len(e.station.calls)-1] != "read station|web|s:s-escape-fix 20" {
		t.Errorf("default is 20 messages: %v", e.station.calls)
	}
	if _, err := e.tools.ReadChat(ctx, "station|__reck_orchestrator__|s:x", 5); err == nil {
		t.Error("the orchestrator's own project is off limits")
	}
	if _, err := e.tools.ReadChat(ctx, "garbage", 5); err == nil {
		t.Error("a malformed id must be an error")
	}
}

func TestReadChat_StartsWithSummaries(t *testing.T) {
	e := newToolEnv(t)
	e.station.summaries = []proto.ChatSummary{
		{At: "2026-12-03T10:00:00Z", Trigger: "report", Outcome: "finished", Kind: "summary", Text: "Newest: fixed the dialog.\nDecisions for you: none"},
		{At: "2026-12-03T09:00:00Z", Trigger: "settle", Kind: "excerpt", Text: "Middle"},
		{At: "2026-12-03T08:00:00Z", Trigger: "settle", Kind: "summary", Text: "Oldest"},
	}
	out, err := e.tools.ReadChat(ctx, "station|web|s:s-escape-fix", 0)
	if err != nil {
		t.Fatal(err)
	}
	iNew, iOld, iMsg := strings.Index(out, "Newest: fixed the dialog."), strings.Index(out, "Oldest"), strings.Index(out, "user: fix it")
	if iNew < 0 || iOld < 0 || iMsg < 0 || !(iNew < iOld && iOld < iMsg) {
		t.Fatalf("summaries must come first, newest first:\n%s", out)
	}
	if !strings.Contains(out, "excerpt") {
		t.Fatalf("an excerpt must say so:\n%s", out)
	}
}

func TestListChats_ShowsLatestSummary(t *testing.T) {
	e := newToolEnv(t)
	for i := range e.station.chats {
		if e.station.chats[i].ID == "station|web|s:s-escape-fix" {
			e.station.chats[i].LatestSummary = &proto.ChatSummary{At: "2026-12-03T10:00:00Z", Kind: "summary", Text: "Fixed the dialog.\nDecisions for you: none"}
		}
	}
	out, err := e.tools.ListChats(ctx, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Fixed the dialog. Decisions for you: none") {
		t.Fatalf("list lacks the summary on one line:\n%s", out)
	}
}

func TestSendMessage_RoutesByChatID(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.SendMessage(ctx, "local:mbp|notes|s:s-mac-chat", "add a test")
	if err != nil {
		t.Fatal(err)
	}
	if len(e.station.calls) != 0 {
		t.Fatalf("the station must not be touched: %v", e.station.calls)
	}
	if got := e.local.calls; len(got) != 1 || got[0] != `send local:mbp|notes|s:s-mac-chat "add a test"` {
		t.Fatalf("local calls: %v", got)
	}
	if !strings.Contains(out, "Sent") {
		t.Fatalf("result: %q", out)
	}
}

func TestSendMessage_Queued(t *testing.T) {
	e := newToolEnv(t)
	e.station.queued = true
	out, _ := e.tools.SendMessage(ctx, "station|web|s:s-escape-fix", "also this")
	if !strings.Contains(out, "The chat is mid-turn; your message will reach it at its next pause.") {
		t.Fatalf("result: %q", out)
	}
}

func TestSendMessage_ClosedChatRefused(t *testing.T) {
	e := newToolEnv(t)
	_, err := e.tools.SendMessage(ctx, "station|web|s:s-old-work", "hello")
	if err == nil || !strings.Contains(err.Error(), "resume_chat") {
		t.Fatalf("want an error pointing at resume_chat, got %v", err)
	}
	if len(e.station.calls) != 0 {
		t.Fatalf("nothing may be sent: %v", e.station.calls)
	}
}

func TestSendMessage_AttentionRefused(t *testing.T) {
	e := newToolEnv(t)
	e.station.sendErr = chats.ErrChatNeedsUser
	_, err := e.tools.SendMessage(ctx, "station|web|s:s-escape-fix", "yes")
	if err == nil || !errors.Is(err, chats.ErrChatNeedsUser) {
		t.Fatalf("got %v", err)
	}
}

func TestSendMessage_PeerGone(t *testing.T) {
	e := newToolEnv(t)
	e.known = nil
	_, err := e.tools.SendMessage(ctx, "local:mbp|notes|s:s-mac-chat", "x")
	if err == nil || !strings.Contains(err.Error(), "local:mbp is not connected") {
		t.Fatalf("got %v", err)
	}
}

func TestResume_ArchivedProjectUnarchivesFirst(t *testing.T) {
	e := newToolEnv(t)
	c := chat("station", "attic", "relic", proto.ChatStateClosed, 400*time.Hour)
	c.Archived = true
	e.station.chats = append(e.station.chats, c)
	out, err := e.tools.ResumeChat(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := e.station.calls; len(got) != 2 || got[0] != "unarchive attic" || got[1] != "resume "+c.ID {
		t.Fatalf("want unarchive then resume, got %v", got)
	}
	if !strings.Contains(out, "unarchived") || !contains(e.view.Placed(), c.ID) {
		t.Fatalf("result %q, placed %v", out, e.view.Placed())
	}
}

func TestResume_UnarchiveBringsChatBack(t *testing.T) {
	e := newToolEnv(t)
	c := chat("station", "attic", "relic", proto.ChatStateClosed, 400*time.Hour)
	c.Archived = true
	e.station.chats = append(e.station.chats, c)
	// Unarchiving restores the project's panes asleep; the chat is then open.
	e.station.onUnarchive = func() {
		for i := range e.station.chats {
			if e.station.chats[i].ID == c.ID {
				e.station.chats[i].State, e.station.chats[i].PaneID = proto.ChatStateAsleep, "p-relic"
			}
		}
	}
	if _, err := e.tools.ResumeChat(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.station.calls; len(got) != 1 || got[0] != "unarchive attic" {
		t.Fatalf("no second resume when unarchive already brought it back: %v", got)
	}
}

func TestResume_AlreadyOpen(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.ResumeChat(ctx, "station|api|s:s-sleeper")
	if err != nil || !strings.Contains(out, "already open") || len(e.station.calls) != 0 {
		t.Fatalf("out=%q err=%v calls=%v", out, err, e.station.calls)
	}
}

func TestShow_PlacesAndBumps(t *testing.T) {
	e := newToolEnv(t)
	id := "station|web|s:s-escape-fix"
	if _, err := e.tools.ShowChat(ctx, id); err != nil {
		t.Fatal(err)
	}
	if !contains(e.view.Placed(), id) || e.view.LastShow() == nil || e.view.LastShow().Seq != 1 || e.view.LastShow().ChatID != id {
		t.Fatalf("placed=%v show=%+v", e.view.Placed(), e.view.LastShow())
	}
	if _, err := e.tools.ShowChat(ctx, "station|web|s:nope"); err == nil {
		t.Fatal("an unknown chat must be an error")
	}
	if _, err := e.tools.ShowChat(ctx, "station|web|s:s-old-work"); err == nil || !strings.Contains(err.Error(), "resume_chat") {
		t.Fatalf("a closed chat cannot be shown: %v", err)
	}
	if e.view.LastShow().Seq != 1 {
		t.Fatal("a failed show must not bump the sequence")
	}
}

func TestPlaceAndRemove(t *testing.T) {
	e := newToolEnv(t)
	id := "station|api|s:s-sleeper"
	if _, err := e.tools.PlaceChat(ctx, id); err != nil {
		t.Fatal(err)
	}
	if !contains(e.view.Placed(), id) || e.view.LastShow() != nil {
		t.Fatalf("place must not show: %v %+v", e.view.Placed(), e.view.LastShow())
	}
	if _, err := e.tools.RemoveChat(ctx, id); err != nil || contains(e.view.Placed(), id) {
		t.Fatalf("remove: %v %v", err, e.view.Placed())
	}
}

func TestOpenChat_FirstMessage(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.OpenChat(ctx, "", "Website", "changelog", "write the changelog", proto.ChatStart{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"create web as changelog", `send station|web|s:new-sess "write the changelog"`}
	if got := e.station.calls; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("want %v, got %v", want, got)
	}
	if !strings.Contains(out, "id: station|web|s:new-sess") || !contains(e.view.Placed(), "station|web|s:new-sess") {
		t.Fatalf("result %q placed %v", out, e.view.Placed())
	}
}

func TestOpenChat_Routing(t *testing.T) {
	e := newToolEnv(t)
	// "web" exists on both machines: without a machine the home daemon wins.
	if _, err := e.tools.OpenChat(ctx, "", "web", "n", "", proto.ChatStart{}); err != nil || len(e.local.calls) != 0 {
		t.Fatalf("home machine first: err=%v local=%v", err, e.local.calls)
	}
	if _, err := e.tools.OpenChat(ctx, "local:mbp", "notes", "n", "", proto.ChatStart{}); err != nil || len(e.local.calls) != 1 {
		t.Fatalf("explicit machine: err=%v local=%v", err, e.local.calls)
	}
	if _, err := e.tools.OpenChat(ctx, "", "attic", "n", "", proto.ChatStart{}); err == nil || !strings.Contains(err.Error(), "archived") {
		t.Fatalf("an archived project needs unarchive_project first: %v", err)
	}
	if _, err := e.tools.OpenChat(ctx, "", "no-such-project", "n", "", proto.ChatStart{}); err == nil {
		t.Fatal("unknown project must be an error")
	}
}

func TestOpenChat_FirstMessageFailureStillReportsChat(t *testing.T) {
	e := newToolEnv(t)
	e.station.sendErr = chats.ErrChatNotReady
	out, err := e.tools.OpenChat(ctx, "", "web", "n", "go", proto.ChatStart{})
	if err != nil {
		t.Fatalf("the chat exists; the failure belongs in the text: %v", err)
	}
	if !strings.Contains(out, "id: station|web|s:new-sess") || !strings.Contains(out, "was not sent") {
		t.Fatalf("result: %q", out)
	}
}

func TestOpenChat_NamesTheChat(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.OpenChat(ctx, "", "web", "  fix login\ntimeout ", "", proto.ChatStart{})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.station.calls; len(got) != 1 || got[0] != "create web as fix login timeout" {
		t.Fatalf("the cleaned name must reach the backend: %v", got)
	}
	if !strings.Contains(out, "fix login timeout") {
		t.Fatalf("the result names the chat: %q", out)
	}
	if _, err := e.tools.OpenChat(ctx, "", "web", "   ", "", proto.ChatStart{}); err == nil || !strings.Contains(err.Error(), "name") {
		t.Fatalf("a chat without a name is refused: %v", err)
	}
}

func TestCloseChat(t *testing.T) {
	e := newToolEnv(t)
	id := "station|web|s:s-escape-fix"
	e.view.Place(id)
	if _, err := e.tools.CloseChat(ctx, id); err != nil {
		t.Fatal(err)
	}
	if got := e.station.calls; len(got) != 1 || got[0] != "close web pane-escape-fix" || contains(e.view.Placed(), id) {
		t.Fatalf("calls=%v placed=%v", got, e.view.Placed())
	}
	if out, err := e.tools.CloseChat(ctx, "station|web|s:s-old-work"); err != nil || !strings.Contains(out, "already closed") {
		t.Fatalf("closing a closed chat: %q %v", out, err)
	}
}

func TestUnarchive(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.UnarchiveProject(ctx, "", "Attic")
	if err != nil || e.station.calls[len(e.station.calls)-1] != "unarchive attic" || !strings.Contains(out, "Attic") {
		t.Fatalf("out=%q err=%v calls=%v", out, err, e.station.calls)
	}
	if out, _ := e.tools.UnarchiveProject(ctx, "", "web"); !strings.Contains(out, "not archived") {
		t.Fatalf("unarchiving a live project: %q", out)
	}
}

func TestListProjects_MergedAndDeduplicated(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "id: web") != 1 || !strings.Contains(out, "Website") {
		t.Fatalf("web must appear once, with the station's name:\n%s", out)
	}
	if !strings.Contains(out, "Attic") || !strings.Contains(out, "archived") || !strings.Contains(out, "id: notes") {
		t.Fatalf("projects:\n%s", out)
	}
}

func TestErrorsAreReadable(t *testing.T) {
	e := newToolEnv(t)
	e.station.sendErr = errors.New("write: broken pipe")
	if _, err := e.tools.SendMessage(ctx, "station|web|s:s-escape-fix", "x"); err == nil || !strings.Contains(err.Error(), "broken pipe") {
		t.Fatalf("got %v", err)
	}
}

func TestPeerTimeout_IsNotReportedAsDisconnected(t *testing.T) {
	e := newToolEnv(t)
	e.local.sendErr = context.DeadlineExceeded
	_, err := e.tools.SendMessage(ctx, "local:mbp|notes|s:s-mac-chat", "x")
	if err == nil || strings.Contains(err.Error(), "not connected") {
		t.Fatalf("a slow machine is not a disconnected one: %v", err)
	}
	if !strings.Contains(err.Error(), "local:mbp did not answer in time") || !strings.Contains(err.Error(), "may still have gone through") {
		t.Fatalf("got %v", err)
	}
}

// The tools send as their own orchestrator, so the turn is reported to it,
// on this machine and through the bridge.
func TestSendMessage_SendsAsItsOrchestrator(t *testing.T) {
	e := newToolEnv(t)
	e.tools.Orchestrator = "o-b"
	if _, err := e.tools.SendMessage(ctx, "station|web|s:s-escape-fix", "hi"); err != nil {
		t.Fatal(err)
	}
	if e.station.lastOrch != "o-b" {
		t.Fatalf("local send made as %q", e.station.lastOrch)
	}
	if _, err := e.tools.SendMessage(ctx, "local:mbp|notes|s:s-mac-chat", "hi"); err != nil {
		t.Fatal(err)
	}
	if e.local.lastOrch != "o-b" {
		t.Fatalf("remote send made as %q", e.local.lastOrch)
	}
}

// #220: a message typed but not taken is not reported as sent, and the
// orchestrator is told not to send it again.
func TestOpenChat_FirstMessageTypedButNotSubmitted(t *testing.T) {
	e := newToolEnv(t)
	e.station.sendErr = chats.ErrNotSubmitted
	out, err := e.tools.OpenChat(ctx, "", "web", "n", "go", proto.ChatStart{})
	if err != nil {
		t.Fatalf("the chat exists; the failure belongs in the text: %v", err)
	}
	if strings.Contains(out, "was sent") || !strings.Contains(out, "typed but not submitted") || !strings.Contains(out, "Do not send it again") {
		t.Fatalf("result: %q", out)
	}
}

func TestSendMessage_NotSubmitted(t *testing.T) {
	e := newToolEnv(t)
	e.station.sendErr = chats.ErrNotSubmitted
	_, err := e.tools.SendMessage(ctx, "station|web|s:s-escape-fix", "hello")
	if err == nil || !strings.Contains(err.Error(), "Do not send it again") {
		t.Fatalf("got %v", err)
	}
}

// Send now waits for a sleeping chat to wake and take the message.
func TestSendMessage_AsleepChatWasWoken(t *testing.T) {
	e := newToolEnv(t)
	out, err := e.tools.SendMessage(ctx, "station|api|s:s-sleeper", "wake up")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "It was asleep; it was woken and took the message.") {
		t.Fatalf("result: %q", out)
	}
}

func TestOpenChat_StartConfiguration(t *testing.T) {
	ctx := context.Background()
	e := newToolEnv(t)
	if _, err := e.tools.OpenChat(ctx, "", "web", "n", "", proto.ChatStart{}); err != nil {
		t.Fatal(err)
	}
	e.tools.ChatStart = func() *proto.ChatStartSettings {
		return &proto.ChatStartSettings{Default: proto.ChatStart{Model: "sonnet"}, Projects: map[string]proto.ChatStart{"web": {Effort: "high"}}}
	}
	if _, err := e.tools.OpenChat(ctx, "", "web", "m", "", proto.ChatStart{Model: "fable"}); err != nil {
		t.Fatal(err)
	}
	want := []proto.ChatStart{{Model: "opus", RemoteControl: "on"}, {Model: "fable", Effort: "high"}}
	if got := e.station.started; len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("started %+v, want %+v", got, want)
	}
}

// #283: a chat an orchestrator sends into joins its side panel, so the
// chats whose requests reach it are the ones it sees.
func TestSendMessage_PlacesTheChat(t *testing.T) {
	e := newToolEnv(t)
	if _, err := e.tools.SendMessage(ctx, "station|web|s:s-escape-fix", "also this"); err != nil {
		t.Fatal(err)
	}
	if got := e.tools.View.Placed(); len(got) != 1 || got[0] != "station|web|s:s-escape-fix" {
		t.Fatalf("placed = %v", got)
	}
}

func TestSendMessage_RefusedSendDoesNotPlace(t *testing.T) {
	e := newToolEnv(t)
	if _, err := e.tools.SendMessage(ctx, "station|web|s:s-old-work", "hello"); err == nil {
		t.Fatal("a closed chat must be refused")
	}
	if got := e.tools.View.Placed(); len(got) != 0 {
		t.Fatalf("a refused send places nothing: %v", got)
	}
}
