package pty

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

func modelLine(at time.Time, model, effort string) string {
	return `{"type":"assistant","timestamp":"` + at.UTC().Format(time.RFC3339Nano) + `","effort":"` + effort +
		`","requestedModel":"` + model + `","message":{"model":"` + model + `","content":[]}}` + "\n"
}

// modelChat is an idle chat that last ran on opus / medium.
func modelChat(t *testing.T, e *hibEnv) (*Pane, string) {
	t.Helper()
	setWakeFlushTimeout(t, 100*time.Millisecond)
	e.mgr.chatModelWait = 300 * time.Millisecond
	pane, _ := e.claudePane(t, CreatePaneOptions{ExtraArgs: []string{"--model", "opus"}})
	sid, _ := pane.CurrentSession()
	writeTranscriptBody(t, e.projCwd, sid, modelLine(time.Now().Add(-time.Hour), "claude-opus-5-6", "medium"))
	pane.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	pane.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
	return pane, sid
}

func (e *hibEnv) set(sid string, req proto.ChatModelRequest) (proto.ChatModelResponse, error) {
	return e.mgr.SetChatModel("p1", sid, req)
}

func argLine(p *Pane) string { return strings.Join(argsAfterScript(p.LaunchArgv()), " ") }

func (e *hibEnv) resumeLine(t *testing.T, sid string) string {
	t.Helper()
	argv, _, err := e.mgr.ResumeArgv("p1", sid)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(argv, " ")
}

func TestSetChatModel_RestartsAnIdleChatInPlace(t *testing.T) {
	e := newHibEnv(t)
	pane, sid := modelChat(t, e)
	res, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet", Effort: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != proto.ChatModelApplied || res.Before.Effort != "medium" || res.After != (proto.ChatModel{Model: "sonnet", Effort: "high"}) {
		t.Fatalf("res = %+v", res)
	}
	line := argLine(pane)
	if !strings.Contains(line, "--resume "+sid) || !strings.Contains(line, "--model sonnet") || !strings.Contains(line, "--effort high") || strings.Contains(line, "opus") {
		t.Fatalf("argv %q", line)
	}
	if strings.Contains(string(pane.ReplayTail(64*1024)), sleepingBanner) {
		t.Fatal("the restart showed a sleeping line")
	}
	// Changing one later keeps the other.
	pane.RecordEvent(events.Event{Kind: events.KindSessionStart, At: time.Now()})
	pane.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()})
	if res, err = e.set(sid, proto.ChatModelRequest{Effort: "low"}); err != nil || res.After != (proto.ChatModel{Model: "sonnet", Effort: "low"}) {
		t.Fatalf("second change: %+v %v", res, err)
	}
	starts := e.startCount(t)
	if res, err = e.set(sid, proto.ChatModelRequest{Effort: "low"}); err != nil || res.Status != proto.ChatModelUnchanged || e.startCount(t) != starts {
		t.Fatalf("same again: %+v %v", res, err)
	}
}

func TestSetChatModel_SleepingChatTakesItOnWake(t *testing.T) {
	e := newHibEnv(t)
	pane, sid := modelChat(t, e)
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	res, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet"})
	if err != nil || res.Status != proto.ChatModelNextStart || !pane.IsHibernated() {
		t.Fatalf("%+v %v", res, err)
	}
	if err := e.mgr.WakePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if line := argLine(pane); !strings.Contains(line, "--model sonnet") || !strings.Contains(line, "--effort medium") {
		t.Fatalf("argv %q", line)
	}
}

