package pty

import (
	"errors"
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

func (e *hibEnv) set(sid, paneID string, req proto.ChatModelRequest) (proto.ChatModelResponse, error) {
	return e.mgr.SetChatModel("p1", sid, paneID, req)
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
	res, err := e.set(sid, pane.ID, proto.ChatModelRequest{Model: "sonnet", Effort: "high"})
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
	if res, err = e.set(sid, pane.ID, proto.ChatModelRequest{Effort: "low"}); err != nil || res.After != (proto.ChatModel{Model: "sonnet", Effort: "low"}) {
		t.Fatalf("second change: %+v %v", res, err)
	}
	starts := e.startCount(t)
	if res, err = e.set(sid, pane.ID, proto.ChatModelRequest{Effort: "low"}); err != nil || res.Status != proto.ChatModelUnchanged || e.startCount(t) != starts {
		t.Fatalf("same again: %+v %v", res, err)
	}
}

func TestSetChatModel_SleepingChatTakesItOnWake(t *testing.T) {
	e := newHibEnv(t)
	pane, sid := modelChat(t, e)
	if err := e.mgr.HibernatePane(pane.ID); err != nil {
		t.Fatal(err)
	}
	res, err := e.set(sid, pane.ID, proto.ChatModelRequest{Model: "sonnet"})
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
	if res, err := e.set(sid, "", proto.ChatModelRequest{Model: "sonnet"}); err != nil || res.Status != proto.ChatModelNextStart {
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
	if _, err := e.set(sid, pane.ID, proto.ChatModelRequest{Model: "sonnet[1m]", Effort: "max"}); err != nil {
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
	for _, c := range []struct {
		name, want  string
		setup, undo func()
	}{
		{"mid-turn", "middle of a turn",
			func() { pane.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()}) },
			func() { pane.RecordEvent(events.Event{Kind: events.KindStop, At: time.Now()}) }},
		{"typing", "typing in the chat", func() { setDraft(true, time.Now()) }, func() { setDraft(false, time.Time{}) }},
		{"an old draft", "anyway", func() { setDraft(true, time.Now().Add(-time.Hour)) }, func() { setDraft(false, time.Time{}) }},
		{"scheduled work", "cron job", func() { writeTranscriptBody(t, e.projCwd, sid, body+cron) }, func() {}},
	} {
		c.setup()
		starts := e.startCount(t)
		_, err := e.set(sid, pane.ID, proto.ChatModelRequest{Model: "sonnet"})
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
	if _, err := e.set(sid, pane.ID, proto.ChatModelRequest{Model: "sonnet", Anyway: true}); err != nil {
		t.Fatalf("anyway: %v", err)
	}
}

// Claude exits at once on the new model: the chat runs again, and the
// choice is taken back so the next start does not try it again.
func TestSetChatModel_ARefusedModelIsTakenBack(t *testing.T) {
	e := newBadModelEnv(t)
	pane, sid := modelChat(t, e)
	e.mgr.chatModelWait = 4 * time.Second
	_, err := e.set(sid, pane.ID, proto.ChatModelRequest{Model: "BADMODEL"})
	if !errors.Is(err, ErrModelNotChanged) || !strings.Contains(err.Error(), "would not start") {
		t.Fatalf("got %v", err)
	}
	waitRunning(t, pane, "--model opus")
	if ent, _, _ := e.store.Get("p1", sid); ent.Launch != nil && ent.Launch.Choice != nil {
		t.Fatal("the refused choice is still stored")
	}
}

func TestRecordedLaunchFor_DoesNotBorrowAnotherChatsChoice(t *testing.T) {
	e := newHibEnv(t)
	pane, sid := modelChat(t, e)
	if _, err := e.set(sid, pane.ID, proto.ChatModelRequest{Model: "sonnet"}); err != nil {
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
