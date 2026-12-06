package chats_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

type sendEnv struct {
	mgr    *pty.Manager
	lister *chats.Lister
	home   string
}

// newSendEnv: "claude" and "codex" are `cat -u` behind a marker line, so
// whatever is typed into the pane is echoed back and can be asserted on.
func newSendEnv(t *testing.T) *sendEnv {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	cfg := filepath.Join(home, "projects.toml")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	storeDir, err := os.MkdirTemp("", "send-sessions-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(storeDir) })
	store, err := sessions.NewStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	agentCmd := []string{"/bin/sh", "-c", "printf 'UP\\n'; exec cat -u", "--"}
	mgr := pty.NewManagerFromConfig(pty.ManagerConfig{
		Projects:   []config.Project{{ID: "p1", Name: "P1", Cwd: home, Shell: []string{"/bin/sh"}}},
		ClaudeCmd:  agentCmd,
		CodexCmd:   agentCmd,
		ConfigPath: cfg,
		Sessions:   store,
	})
	t.Cleanup(func() {
		for _, p := range mgr.AllPanes() {
			p.Kill()
			p.WaitForExit(2 * time.Second)
		}
	})
	return &sendEnv{mgr: mgr, lister: chats.NewManagerLister(mgr, "station"), home: home}
}

func (e *sendEnv) pane(t *testing.T, kind proto.PaneKind) (*pty.Pane, string) {
	t.Helper()
	p, err := e.mgr.CreatePane("p1", kind, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	waitTail(t, p, "UP")
	sid, _ := p.CurrentSession()
	if kind == proto.PaneKindCodex {
		return p, chats.MakeID("station", "p1", p.ID, "")
	}
	return p, chats.MakeID("station", "p1", "", sid)
}

func ev(kind events.Kind) events.Event { return events.Event{Kind: kind, At: time.Now()} }

// agentTakesSubmits plays the agent's UserPromptSubmit hook: whenever text
// typed into the pane is submitted, it records user_prompt. Without it a
// Send to an idle Claude chat never sees proof and reports ErrNotSubmitted.
func agentTakesSubmits(t *testing.T, p *pty.Pane) {
	t.Helper()
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		wasTyped := false
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			_, typed := p.UnsubmittedInputAt()
			if wasTyped && !typed {
				p.RecordEvent(ev(events.KindUserPrompt))
			}
			wasTyped = typed
		}
	}()
}

func waitTail(t *testing.T, p *pty.Pane, needle string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if out := string(p.ReplayTail(1 << 16)); strings.Contains(out, needle) {
			return out
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pane never showed %q: %q", needle, p.ReplayTail(1<<16))
	return ""
}

func TestSend_TypesAndSubmits(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	agentTakesSubmits(t, p)
	queued, err := chats.Send(e.mgr, e.lister, id, "hello there", chats.SendOptions{})
	if err != nil || queued {
		t.Fatalf("send: queued=%v err=%v", queued, err)
	}
	out := waitTail(t, p, "hello there")
	if !strings.Contains(out, "\x1b[200~hello there\x1b[201~") && !strings.Contains(out, "hello there") {
		t.Fatalf("text not delivered: %q", out)
	}
}

func TestSend_MarksOrchestratorTurn(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	agentTakesSubmits(t, p)
	before := time.Now()
	if _, err := chats.Send(e.mgr, e.lister, id, "do the thing", chats.SendOptions{}); err != nil {
		t.Fatalf("send: %v", err)
	}
	o, at := p.TurnOrigin()
	if o != pty.OriginOrchestrator {
		t.Fatalf("origin = %v, want OriginOrchestrator", o)
	}
	if at.Before(before) {
		t.Fatalf("origin time %v before Send %v", at, before)
	}
}

func TestSend_QueuedWhenWorking(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	p.RecordEvent(ev(events.KindUserPrompt))
	queued, err := chats.Send(e.mgr, e.lister, id, "more", chats.SendOptions{})
	if err != nil || !queued {
		t.Fatalf("a working Claude chat takes the message as queued: queued=%v err=%v", queued, err)
	}
	waitTail(t, p, "more")
}

func TestSend_AttentionRefused(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	p.RecordEvent(ev(events.KindPermissionRequest))
	_, err := chats.Send(e.mgr, e.lister, id, "yes", chats.SendOptions{})
	if !errors.Is(err, chats.ErrChatNeedsUser) {
		t.Fatalf("want ErrChatNeedsUser, got %v", err)
	}
	if strings.Contains(string(p.ReplayTail(1<<16)), "yes") {
		t.Fatal("nothing may be typed into a permission prompt")
	}
}

func TestSend_CodexBusyRefused(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindCodex)
	p.RecordEvent(ev(events.KindSessionStart))
	p.RecordEvent(ev(events.KindUserPrompt))
	if _, err := chats.Send(e.mgr, e.lister, id, "x", chats.SendOptions{}); !errors.Is(err, chats.ErrCodexBusy) {
		t.Fatalf("want ErrCodexBusy, got %v", err)
	}
	p.RecordEvent(ev(events.KindStop))
	if _, err := chats.Send(e.mgr, e.lister, id, "now-ok", chats.SendOptions{}); err != nil {
		t.Fatalf("an idle Codex chat takes input: %v", err)
	}
	waitTail(t, p, "now-ok")
}