func TestSetChatModel_ClosedChatTakesItOnEveryResume(t *testing.T) {
	e := newHibEnv(t)
	pane, sid := modelChat(t, e)
	if err := e.mgr.DeletePane("p1", pane.ID); err != nil {
		t.Fatal(err)
	}
	if res, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet"}); err != nil || res.Status != proto.ChatModelNextStart {
		t.Fatalf("%+v %v", res, err)
	}
	for i := 0; i < 2; i++ {
		p, err := e.mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{ResumeSessionID: sid, ExtraArgs: []string{"--model", "opus"}})
		if err != nil {
			t.Fatal(err)
		}
		if line := argLine(p); !strings.Contains(line, "--model sonnet") {
			t.Fatalf("resume %d: argv %q", i, line)
		}
		if err := e.mgr.DeletePane("p1", p.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// What the chat itself says after the change wins: the user's own /model.
func TestSetChatModel_ALaterModelInTheChatWins(t *testing.T) {
	e := newHibEnv(t)
	pane, sid := modelChat(t, e)
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet[1m]", Effort: "max"}); err != nil {
		t.Fatal(err)
	}
	old := modelLine(time.Now().Add(-time.Hour), "claude-opus-5-6", "medium")
	at := time.Now().Add(time.Minute)
	writeTranscriptBody(t, e.projCwd, sid, old+modelLine(at, "claude-sonnet-5-6", "max"))
	if line := e.resumeLine(t, sid); !strings.Contains(line, "--model claude-sonnet-5-6[1m]") {
		t.Fatalf("the chosen variant was lost: %q", line)
	}
	writeTranscriptBody(t, e.projCwd, sid, old+modelLine(at, "claude-haiku-5-5", "low"))
	if line := e.resumeLine(t, sid); !strings.Contains(line, "--model claude-haiku-5-5") || !strings.Contains(line, "--effort low") {
		t.Fatalf("argv %q", line)
	}
}

func TestSetChatModel_Refusals(t *testing.T) {
	e := newHibEnv(t)
	pane, sid := modelChat(t, e)
	body := modelLine(time.Now().Add(-time.Hour), "claude-opus-5-6", "medium")
	cron := `{"type":"assistant","timestamp":"` + time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano) +
		`","message":{"content":[{"type":"tool_use","name":"CronCreate","input":{}}]}}` + "\n"
	setDraft := func(typed bool, at time.Time) {
		pane.mu.Lock()
		pane.unsubmitted, pane.unsubmittedAt = typed, at
		pane.mu.Unlock()
	}
	setInput := func(at time.Time) {
		pane.mu.Lock()
		pane.lastInputAt = at
		pane.mu.Unlock()
	}
	setState := func(st proto.AgentState, out time.Time) {
		pane.mu.Lock()
		pane.agentState, pane.lastOutputAt = st, out
		pane.mu.Unlock()
	}
	var done func()
	for _, c := range []struct {
		name, want  string
		setup, undo func()
	}{
		{"mid-turn", "middle of a turn",
			func() { pane.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()}) },
			func() { pane.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()}) }},
		{"typing", "typing in the chat", func() { setDraft(true, time.Now()) }, func() { setDraft(false, time.Time{}) }},
		{"an old draft", "anyway", func() { setDraft(true, time.Now().Add(-time.Hour)) }, func() { setDraft(false, time.Time{}) }},
		{"no transcript", "no messages yet",
			func() { _ = os.Remove(transcriptOf(pane)) }, func() { writeTranscriptBody(t, e.projCwd, sid, body) }},
		{"scheduled work", "cron job", func() { writeTranscriptBody(t, e.projCwd, sid, body+cron) }, func() { writeTranscriptBody(t, e.projCwd, sid, body) }},
		{"input a moment ago", "a moment ago",
			func() { setInput(time.Now().Add(-time.Second)) }, func() { setInput(time.Time{}) }},
		{"state unknown, still writing", "may be in the middle",
			func() { setState(proto.AgentStateUnknown, time.Now()) }, func() { setState(proto.AgentStateIdle, time.Time{}) }},
		{"another change", "under way",
			func() { done, _ = e.mgr.beginChatModel(sid) }, func() { done() }},
	} {
		c.setup()
		starts := e.startCount(t)
		_, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet"})
		if !errors.Is(err, ErrModelNotChanged) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v", c.name, err)
		}
		if e.startCount(t) != starts || pane.State() != proto.PaneStateRunning {
			t.Errorf("%s: the chat was touched", c.name)
		}
		c.undo()
	}
	if ent, _, _ := e.store.Get("p1", sid); ent.Launch != nil && ent.Launch.Choice != nil {
		t.Fatal("a refused change was stored")
	}
	writeTranscriptBody(t, e.projCwd, sid, body+cron)
	if _, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet", Anyway: true}); err != nil {
		t.Fatalf("anyway: %v", err)
	}
}

