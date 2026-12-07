package summaries

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

var schedBase = time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *fakeClock) set(t time.Time) { c.mu.Lock(); c.now = t; c.mu.Unlock() }

type fakeRunner struct {
	mu    sync.Mutex
	calls []ForkRequest
	text  string
	err   error
	gate  chan struct{} // when set, Run blocks until it is closed
}

func (r *fakeRunner) Run(ctx context.Context, req ForkRequest) (ForkResult, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	gate := r.gate
	r.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if r.err != nil {
		return ForkResult{}, r.err
	}
	return ForkResult{Text: r.text, CacheRead: 100, InputTokens: 3}, nil
}

func (r *fakeRunner) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.calls) }

type schedEnv struct {
	t       *testing.T
	clock   *fakeClock
	runner  *fakeRunner
	store   *Store
	sched   *Scheduler
	mu      sync.Mutex
	views   []PaneView
	reports []proto.ChatReport
	dir     string
}

func newSchedEnv(t *testing.T) *schedEnv {
	t.Helper()
	e := &schedEnv{t: t, clock: &fakeClock{now: schedBase}, runner: &fakeRunner{text: "Did X. Decisions for you: none"}, dir: t.TempDir()}
	e.store = testStore(t, filepath.Join(e.dir, "summaries"))
	e.sched = &Scheduler{
		Panes: func() []PaneView {
			e.mu.Lock()
			defer e.mu.Unlock()
			return append([]PaneView(nil), e.views...)
		},
		Store:  e.store,
		Forker: e.runner,
		Report: func(r proto.ChatReport) {
			e.mu.Lock()
			e.reports = append(e.reports, r)
			e.mu.Unlock()
		},
		Now:      e.clock.Now,
		MaxForks: 2,
	}
	return e
}

// view adds a Claude chat whose transcript is in the env's dir.
func (e *schedEnv) view(name string, origin pty.TurnOrigin) *PaneView {
	v := PaneView{
		ProjectID: "p1", ProjectName: "P1", ChatID: "station|p1|s:" + name, ChatName: name,
		SessionID: name, TranscriptPath: filepath.Join(e.dir, name+".jsonl"), Cwd: e.dir,
		Claude: true, Origin: origin, OriginAt: e.clock.Now(), Argv: []string{"claude"},
	}
	e.mu.Lock()
	e.views = append(e.views, v)
	e.mu.Unlock()
	return &e.views[len(e.views)-1]
}

func (e *schedEnv) update(name string, fn func(*PaneView)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.views {
		if e.views[i].SessionID == name {
			fn(&e.views[i])
		}
	}
}

func (e *schedEnv) get(name string) PaneView {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, v := range e.views {
		if v.SessionID == name {
			return v
		}
	}
	e.t.Fatalf("no view %s", name)
	return PaneView{}
}

// work appends assistant activity at `at` to the chat's transcript and
// marks the chat active then.
func (e *schedEnv) work(name string, at time.Time, real bool) {
	path := filepath.Join(e.dir, name+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		e.t.Fatal(err)
	}
	defer f.Close()
	write := func(content []any, stop string) {
		b, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": at.Format(time.RFC3339),
			"message": map[string]any{"id": fmt.Sprint(at.UnixNano()), "model": "claude-x", "role": "assistant", "content": content, "stop_reason": stop}})
		_, _ = f.Write(append(b, '\n'))
	}
	if real {
		for i := 0; i < 5; i++ {
			write([]any{map[string]any{"type": "tool_use", "name": "Bash"}}, "tool_use")
		}
	}
	write([]any{map[string]any{"type": "text", "text": "Short reply from " + name}}, "end_turn")
	e.stamp(name, at)
}

