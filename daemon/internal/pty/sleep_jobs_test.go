package pty

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestChannelHelpers(t *testing.T) {
	table := []byte(`  100     1  100 reck-pane-holder
  101   100  100 /home/u/.local/bin/claude --channels plugin:reck@reck
  200   101  100 /home/u/.local/bin/reck-stationd channel
  201   101  100 /home/u/.local/bin/reck-stationd channel --x
  202   101  100 /home/u/.local/bin/reck-stationd --addr=0.0.0.0:7315
  203   101  100 /bin/bash -c /home/u/.local/bin/reck-stationd channel
  204   101  100 /home/u/bin/other channel
  205   200  100 /home/u/.local/bin/reck-stationd channel
  206   101  100
  207     1  100 /home/u/.local/bin/reck-stationd channel
`)
	got := channelHelpers(table, 101)
	if len(got) != 1 || !got[200] {
		t.Fatalf("helpers = %v, want only 200", got)
	}
}

func TestCountJobs_IgnoresOnlyTheChannelHelper(t *testing.T) {
	const claude = "101 1 1 claude\n"
	const helper = "200 101 1 /x/reck-stationd channel\n"
	cases := []struct {
		name, table string
		want        int
	}{
		{"nothing", claude, 0},
		{"the helper", claude + helper, 0},
		{"a command", claude + helper + "300 101 1 /bin/bash -c x\n301 300 1 sleep 9\n", 2},
		{"something below the helper", claude + helper + "300 200 1 node\n", 1},
	}
	for _, c := range cases {
		got, err := countJobs([]byte(c.table), 101)
		if err != nil || got != c.want {
			t.Errorf("%s: got %d (%v), want %d", c.name, got, err, c.want)
		}
	}
	if _, err := countJobs([]byte(claude), 42); err == nil {
		t.Error("want an error for a pid that is not running")
	}
}

// The real thing: a chat whose Claude has the channel helper below it.
func TestHibernateSweep_SleepsWithChannelHelper(t *testing.T) {
	dir := t.TempDir()
	// "<dir>/reck-stationd channel": a shell running the script "channel",
	// which waits on a fifo nobody writes to.
	bin := filepath.Join(dir, "reck-stationd")
	if err := os.Symlink("/bin/bash", bin); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "channel"), []byte("read x < '"+fifo+"'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newHibEnvWith(t, "cd '"+dir+"'; '"+bin+"' channel & ")
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, lowMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, time.Hour)
	waitForChild(t, a)
	if n := e.mgr.hibernateSweep(time.Now()); n != 1 {
		t.Fatalf("sweep hibernated %d panes, want 1", n)
	}
}

func waitForChild(t *testing.T, p *Pane) {
	t.Helper()
	pid, _ := p.Pid()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		table, err := processTable()
		if err != nil {
			t.Fatal(err)
		}
		if len(channelHelpers(table, pid)) == 1 {
			return
		}
	}
	t.Fatal("the helper never showed up below the chat")
}

func TestHibernateSweep_SkipsUnsentText(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, lowMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	if err := a.Write([]byte("half a message")); err != nil {
		t.Fatal(err)
	}
	age(t, e, a, time.Hour)
	if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
		t.Fatalf("sweep hibernated %d panes, want 0", n)
	}
}

// A sleep stops the chat's whole scope, so a job that left Claude's
// process tree but not the scope counts too.
func TestJobsInChat_Holder(t *testing.T) {
	e := newUpgradeEnv(t)
	p := e.chat("p1")
	_, hp, _, ok := p.holderInfo()
	if !ok {
		t.Fatal("not on a holder")
	}
	claude := hp + 1
	table := []byte(itoaRow(claude, hp, "claude") + itoaRow(900001, claude, "/x/reck-stationd channel"))
	helper := chatProc{Pid: 900001, Ppid: claude, Comm: "reck-stationd"}
	check := func(what string, want int, jobs ...chatProc) {
		t.Helper()
		e.jobs = jobs
		if got := e.m.jobsInChat(p, claude, table, sessionScan{}); got != want {
			t.Errorf("%s: %d jobs, want %d", what, got, want)
		}
	}
	check("nothing", 0)
	check("the helper", 0, helper)
	check("a detached job", 1, helper, chatProc{Pid: 900002, Ppid: 1, Comm: "node"})
	if got := e.m.jobsInChat(p, claude+7, table, sessionScan{}); got != -1 {
		t.Errorf("Claude not in its holder's list: %d, want -1 (unknown)", got)
	}
	e.m.holderUp.procs = func(int, bool) (chatProcSnapshot, error) { return chatProcSnapshot{}, os.ErrPermission }
	if got := e.m.jobsInChat(p, claude, table, sessionScan{}); got != -1 {
		t.Errorf("unreadable scope: %d, want -1 (unknown)", got)
	}
	if p.State() != proto.PaneStateRunning {
		t.Error("counting must not touch the chat")
	}
}