// Claude exits at once on the new model: the chat runs again, and the
// choice is taken back so the next start does not try it again.
func TestSetChatModel_ARefusedModelIsTakenBack(t *testing.T) {
	e := newBadModelEnv(t)
	pane, sid := modelChat(t, e)
	e.mgr.chatModelWait = 4 * time.Second
	if err := e.store.SetModelChoice("p1", sid, &sessions.ModelChoice{Effort: "low", At: time.Now()}, nil); err != nil {
		t.Fatal(err)
	}
	_, err := e.set(sid, proto.ChatModelRequest{Model: "BADMODEL"})
	if !errors.Is(err, ErrModelNotChanged) || !strings.Contains(err.Error(), "would not start") {
		t.Fatalf("got %v", err)
	}
	// As it was: the conversation's own model and the earlier choice.
	waitRunning(t, pane, "--model claude-opus-5-6 --effort low")
	if ent, _, _ := e.store.Get("p1", sid); ent.Launch.Choice == nil || ent.Launch.Choice.Model != "" || ent.Launch.Choice.Effort != "low" {
		t.Fatalf("choice = %+v", ent.Launch.Choice)
	}
}

func TestRecordedLaunchFor_DoesNotBorrowAnotherChatsChoice(t *testing.T) {
	e := newHibEnv(t)
	_, sid := modelChat(t, e)
	if _, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet"}); err != nil {
		t.Fatal(err)
	}
	if l := e.mgr.recordedLaunchFor("p1", proto.PaneKindClaude, &sessions.Entry{}); l == nil || l.Choice != nil {
		t.Fatalf("borrowed %+v", l)
	}
}

func TestShellsBelow(t *testing.T) {
	ps := " 10  1 claude\n 11 10 /bin/zsh\n 12 10 node\n 13 12 /bin/sh\n 14 99 bash\n"
	if got := shellsBelow(ps, 10); len(got) != 1 || got[0] != "zsh[11]" {
		t.Fatalf("got %v", got)
	}
}

// Input typed while the old process stops starts the wake by itself; the
// chat must still come back with the new model, and what is reported must
// be what runs.
func TestSetChatModel_TypingDuringTheStop(t *testing.T) {
	for i := 0; i < 8; i++ {
		e := newHibEnv(t)
		pane, sid := modelChat(t, e)
		stop := make(chan struct{})
		typed := make(chan struct{})
		go func() {
			defer close(typed)
			for {
				select {
				case <-stop:
					return
				default:
				}
				pane.mu.Lock()
				going := pane.hibernating
				pane.mu.Unlock()
				if going {
					_ = e.mgr.DeliverInput(pane, []byte("x"))
					return
				}
				time.Sleep(time.Millisecond)
			}
		}()
		res, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet"})
		close(stop)
		<-typed
		if err != nil || res.Status != proto.ChatModelApplied {
			t.Fatalf("run %d: %+v %v", i, res, err)
		}
		if line := argLine(pane); !strings.Contains(line, "--model sonnet") {
			t.Fatalf("run %d: reported applied, runs %q", i, line)
		}
		if ent, _, _ := e.store.Get("p1", sid); ent.Launch.Choice == nil || ent.Launch.Choice.Model != "sonnet" {
			t.Fatalf("run %d: the choice was lost", i)
		}
	}
}

// A closed chat opened at the same moment: either it is refused, or the
// choice is kept for the next start. Never promised and lost.
func TestSetChatModel_WhileTheChatIsOpened(t *testing.T) {
	for i := 0; i < 10; i++ {
		e := newHibEnv(t)
		pane, sid := modelChat(t, e)
		if err := e.mgr.DeletePane("p1", pane.ID); err != nil {
			t.Fatal(err)
		}
		opened := make(chan error, 1)
		go func() {
			_, err := e.mgr.CreatePaneWith("p1", proto.PaneKindClaude, 80, 24, CreatePaneOptions{ResumeSessionID: sid, ExtraArgs: []string{"--model", "opus"}})
			opened <- err
		}()
		time.Sleep(time.Duration(i) * time.Millisecond)
		_, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet"})
		if oerr := <-opened; oerr != nil {
			t.Fatal(oerr)
		}
		ent, _, _ := e.store.Get("p1", sid)
		kept := ent.Launch.Choice != nil && ent.Launch.Choice.Model == "sonnet"
		if kept != (err == nil) {
			t.Fatalf("run %d: err %v, choice kept %v", i, err, kept)
		}
	}
}