// reply appends one plain assistant reply.
func (e *schedEnv) reply(name string, at time.Time, text string) {
	path := filepath.Join(e.dir, name+".jsonl")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		e.t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": at.Format(time.RFC3339),
		"message": map[string]any{"id": fmt.Sprint(at.UnixNano()), "model": "claude-x", "role": "assistant",
			"content": []any{map[string]any{"type": "text", "text": text}}, "stop_reason": "end_turn"}})
	_, _ = f.Write(append(b, '\n'))
	f.Close()
	e.stamp(name, at)
}

func (e *schedEnv) stamp(name string, at time.Time) {
	e.update(name, func(v *PaneView) {
		v.Activity.LastOutput = at
		v.Activity.TranscriptMod = at
		v.EndedAt = at
	})
}

func (e *schedEnv) tickAt(at time.Time) {
	e.clock.set(at)
	e.sched.Tick(context.Background())
	e.sched.wait()
}

func (e *schedEnv) reportList() []proto.ChatReport {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]proto.ChatReport(nil), e.reports...)
}

func TestScheduler_UserTurnNeverReported(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginUser)
	e.work("c", schedBase, true)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(schedBase.Add(2 * time.Minute))
	e.tickAt(schedBase.Add(20 * time.Minute))
	if r := e.reportList(); len(r) != 0 {
		t.Fatalf("a user's turn was reported: %+v", r)
	}
}

func TestScheduler_OrchestratorTurnReportedAfterOneMinuteQuiet(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginOrchestrator)
	e.work("c", schedBase, true)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(schedBase.Add(59 * time.Second))
	if r := e.reportList(); len(r) != 0 || e.runner.count() != 0 {
		t.Fatalf("reported before a minute of quiet: %+v", r)
	}
	e.tickAt(schedBase.Add(61 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].Summary != e.runner.text || r[0].SummaryKind != "summary" || r[0].Outcome != "finished" || r[0].ChatID != "station|p1|s:c" {
		t.Fatalf("reports = %+v", r)
	}
	latest, ok := e.store.Latest("p1", "c")
	if !ok || latest.Trigger != "report" || latest.Kind != "summary" || latest.Text != e.runner.text || latest.Outcome != "finished" {
		t.Fatalf("stored = %+v %v", latest, ok)
	}
	if req := e.runner.calls[0]; req.Model != "claude-x" || req.SessionID != "c" || !req.Since.IsZero() {
		t.Fatalf("fork request = %+v", req)
	}
	// Once per orchestrator prompt.
	e.tickAt(schedBase.Add(5 * time.Minute))
	if n := len(e.reportList()); n != 1 {
		t.Fatalf("reports = %d, want 1", n)
	}
}

func TestScheduler_OrchestratorShortTurnReportsReply(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginOrchestrator)
	e.work("c", schedBase, false)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(schedBase.Add(61 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].Summary != "Short reply from c" || r[0].SummaryKind != "reply" {
		t.Fatalf("reports = %+v", r)
	}
	if e.runner.count() != 0 {
		t.Fatal("a short turn must not fork")
	}
	if _, ok := e.store.Latest("p1", "c"); ok {
		t.Fatal("a short turn stores nothing")
	}
}

func TestScheduler_ForkFailureReportsAndStoresExcerpt(t *testing.T) {
	e := newSchedEnv(t)
	e.runner.err = errors.New("boom")
	e.view("c", pty.OriginOrchestrator)
	e.work("c", schedBase, true)
	e.sched.TurnEnded(e.get("c"), "failed")
	e.tickAt(schedBase.Add(61 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].SummaryKind != "excerpt" || r[0].Summary != "Short reply from c" || r[0].Outcome != "failed" {
		t.Fatalf("reports = %+v", r)
	}
	if latest, ok := e.store.Latest("p1", "c"); !ok || latest.Kind != "excerpt" {
		t.Fatalf("stored = %+v", latest)
	}
}

func TestScheduler_BusyChatNeverSummarised(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginOrchestrator)
	e.work("c", schedBase, true)
	e.sched.TurnEnded(e.get("c"), "finished")
	for d := time.Duration(0); d <= 40*time.Minute; d += 15 * time.Second {
		at := schedBase.Add(d)
		if d%(30*time.Second) == 0 {
			e.work("c", at, true)
			e.sched.TurnEnded(e.get("c"), "finished")
		}
		e.tickAt(at)
	}
	if e.runner.count() != 0 || len(e.reportList()) != 0 {
		t.Fatalf("busy chat: forks=%d reports=%d", e.runner.count(), len(e.reportList()))
	}
	// Working counts as busy too, whatever the times say.
	e.update("c", func(v *PaneView) { v.Activity.Working = true })
	e.tickAt(schedBase.Add(60 * time.Minute))
	if e.runner.count() != 0 {
		t.Fatal("a working chat was forked")
	}
}