func itoaRow(pid, ppid int, args string) string {
	return fmt.Sprintf("%d %d 1 %s\n", pid, ppid, args)
}

func TestDraft(t *testing.T) {
	type step struct {
		prompt bool
		in     string
	}
	cases := []struct {
		name  string
		steps []step
		want  bool
	}{
		{"typed", []step{{false, "hello"}}, true},
		{"sent", []step{{false, "hello"}, {false, "\r"}}, false},
		{"cleared", []step{{false, "hello"}, {false, "\x15"}}, false},
		{"answered a prompt", []step{{true, "1"}}, false},
		{"answered two prompts", []step{{true, "1"}, {true, "y"}}, false},
		// Approving fires no event: the prompt is still open here.
		{"typed while the approved tool runs", []step{{true, "1"}, {false, "n"}}, true},
		{"pasted while a prompt is open", []step{{true, "a message"}}, true},
		{"looked at afterwards", []step{{false, "hello"}, {false, "\x1b[I\x1b[O"}}, true},
	}
	now := time.Now()
	for _, c := range cases {
		p := New("p1", proto.PaneKindClaude)
		p.mu.Lock()
		for _, s := range c.steps {
			if s.prompt {
				p.prompts = append(p.prompts, openPrompt{})
			}
			p.noteInputLocked([]byte(s.in), now)
		}
		p.mu.Unlock()
		if got := p.hasDraft(now.Add(time.Hour)); got != c.want {
			t.Errorf("%s: draft %v, want %v", c.name, got, c.want)
		}
		if p.hasDraft(now.Add(25 * time.Hour)) {
			t.Errorf("%s: a day-old draft still holds the chat", c.name)
		}
	}
}

// The draft goes through the holder's meta to the next daemon, and
// looking at the chat there does not end it.
func TestDraft_SurvivesDaemonRestart(t *testing.T) {
	now := time.Now()
	p := New("p1", proto.PaneKindClaude)
	p.mu.Lock()
	p.noteInputLocked([]byte("half a message"), now)
	p.mu.Unlock()
	var meta holderPaneMeta
	if err := json.Unmarshal(p.holderMeta(nil, "/x", nil), &meta); err != nil {
		t.Fatal(err)
	}
	q := New("p1", proto.PaneKindClaude)
	q.restoreDraft(meta)
	q.mu.Lock()
	q.noteInputLocked([]byte("\x1b[I"), now)
	q.mu.Unlock()
	if !q.hasDraft(now) {
		t.Fatal("draft lost")
	}
	q.mu.Lock()
	q.noteInputLocked([]byte("\r"), now)
	q.mu.Unlock()
	if q.hasDraft(now) {
		t.Fatal("still a draft after sending it")
	}
}

func TestHibernateSweep_SkipsScheduledWork(t *testing.T) {
	for _, tool := range []string{"ScheduleWakeup", "CronCreate"} {
		e := newHibEnv(t)
		e.mgr.hibernateAfter = testHibernateAfter
		withMemory(e.mgr, lowMemory)
		a, _ := e.claudePane(t, CreatePaneOptions{})
		line := fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"content":[{"type":"tool_use","name":%q,"input":{}}]}}`+"\n",
			time.Now().Add(-30*time.Minute).UTC().Format(time.RFC3339Nano), tool)
		if err := os.WriteFile(transcriptPathFor(t, e, a), []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		age(t, e, a, time.Hour)
		if n := e.mgr.hibernateSweep(time.Now()); n != 0 {
			t.Errorf("%s: sweep hibernated %d panes, want 0", tool, n)
		}
	}
}

// Picked, then used before its turn to stop came.
func TestRunSleepPlan_RechecksBeforeStopping(t *testing.T) {
	e := newHibEnv(t)
	e.mgr.hibernateAfter = testHibernateAfter
	withMemory(e.mgr, lowMemory)
	a, _ := e.claudePane(t, CreatePaneOptions{})
	age(t, e, a, time.Hour)
	plan := e.mgr.planSleep(0)
	if len(plan.ids) != 1 {
		t.Fatalf("picked %v, want the chat", plan.ids)
	}
	now := time.Now()
	if err := os.Chtimes(transcriptPathFor(t, e, a), now, now); err != nil {
		t.Fatal(err)
	}
	if n := e.mgr.runSleepPlan(plan, "test"); n != 0 || a.State() != proto.PaneStateRunning {
		t.Fatalf("stopped a chat used since it was picked (%d)", n)
	}
}

func TestMarkUnsubmitted_IsADraft(t *testing.T) {
	p := New("p1", proto.PaneKindClaude)
	p.MarkUnsubmitted(time.Now())
	if !p.hasDraft(time.Now()) {
		t.Fatal("text stuck in the input box must keep the chat awake")
	}
}
