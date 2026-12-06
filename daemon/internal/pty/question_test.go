package pty

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/proto"
)

const fruitQ = `{"questions":[{"question":"Pick a fruit?","header":"Fruit","multiSelect":false,"options":[{"label":"Apple","description":"a"},{"label":"Banana","description":"b"}]}]}`

// The same input as Claude Code sends it in another hook: other key order.
const fruitQReordered = `{"questions":[{"header":"Fruit","question":"Pick a fruit?","options":[{"label":"Apple","description":"a"},{"label":"Banana","description":"b"}],"multiSelect":false}]}`

const bashIn = `{"command":"rm -rf build"}`

var qClock = time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)

func hookEv(kind events.Kind, tool, input, toolUseID string, extra map[string]any) events.Event {
	d := map[string]any{"tool_name": tool, "tool_input": json.RawMessage(input)}
	if toolUseID != "" {
		d["tool_use_id"] = toolUseID
	}
	for k, v := range extra {
		d[k] = v
	}
	if tool == "" {
		d = map[string]any{}
	}
	raw, _ := json.Marshal(d)
	qClock = qClock.Add(time.Millisecond)
	return events.Event{ID: events.NewID(), Kind: kind, At: qClock, Data: raw}
}

func askedPane(t *testing.T) (*Pane, string) {
	t.Helper()
	p := &Pane{eventLog: events.NewLog(64)}
	p.RecordEvent(hookEv(events.KindPreTool, "AskUserQuestion", fruitQ, "toolu_1", nil))
	perm := hookEv(events.KindPermissionRequest, "AskUserQuestion", fruitQReordered, "", nil)
	p.RecordEvent(perm)
	return p, perm.ID
}

func TestOpenQuestion_SetByAskUserQuestionPrompt(t *testing.T) {
	p, id := askedPane(t)
	q, ok := p.OpenQuestion()
	if !ok {
		t.Fatal("the question is open")
	}
	if q.ID != id || q.ToolUseID != "toolu_1" {
		t.Fatalf("id %q tool_use_id %q", q.ID, q.ToolUseID)
	}
	if len(q.Questions) != 1 || q.Questions[0].Question != "Pick a fruit?" || len(q.Questions[0].Options) != 2 {
		t.Fatalf("parsed %+v", q.Questions)
	}
}

func TestOpenQuestion_PermissionPromptIsNeverAQuestion(t *testing.T) {
	p := &Pane{eventLog: events.NewLog(64)}
	p.RecordEvent(hookEv(events.KindPermissionRequest, "Bash", bashIn, "", nil))
	if _, ok := p.OpenQuestion(); ok {
		t.Fatal("a Bash prompt is not a question")
	}
	if !p.HasOpenPrompt() {
		t.Fatal("the Bash prompt is open")
	}
}

func TestOpenQuestion_NotWhileAnotherPromptIsOpen(t *testing.T) {
	// Question first, then a subagent's Bash prompt.
	p, _ := askedPane(t)
	p.RecordEvent(hookEv(events.KindPermissionRequest, "Bash", bashIn, "", nil))
	if _, ok := p.OpenQuestion(); ok {
		t.Fatal("a prompt on top of the question: not answerable")
	}
	// Bash prompt first, then the question: the Bash prompt may be the
	// one on screen.
	p2 := &Pane{eventLog: events.NewLog(64)}
	p2.RecordEvent(hookEv(events.KindPermissionRequest, "Bash", bashIn, "", nil))
	p2.RecordEvent(hookEv(events.KindPermissionRequest, "AskUserQuestion", fruitQ, "", nil))
	if _, ok := p2.OpenQuestion(); ok {
		t.Fatal("a question behind an open prompt: not answerable")
	}
	// Once the Bash prompt is resolved, the question is the only one.
	p2.RecordEvent(hookEv(events.KindPostTool, "Bash", bashIn, "toolu_b", nil))
	p2.RecordEvent(hookEv(events.KindPermissionRequest, "AskUserQuestion", fruitQ, "", nil))
	// (the post_tool moved the state to working; a fresh question prompt
	// brings attention back)
	if _, ok := p2.OpenQuestion(); ok {
		t.Fatal("two prompts for the same question are still two")
	}
}