func TestScheduler_SettleAfterTenMinutes(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginUser)
	e.work("c", schedBase, true)
	e.tickAt(schedBase.Add(9 * time.Minute))
	if e.runner.count() != 0 {
		t.Fatal("settled before ten minutes")
	}
	e.tickAt(schedBase.Add(10*time.Minute + time.Second))
	if e.runner.count() != 1 {
		t.Fatalf("forks = %d, want 1", e.runner.count())
	}
	latest, ok := e.store.Latest("p1", "c")
	if !ok || latest.Trigger != "settle" || latest.Kind != "summary" {
		t.Fatalf("stored = %+v %v", latest, ok)
	}
	if len(e.reportList()) != 0 {
		t.Fatal("a settle summary is not reported")
	}
	// No new work: nothing more.
	e.tickAt(schedBase.Add(50 * time.Minute))
	if e.runner.count() != 1 {
		t.Fatalf("forks = %d, want still 1", e.runner.count())
	}
}

func TestScheduler_SettleNeedsRealWork(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginUser)
	e.work("c", schedBase, false)
	e.tickAt(schedBase.Add(11 * time.Minute))
	if e.runner.count() != 0 {
		t.Fatal("a short exchange was summarised")
	}
}

func TestScheduler_SettleCap30Minutes(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginUser)
	e.work("c", schedBase, true)
	first := schedBase.Add(10*time.Minute + time.Second)
	e.tickAt(first)
	if e.runner.count() != 1 {
		t.Fatal("first settle did not run")
	}
	e.work("c", first.Add(9*time.Minute), true)
	e.tickAt(first.Add(20 * time.Minute))
	if e.runner.count() != 1 {
		t.Fatal("second settle within 30 minutes")
	}
	e.tickAt(first.Add(31 * time.Minute))
	if e.runner.count() != 2 {
		t.Fatalf("forks = %d, want 2 after 30 minutes", e.runner.count())
	}
	if since := e.runner.calls[1].Since; !since.Equal(first) {
		t.Fatalf("second summary covers since %v, want %v", since, first)
	}
}

func TestScheduler_ReportIgnoresCap(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginUser)
	e.work("c", schedBase, true)
	settled := schedBase.Add(10*time.Minute + time.Second)
	e.tickAt(settled)
	turn := settled.Add(2 * time.Minute)
	e.update("c", func(v *PaneView) { v.Origin, v.OriginAt = pty.OriginOrchestrator, turn })
	e.work("c", turn, true)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(turn.Add(61 * time.Second))
	if e.runner.count() != 2 || len(e.reportList()) != 1 {
		t.Fatalf("forks=%d reports=%d, want 2 and 1", e.runner.count(), len(e.reportList()))
	}
}

// The user submits a prompt of their own inside the quiet minute: the
// orchestrator's turn is still owed, and is reported with its own reply,
// not the user's.
func TestScheduler_UserSubmitWithinQuietWindowStillReports(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginOrchestrator)
	e.work("c", schedBase, false)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.update("c", func(v *PaneView) { v.Origin, v.OriginAt = pty.OriginUser, schedBase.Add(30*time.Second) })
	e.reply("c", schedBase.Add(40*time.Second), "The user's own answer")
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(schedBase.Add(45 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].Outcome != "finished" || !strings.Contains(r[0].Summary, "Short reply from c") || strings.Contains(r[0].Summary, "user's own") {
		t.Fatalf("want the orchestrator's turn reported with its own reply, got %+v", r)
	}
	e.tickAt(schedBase.Add(5 * time.Minute))
	if len(e.reportList()) != 1 {
		t.Fatal("reported twice")
	}
	if e.runner.count() != 0 {
		t.Fatal("no fork once the user has taken the chat back")
	}
}