func TestSend_WaitsUntilReady(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	// Not ready: no session_start yet (the agent is still starting, or is
	// showing its folder-trust question).
	_, err := chats.Send(e.mgr, e.lister, id, "too-early", chats.SendOptions{ReadyTimeout: 80 * time.Millisecond})
	if !errors.Is(err, chats.ErrChatNotReady) {
		t.Fatalf("want ErrChatNotReady, got %v", err)
	}
	if strings.Contains(string(p.ReplayTail(1<<16)), "too-early") {
		t.Fatal("nothing may be typed before the agent is up")
	}
	agentTakesSubmits(t, p)
	go func() {
		time.Sleep(60 * time.Millisecond)
		p.RecordEvent(ev(events.KindSessionStart))
	}()
	if _, err := chats.Send(e.mgr, e.lister, id, "on-time", chats.SendOptions{ReadyTimeout: 3 * time.Second}); err != nil {
		t.Fatalf("send must wait for a pane that becomes ready late: %v", err)
	}
	waitTail(t, p, "on-time")
}

func TestSend_ClosedUnknownAndEmpty(t *testing.T) {
	e := newSendEnv(t)
	_, id := e.pane(t, proto.PaneKindClaude)
	if _, err := chats.Send(e.mgr, e.lister, id, "   ", chats.SendOptions{}); err == nil {
		t.Error("empty text must be refused")
	}
	if _, err := chats.Send(e.mgr, e.lister, "station|p1|s:nope", "x", chats.SendOptions{}); !errors.Is(err, chats.ErrNotFound) {
		t.Errorf("unknown chat: %v", err)
	}
	if _, err := chats.Send(e.mgr, e.lister, "local:x|p1|s:nope", "x", chats.SendOptions{}); !errors.Is(err, chats.ErrOtherMachine) {
		t.Errorf("other machine: %v", err)
	}
}

func TestSend_RefusedWhileTheUserIsTypingThere(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	agentTakesSubmits(t, p)
	if err := p.Write([]byte("half a thou")); err != nil {
		t.Fatal(err)
	}
	_, err := chats.Send(e.mgr, e.lister, id, "run the tests", chats.SendOptions{})
	if !errors.Is(err, chats.ErrChatHasDraft) {
		t.Fatalf("want ErrChatHasDraft, got %v", err)
	}
	if out := string(p.ReplayTail(1 << 16)); strings.Contains(out, "run the tests") {
		t.Fatalf("nothing may be typed into a chat with an unsent draft: %q", out)
	}
	// Once the user has sent their own text, the chat takes messages again.
	if err := p.Write([]byte("ght\r")); err != nil {
		t.Fatal(err)
	}
	if _, err := chats.Send(e.mgr, e.lister, id, "run the tests", chats.SendOptions{}); err != nil {
		t.Fatalf("after the user's submit: %v", err)
	}
	waitTail(t, p, "run the tests")
}

func TestSend_RecordsWhichOrchestratorSent(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	agentTakesSubmits(t, p)
	if _, err := chats.Send(e.mgr, e.lister, id, "do the thing", chats.SendOptions{Orchestrator: pty.Sender{ID: "o-b", Machine: "station"}}); err != nil {
		t.Fatalf("send: %v", err)
	}
	if got := p.LastTurn(); got.Origin != pty.OriginOrchestrator || got.Orchestrator != (pty.Sender{ID: "o-b", Machine: "station"}) {
		t.Fatalf("turn = %+v, want orchestrator o-b", got)
	}
}

// A turn counts as the orchestrator's only once the chat took it: text
// typed but never submitted leaves the turn unmarked.
func TestSend_NotSubmittedDoesNotMarkTheTurn(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	opts := chats.SendOptions{SubmitBudget: 200 * time.Millisecond, Orchestrator: pty.Sender{ID: "o-b", Machine: "station"}}
	if _, err := chats.Send(e.mgr, e.lister, id, "never taken", opts); !errors.Is(err, chats.ErrNotSubmitted) {
		t.Fatalf("want ErrNotSubmitted, got %v", err)
	}
	if got := p.LastTurn(); got.Origin == pty.OriginOrchestrator {
		t.Fatalf("turn = %+v, want it not marked as the orchestrator's", got)
	}
}

// #220: the chat never shows it took the text. Send says so instead of
// "sent", the text is typed once, and the next send does not append to it.
func TestSend_ReportsNotSubmittedWhenTheChatNeverTakesIt(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	opts := chats.SendOptions{SubmitBudget: 200 * time.Millisecond}
	_, err := chats.Send(e.mgr, e.lister, id, "first message", opts)
	if !errors.Is(err, chats.ErrNotSubmitted) {
		t.Fatalf("want ErrNotSubmitted, got %v", err)
	}
	// The terminal echoes the paste as ^[[200~ and cat writes it back raw;
	// count the raw copies.
	if out := waitTail(t, p, "first message"); strings.Count(out, "\x1b[200~first message") != 1 {
		t.Fatalf("the text must be pasted exactly once: %q", out)
	}
	if _, err := chats.Send(e.mgr, e.lister, id, "second", opts); !errors.Is(err, chats.ErrChatHasDraft) {
		t.Fatalf("the stuck text must count as a draft: got %v", err)
	}
}