func TestOpenQuestion_Cleared(t *testing.T) {
	for _, tc := range []struct {
		name string
		ev   events.Event
	}{
		{"answered", hookEv(events.KindPostTool, "AskUserQuestion", fruitQ, "toolu_1", map[string]any{"tool_response": map[string]any{"answers": map[string]string{"Pick a fruit?": "Banana"}}})},
		{"stop", hookEv(events.KindStop, "", "", "", nil)},
		{"user prompt", hookEv(events.KindUserPrompt, "", "", "", nil)},
		{"session start", hookEv(events.KindSessionStart, "", "", "", nil)},
		{"session end", hookEv(events.KindSessionEnd, "", "", "", nil)},
		{"interrupt", hookEv(events.KindUserInterrupt, "", "", "", nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := askedPane(t)
			p.RecordEvent(tc.ev)
			if _, ok := p.OpenQuestion(); ok {
				t.Fatal("no question after " + tc.name)
			}
			if p.HasOpenPrompt() {
				t.Fatal("no prompt after " + tc.name)
			}
		})
	}
}

func TestOpenQuestion_NotificationKeepsIt(t *testing.T) {
	p, _ := askedPane(t)
	p.RecordEvent(hookEv(events.KindNotification, "", "", "", nil))
	if _, ok := p.OpenQuestion(); !ok {
		t.Fatal("a notification changes nothing")
	}
}

func TestOpenQuestion_StaleReplayChangesNothing(t *testing.T) {
	p, _ := askedPane(t)
	old := hookEv(events.KindStop, "", "", "", nil)
	old.At = qClock.Add(-time.Hour)
	old.Replayed = true
	p.RecordEvent(old)
	if _, ok := p.OpenQuestion(); !ok {
		t.Fatal("a stale replayed stop does not clear the question")
	}
}

func TestOpenQuestion_UserKeyClearsIt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		bytes string
		clear bool
	}{
		{"digit", "2", true},
		{"esc", "\x1b", true},
		{"arrow", "\x1b[B", true},
		{"enter", "\r", true},
		{"focus in", "\x1b[I", false},
		{"focus out", "\x1b[O", false},
		{"device attributes reply", "\x1b[?62;22c", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := askedPane(t)
			p.backend = nopBackend{}
			p.state = proto.PaneStateRunning
			if err := p.Write([]byte(tc.bytes)); err != nil {
				t.Fatal(err)
			}
			_, ok := p.OpenQuestion()
			if ok == tc.clear {
				t.Fatalf("open=%v after %q", ok, tc.bytes)
			}
		})
	}
}

func TestOpenQuestion_WriteKeysKeepsItAndLeavesNoDraft(t *testing.T) {
	p, _ := askedPane(t)
	p.backend = nopBackend{}
	p.state = proto.PaneStateRunning
	if err := p.WriteKeys([]byte("1")); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.OpenQuestion(); !ok {
		t.Fatal("the daemon's own keys do not clear the question")
	}
	if _, typing := p.UnsubmittedInputAt(); typing {
		t.Fatal("answer keys leave no draft")
	}
	p.state = proto.PaneStateHibernated
	if err := p.WriteKeys([]byte("1")); !errors.Is(err, ErrPaneHibernated) {
		t.Fatalf("a sleeping pane is not written to: %v", err)
	}
}