// Two chats change side by side; neither waits for the other.
func TestSetChatModel_ChatsDoNotQueue(t *testing.T) {
	e := newHibEnv(t)
	_, a := modelChat(t, e)
	_, b := modelChat(t, e)
	e.mgr.chatModelWait = time.Second
	start := time.Now()
	errs := make(chan error, 2)
	for _, sid := range []string{a, b} {
		go func() { _, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet"}); errs <- err }()
	}
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d > 1900*time.Millisecond {
		t.Fatalf("took %v", d)
	}
}

// A chat with only metadata restarts fresh under its id; if Claude refuses
// the model it comes back as it was.
func TestSetChatModel_EmptyChatFallsBackToo(t *testing.T) {
	e := newBadModelEnv(t)
	pane, sid := modelChat(t, e)
	e.mgr.chatModelWait = 4 * time.Second
	writeTranscriptBody(t, e.projCwd, sid, `{"type":"custom-title","customTitle":"x"}`+"\n")
	if _, err := e.set(sid, proto.ChatModelRequest{Model: "BADMODEL"}); !errors.Is(err, ErrModelNotChanged) {
		t.Fatalf("got %v", err)
	}
	waitRunning(t, pane, "--model opus")
	if !strings.Contains(argLine(pane), "--session-id "+sid) {
		t.Fatalf("argv %q", argLine(pane))
	}
}

// /resume to a known conversation keeps that one's settings; /clear goes on
// with what the chat runs now.
func TestSetChatModel_ChoiceAcrossASessionSwitch(t *testing.T) {
	e := newHibEnv(t)
	pane, a := modelChat(t, e)
	if _, err := e.set(a, proto.ChatModelRequest{Model: "sonnet"}); err != nil {
		t.Fatal(err)
	}
	writeTranscriptBody(t, e.projCwd, a, modelLine(time.Now().Add(time.Minute), "claude-haiku-5-5", "low"))
	b, c := sessions.NewUUID(), sessions.NewUUID()
	writeTranscriptBody(t, e.projCwd, b, modelLine(time.Now().Add(-time.Hour), "claude-opus-5-6", "high"))
	if err := e.store.Upsert("p1", sessions.Entry{Kind: proto.PaneKindClaude, SessionID: b, Cwd: e.projCwd}); err != nil {
		t.Fatal(err)
	}
	e.mgr.RecordClaudeSession(pane.ID, c, "")
	if ent, _, _ := e.store.Get("p1", c); ent.Launch.Choice == nil || ent.Launch.Choice.Model != "claude-haiku-5-5" {
		t.Fatalf("new conversation: %+v", ent.Launch.Choice)
	}
	outside := sessions.NewUUID()
	writeTranscriptBody(t, e.projCwd, outside, modelLine(time.Now().Add(-time.Hour), "claude-sonnet-5-6", "low"))
	e.mgr.RecordClaudeSession(pane.ID, outside, "")
	if line := e.resumeLine(t, outside); !strings.Contains(line, "--model claude-sonnet-5-6") {
		t.Fatalf("conversation from outside Reck: %q", line)
	}
	e.mgr.RecordClaudeSession(pane.ID, b, "")
	if line := e.resumeLine(t, b); !strings.Contains(line, "--model claude-opus-5-6") {
		t.Fatalf("known conversation: %q", line)
	}
}

// A sleeping chat woken at the same moment: what is reported is what runs.
func TestSetChatModel_WhileTheChatWakes(t *testing.T) {
	for i := 0; i < 10; i++ {
		e := newHibEnv(t)
		pane, sid := modelChat(t, e)
		if err := e.mgr.HibernatePane(pane.ID); err != nil {
			t.Fatal(err)
		}
		woke := make(chan error, 1)
		go func() { woke <- e.mgr.WakePane(pane.ID) }()
		time.Sleep(time.Duration(i) * 300 * time.Microsecond)
		res, err := e.set(sid, proto.ChatModelRequest{Model: "sonnet"})
		if werr := <-woke; werr != nil {
			t.Fatal(werr)
		}
		if runs := strings.Contains(argLine(pane), "--model sonnet"); runs != (err == nil) {
			t.Fatalf("run %d: %+v %v, but the chat runs %q", i, res, err, argLine(pane))
		}
	}
}
