package chats_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/proto"
)

type capRunner struct {
	mu   sync.Mutex
	reqs []summaries.ForkRequest
}

func (r *capRunner) Run(_ context.Context, req summaries.ForkRequest) (summaries.ForkResult, error) {
	r.mu.Lock()
	r.reqs = append(r.reqs, req)
	r.mu.Unlock()
	return summaries.ForkResult{Text: "Did X. Decisions for you: none"}, nil
}

// summaryEnv: a real Manager with one Claude chat whose transcript last
// changed two hours ago (its cache is cold), and the station's scheduler
// wiring on top.
func summaryEnv(t *testing.T) (*sendEnv, *capRunner, *summaries.Scheduler, string, string) {
	t.Helper()
	e := newSendEnv(t)
	p, _ := e.pane(t, proto.PaneKindClaude)
	sid, _ := p.CurrentSession()
	dir := filepath.Join(e.home, ".claude", "projects", sessions.EncodeCwd(e.home))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	tr := filepath.Join(dir, sid+".jsonl")
	line := `{"type":"assistant","timestamp":"2026-12-03T08:00:00Z","message":{"id":"m1","model":"claude-opus-5-5","stop_reason":"end_turn","content":[{"type":"text","text":"Done."}]}}` + "\n"
	if err := os.WriteFile(tr, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(tr, old, old)
	run := &capRunner{}
	sched := &summaries.Scheduler{
		Panes:      func() []summaries.PaneView { return chats.SummaryViews(e.mgr, "station") },
		ResumeArgv: chats.ResumeArgvFor(e.mgr),
		Closed:     chats.ClosedSummaryView(e.mgr, "station"),
		Store:      summaries.NewStore(filepath.Join(t.TempDir(), "summaries")),
		Forker:     run,
		Report:     func(proto.ChatReport) {},
		MaxForks:   2,
	}
	return e, run, sched, p.ID, sid
}

func checkForkedWithResume(t *testing.T, run *capRunner, sid string) {
	t.Helper()
	run.mu.Lock()
	defer run.mu.Unlock()
	if len(run.reqs) != 1 {
		t.Fatalf("forks = %d, want 1", len(run.reqs))
	}
	got := strings.Join(run.reqs[0].PaneArgv, " ")
	if !strings.Contains(got, "--resume "+sid) || run.reqs[0].Cwd == "" {
		t.Fatalf("fork argv %q cwd %q: want the chat's resume command", got, run.reqs[0].Cwd)
	}
}

// "Summarise now" on a sleeping chat forks the command waking it would
// run; a cold cache does not stop a summary asked for by hand.
func TestSummariseNow_SleepingChat(t *testing.T) {
	e, run, sched, paneID, sid := summaryEnv(t)
	if err := e.mgr.HibernatePane(paneID); err != nil {
		t.Fatal(err)
	}
	if err := sched.SummariseNow(context.Background(), "p1", sid); err != nil {
		t.Fatal(err)
	}
	sched.Wait()
	checkForkedWithResume(t, run, sid)
	if latest, ok := sched.Store.Latest("p1", sid); !ok || latest.Kind != "summary" {
		t.Fatalf("stored %+v %v, want a summary (not an excerpt)", latest, ok)
	}
	// The settle trigger still skips the cold chat.
	sched.Tick(context.Background())
	sched.Wait()
	run.mu.Lock()
	n := len(run.reqs)
	run.mu.Unlock()
	if n != 1 {
		t.Fatalf("settle forked a cold chat: %d forks", n)
	}
}

// A closed chat is only a session row; it is summarised the same way.
func TestSummariseNow_ClosedChat(t *testing.T) {
	e, run, sched, paneID, sid := summaryEnv(t)
	if err := e.mgr.DeletePane("p1", paneID); err != nil {
		t.Fatal(err)
	}
	if err := sched.SummariseNow(context.Background(), "p1", sid); err != nil {
		t.Fatal(err)
	}
	sched.Wait()
	checkForkedWithResume(t, run, sid)
}