func TestQuestionOutcome(t *testing.T) {
	p, id := askedPane(t)
	if _, ok := p.QuestionOutcome(id); ok {
		t.Fatal("no outcome yet")
	}
	p.RecordEvent(hookEv(events.KindPostTool, "AskUserQuestion", fruitQ, "toolu_1",
		map[string]any{"tool_response": map[string]any{"answers": map[string]string{"Pick a fruit?": "Banana"}}}))
	o, ok := p.QuestionOutcome(id)
	if !ok || o.Declined || o.Answers["Pick a fruit?"] != "Banana" {
		t.Fatalf("outcome %+v %v", o, ok)
	}

	p2, id2 := askedPane(t)
	p2.RecordEvent(hookEv(events.KindPermissionDenied, "AskUserQuestion", fruitQ, "toolu_1", nil))
	if o, ok := p2.QuestionOutcome(id2); !ok || !o.Declined {
		t.Fatalf("declined %+v %v", o, ok)
	}
}

type nopBackend struct{}

func (nopBackend) Read([]byte) (int, error)         { select {} }
func (nopBackend) Write(b []byte) (int, error)      { return len(b), nil }
func (nopBackend) Resize(int, int) error            { return nil }
func (nopBackend) Wait() int                        { return 0 }
func (nopBackend) Pid() int                         { return 0 }
func (nopBackend) prepareStop(bool) (func(), error) { return func() {}, nil }
func (nopBackend) forceKill()                       {}

// Review of #278, finding 2: every escape sequence a person can send
// counts as a key; only terminal chatter does not.
func TestIsKeyPress(t *testing.T) {
	for in, want := range map[string]bool{
		"\x1bOA": true, "\x1bx": true, "\x1b[3~": true, "\x1b[1;5A": true, "\x1b[5~": true,
		"\x1b[200~hi\x1b[201~": true,
		"\x1b[I":               false, "\x1b[O": false, "\x1b[12;40R": false, "\x1b[?62;22c": false,
		"\x1b[<0;10;5M": false, "\x1b]11;rgb:0000/0000/0000\x07": false, "\x1b]10;rgb:ffff/ffff/ffff\x1b\\": false,
	} {
		if got := isKeyPress([]byte(in)); got != want {
			t.Errorf("isKeyPress(%q) = %v, want %v", in, got, want)
		}
	}
}

// Finding 3: a key pressed just before the question's hook arrived makes
// it the user's too.
func TestOpenQuestion_KeyJustBeforeTheHook(t *testing.T) {
	p := &Pane{eventLog: events.NewLog(64), backend: nopBackend{}, state: proto.PaneStateRunning}
	if err := p.Write([]byte("\x1b")); err != nil {
		t.Fatal(err)
	}
	p.RecordEvent(hookEv(events.KindPermissionRequest, "AskUserQuestion", fruitQ, "", nil))
	if _, ok := p.OpenQuestion(); ok {
		t.Fatal("a key a moment before the question showed: not answerable")
	}
}

// Finding 1: other tool activity after the question showed (a subagent)
// may put a permission prompt on screen before its hook arrives.
func TestOpenQuestion_NotWhileOtherWorkRuns(t *testing.T) {
	p, _ := askedPane(t)
	p.RecordEvent(hookEv(events.KindPreTool, "Bash", bashIn, "toolu_sub", nil))
	if _, ok := p.OpenQuestion(); ok {
		t.Fatal("other work runs in the chat: not answerable")
	}
}

// Finding 5: a prompt whose tool input changed before it ran (updatedInput,
// a rewriting hook) is still resolved by its tool's result.
func TestOpenPrompts_ResolvedWhenTheInputChanged(t *testing.T) {
	p := &Pane{eventLog: events.NewLog(64)}
	p.RecordEvent(hookEv(events.KindPermissionRequest, "Bash", bashIn, "", nil))
	p.RecordEvent(hookEv(events.KindPostTool, "Bash", `{"command":"rm -rf build/tmp"}`, "toolu_b", nil))
	if p.HasOpenPrompt() {
		t.Fatal("the Bash prompt is resolved")
	}
}