// Text the user typed during the orchestrator's turn starts the next turn
// at once: the orchestrator's turn is reported without waiting, as an
// excerpt when it did real work.
func TestScheduler_QueuedUserTurnReportsTheOrchestratorTurnAtOnce(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginOrchestrator)
	e.work("c", schedBase, true)
	v := e.get("c")
	v.NextStarted = true
	e.sched.TurnEnded(v, "finished")
	e.update("c", func(v *PaneView) {
		v.Origin, v.OriginAt = pty.OriginUser, schedBase.Add(time.Second)
		v.Activity.Working = true
	})
	e.tickAt(schedBase.Add(15 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].SummaryKind != "excerpt" || !strings.Contains(r[0].Summary, "Short reply from c") {
		t.Fatalf("want an immediate excerpt report, got %+v", r)
	}
}

func TestScheduler_NeedsYouImmediateOnlyForOrchestrator(t *testing.T) {
	e := newSchedEnv(t)
	e.view("o", pty.OriginOrchestrator)
	e.view("u", pty.OriginUser)
	e.sched.NeedsYou(e.get("o"), "Bash: rm -rf build")
	e.sched.NeedsYou(e.get("u"), "Bash: ls")
	r := e.reportList()
	if len(r) != 1 || r[0].Outcome != "needs you" || r[0].Summary != "Bash: rm -rf build" || r[0].ChatName != "o" {
		t.Fatalf("reports = %+v", r)
	}
	if e.runner.count() != 0 {
		t.Fatal("needs you must not fork")
	}
}

func TestScheduler_AtMostTwoForks(t *testing.T) {
	e := newSchedEnv(t)
	gate := make(chan struct{})
	e.runner.gate = gate
	for _, n := range []string{"a", "b", "c"} {
		e.view(n, pty.OriginUser)
		e.work(n, schedBase, true)
	}
	e.clock.set(schedBase.Add(11 * time.Minute))
	e.sched.Tick(context.Background())
	deadline := time.Now().Add(2 * time.Second)
	for e.runner.count() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	e.sched.Tick(context.Background())
	time.Sleep(50 * time.Millisecond)
	if n := e.runner.count(); n != 2 {
		t.Fatalf("forks running = %d, want 2", n)
	}
	busy := 0
	for _, n := range []string{"a", "b", "c"} {
		if e.sched.Busy("p1", n) {
			busy++
		}
	}
	if busy != 2 {
		t.Fatalf("busy = %d, want 2", busy)
	}
	close(gate)
	e.sched.wait()
	e.tickAt(schedBase.Add(12 * time.Minute))
	if n := e.runner.count(); n != 3 {
		t.Fatalf("forks = %d, want the third on the next tick", n)
	}
}

// Codex (not Claude) chats get no summaries and no reports. The
// orchestrator's hidden chat: TestScheduler_OrchestratorChatIsSummarisedNeverReported.
func TestScheduler_SkipsCodex(t *testing.T) {
	e := newSchedEnv(t)
	e.view("x", pty.OriginOrchestrator)
	e.update("x", func(v *PaneView) { v.Claude = false })
	for _, n := range []string{"x"} {
		e.work(n, schedBase, true)
		e.sched.TurnEnded(e.get(n), "finished")
		e.sched.NeedsYou(e.get(n), "x")
	}
	e.tickAt(schedBase.Add(2 * time.Minute))
	e.tickAt(schedBase.Add(15 * time.Minute))
	if e.runner.count() != 0 || len(e.reportList()) != 0 {
		t.Fatalf("forks=%d reports=%d", e.runner.count(), len(e.reportList()))
	}
	if err := e.sched.SummariseNow(context.Background(), "p1", "x"); !errors.Is(err, ErrNotSummarisable) {
		t.Fatalf("SummariseNow on codex: %v", err)
	}
}