// A sleeping chat is woken first and typed into once its new agent is up,
// so the paste and its Enter are not flushed together on wake.
func TestSend_WakesASleepingChatBeforeTyping(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	p.RecordEvent(ev(events.KindStop))
	if err := e.mgr.HibernatePane(p.ID); err != nil {
		t.Fatalf("hibernate: %v", err)
	}
	agentTakesSubmits(t, p)
	// The woken agent reports session_start once its process is up.
	go func() {
		for i := 0; i < 400; i++ {
			time.Sleep(10 * time.Millisecond)
			if p.State() == proto.PaneStateRunning && !p.ReadyForInput() {
				p.RecordEvent(ev(events.KindSessionStart))
				return
			}
		}
	}()
	if _, err := chats.Send(e.mgr, e.lister, id, "after the wake", chats.SendOptions{}); err != nil {
		t.Fatalf("send to a sleeping chat: %v", err)
	}
	out := waitTail(t, p, "after the wake")
	if strings.Count(out, "UP") < 2 || strings.LastIndex(out, "after the wake") < strings.LastIndex(out, "UP") {
		t.Fatalf("the text must be typed into the woken agent, after it came up: %q", out)
	}
}

// A second send that arrives while the first is still waiting for proof is
// checked under the input lock, after the first has marked its stuck text,
// so it is refused instead of typed onto it.
func TestSend_SecondSendDoesNotTypeOntoAStuckMessage(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	opts := chats.SendOptions{SubmitBudget: 400 * time.Millisecond}
	first := make(chan error, 1)
	go func() {
		_, err := chats.Send(e.mgr, e.lister, id, "stuck one", opts)
		first <- err
	}()
	waitTail(t, p, "stuck one")
	_, err := chats.Send(e.mgr, e.lister, id, "second one", opts)
	if !errors.Is(err, chats.ErrChatHasDraft) {
		t.Fatalf("second send: %v, want ErrChatHasDraft", err)
	}
	if err := <-first; !errors.Is(err, chats.ErrNotSubmitted) {
		t.Fatalf("first send: %v, want ErrNotSubmitted", err)
	}
	if strings.Contains(string(p.ReplayTail(1<<16)), "second one") {
		t.Fatal("the second message must not be typed onto the stuck one")
	}
}

// A subagent's tool event makes a chat look working while a dialog is
// still on screen: Send must not type into it (#277).
func TestSend_RefusedWhileAPromptIsOpenThoughWorking(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	p.RecordEvent(ev(events.KindSessionStart))
	p.RecordEvent(events.Event{Kind: events.KindPermissionRequest, At: time.Now(), Data: []byte(`{"tool_name":"Bash","tool_input":{"command":"ls"}}`)})
	p.RecordEvent(events.Event{Kind: events.KindPreTool, At: time.Now(), Data: []byte(`{"tool_name":"Read","tool_input":{"file_path":"/x"}}`)})
	if p.AgentState() != proto.AgentStateWorking {
		t.Fatalf("state %v", p.AgentState())
	}
	_, err := chats.Send(e.mgr, e.lister, id, "yes", chats.SendOptions{})
	if !errors.Is(err, chats.ErrChatNeedsUser) {
		t.Fatalf("want ErrChatNeedsUser, got %v", err)
	}
}

// A send that failed before anything reached the chat says so
// (ErrNothingSent, on top of its own error and with the same message), so
// a resumed chat's Continue can stay on offer; one that typed does not.
func TestSend_MarksFailuresBeforeAnythingWasTyped(t *testing.T) {
	e := newSendEnv(t)
	p, id := e.pane(t, proto.PaneKindClaude)
	_, err := chats.Send(e.mgr, e.lister, id, "x", chats.SendOptions{ReadyTimeout: 50 * time.Millisecond})
	if !errors.Is(err, chats.ErrNothingSent) || !errors.Is(err, chats.ErrChatNotReady) || err.Error() != chats.ErrChatNotReady.Error() {
		t.Fatalf("not ready: got %v", err)
	}
	p.RecordEvent(ev(events.KindSessionStart))
	p.RecordEvent(ev(events.KindPermissionRequest))
	if _, err := chats.Send(e.mgr, e.lister, id, "x", chats.SendOptions{}); !errors.Is(err, chats.ErrNothingSent) || !errors.Is(err, chats.ErrChatNeedsUser) {
		t.Fatalf("needs user: got %v", err)
	}
	p.RecordEvent(ev(events.KindStop))
	_, err = chats.Send(e.mgr, e.lister, id, "typed", chats.SendOptions{SubmitBudget: 200 * time.Millisecond})
	if !errors.Is(err, chats.ErrNotSubmitted) || errors.Is(err, chats.ErrNothingSent) {
		t.Fatalf("typed but not taken: got %v", err)
	}
}