func TestScheduler_SummariseNow(t *testing.T) {
	e := newSchedEnv(t)
	e.view("c", pty.OriginUser)
	e.work("c", schedBase, false)
	e.clock.set(schedBase.Add(time.Second))
	if err := e.sched.SummariseNow(context.Background(), "p1", "c"); err != nil {
		t.Fatal(err)
	}
	e.sched.wait()
	latest, ok := e.store.Latest("p1", "c")
	if !ok || latest.Trigger != "now" {
		t.Fatalf("stored = %+v %v", latest, ok)
	}
	if err := e.sched.SummariseNow(context.Background(), "p1", "nope"); err == nil {
		t.Fatal("unknown chat")
	}
	if !strings.Contains(e.runner.calls[0].Cwd, e.dir) {
		t.Fatalf("cwd = %q", e.runner.calls[0].Cwd)
	}
}

// The orchestrator's own chat (a hidden project) is summarised like any
// chat, by settle and on request, but its turns are never reported.
func TestScheduler_OrchestratorChatIsSummarisedNeverReported(t *testing.T) {
	e := newSchedEnv(t)
	v := e.view("o", pty.OriginOrchestrator)
	e.update("o", func(v *PaneView) { v.ProjectID, v.Hidden = "__reck_orchestrator__", true })
	_ = v
	e.work("o", schedBase, true)
	e.reply("o", schedBase, strings.Repeat("Orchestrator answer. ", 10))
	o := e.get("o")
	e.sched.TurnEnded(o, "finished")
	e.sched.NeedsYou(o, "Bash: ls")
	e.tickAt(schedBase.Add(2 * time.Minute))
	if n := len(e.reportList()); n != 0 {
		t.Fatalf("reports about the orchestrator's own chat: %d", n)
	}
	e.tickAt(schedBase.Add(10*time.Minute + time.Second))
	if latest, ok := e.store.Latest("__reck_orchestrator__", "o"); !ok || latest.Trigger != "settle" {
		t.Fatalf("settle: stored = %+v %v", latest, ok)
	}
	if err := e.sched.SummariseNow(context.Background(), "__reck_orchestrator__", "o"); err != nil {
		t.Fatalf("summarise now: %v", err)
	}
	e.sched.wait()
	if len(e.reportList()) != 0 {
		t.Fatal("still no report")
	}
}

// A report says when its turn started, so the app can show the turn
// (issue #281).
func TestScheduler_ReportCarriesTurnAt(t *testing.T) {
	e := newSchedEnv(t)
	turn := schedBase.Add(-3 * time.Minute)
	e.view("c", pty.OriginOrchestrator)
	e.update("c", func(v *PaneView) { v.OriginAt = turn })
	e.work("c", schedBase, false)
	e.sched.TurnEnded(e.get("c"), "finished")
	e.tickAt(schedBase.Add(61 * time.Second))
	r := e.reportList()
	if len(r) != 1 || r[0].TurnAt != turn.UTC().Format(time.RFC3339) {
		t.Fatalf("reports = %+v, want turn_at %s", r, turn.UTC().Format(time.RFC3339))
	}
}

func TestScheduler_ReportWithoutOriginHasNoTurnAt(t *testing.T) {
	e := newSchedEnv(t)
	e.view("o", pty.OriginOrchestrator)
	e.update("o", func(v *PaneView) { v.OriginAt = time.Time{} })
	e.sched.NeedsYou(e.get("o"), "Bash: ls")
	if r := e.reportList(); len(r) != 1 || r[0].TurnAt != "" {
		t.Fatalf("reports = %+v", r)
	}
}
