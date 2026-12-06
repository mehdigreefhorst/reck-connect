package pty

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	rproto "github.com/rudie-verweij/reck-connect/proto"
)

// Phase 10: idle chats on an old holder build are slept and woken onto the
// current one, and only when that is safe.

// upgradeEnv is a manager whose chats start on fake holders of build v1;
// setCurrent switches the build new holders get.
type upgradeEnv struct {
	t    *testing.T
	host *fakeHolderHost
	env  *reattachEnv
	m    *Manager
	// jobs, when set, are extra processes in every chat.
	jobs []chatProc
}

func newUpgradeEnv(t *testing.T) *upgradeEnv {
	t.Helper()
	restoreHolderHost(t)
	prevGOOS := holderUpgradeGOOS
	holderUpgradeGOOS = "linux"
	t.Cleanup(func() { holderUpgradeGOOS = prevGOOS })
	host := newFakeHolderHost(t)
	host.version = "v1"
	setPaneHolderHost(host)
	e := &upgradeEnv{t: t, host: host, env: newReattachEnv(t, `exec cat`)}
	e.m = e.env.manager()
	// One "minute" of the setting is a millisecond: idle 30 ms, gap 5 ms.
	e.m.SetHolderUpgradeMinute(time.Millisecond)
	// Off by default (review); these tests turn it on.
	on := true
	if _, err := e.m.UpdateHolderUpgradeSettings(rproto.HolderUpgradeSettingsUpdate{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	e.m.holderUp.procs = func(holderPid int, _ bool) (chatProcSnapshot, error) {
		procs := map[int]chatProc{
			holderPid:     {Pid: holderPid, Ppid: 1, Comm: "reck-pane-holde", Start: 1000},
			holderPid + 1: {Pid: holderPid + 1, Ppid: holderPid, Comm: "claude", Start: 1000},
		}
		members := []int{holderPid, holderPid + 1}
		for _, j := range e.jobs {
			procs[j.Pid] = j
			members = append(members, j.Pid)
		}
		return chatProcSnapshot{Members: members, Procs: procs}, nil
	}
	return e
}

func (e *upgradeEnv) setCurrent(v string) {
	e.host.mu.Lock()
	e.host.version = v
	e.host.mu.Unlock()
}

func (e *upgradeEnv) chat(projectID string) *Pane {
	e.t.Helper()
	p, err := e.m.CreatePane(projectID, rproto.PaneKindClaude, 80, 24)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { killAndSettle(e.t, p) })
	sid, _ := p.CurrentSession()
	p.mu.Lock()
	cwd := p.Cwd
	p.mu.Unlock()
	writeFakeTranscript(e.t, cwd, sid)
	return p
}

// idle backdates everything that counts as use, the transcript's last
// write included, and has the agent report idle (as its Stop hook does).
func idle(p *Pane) {
	old := time.Now().Add(-time.Hour)
	p.RecordEvent(events.Event{Kind: events.KindStop, At: old})
	p.mu.Lock()
	p.startedAt, p.lastOutputAt, p.lastInputAt = old, old, time.Time{}
	p.mu.Unlock()
	if path := transcriptOf(p); path != "" {
		_ = os.Chtimes(path, old, old)
	}
}

func transcriptOf(p *Pane) string {
	sid, _ := p.CurrentSession()
	if sid == "" {
		return ""
	}
	p.mu.Lock()
	cwd := p.Cwd
	p.mu.Unlock()
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude", "projects", sessions.EncodeCwd(cwd), sid+".jsonl")
}

// appendTranscript adds lines to the chat's transcript without counting
// as use (its mtime stays an hour back).
func appendTranscript(t *testing.T, p *Pane, lines ...string) {
	t.Helper()
	path := transcriptOf(p)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range lines {
		if _, err := f.WriteString(l + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	_ = f.Close()
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(path, old, old)
}

// tsLine is a transcript line at "since the chat started" (half an hour
// ago; idle() puts the start an hour back).
func tsLine(body string) string {
	at := time.Now().Add(-30 * time.Minute).UTC().Format(time.RFC3339Nano)
	return `{"timestamp":"` + at + `",` + body + `}`
}

func versionOf(t *testing.T, p *Pane) string {
	t.Helper()
	v, _, _, ok := p.holderInfo()
	if !ok {
		t.Fatalf("pane %s is not on a holder (state %s)", p.ID, p.State())
	}
	return v
}

func TestHolderUpgrade_idleChatMovesToTheCurrentBuild(t *testing.T) {
	e := newUpgradeEnv(t)
	p := e.chat("p1")
	sid, _ := p.CurrentSession()
	if st := e.m.HolderStatus(); st.Current != "v1" || st.PendingUpgrade != 0 {
		t.Fatalf("before: status = %+v", st)
	}
	e.setCurrent("v2")
	idle(p)
	if st := e.m.HolderStatus(); st.Current != "v2" || st.PendingUpgrade != 1 {
		t.Fatalf("pending: status = %+v", st)
	}

	if !e.m.holderUpgradeTick(time.Now()) {
		t.Fatal("tick did not upgrade the idle chat")
	}
	if got := versionOf(t, p); got != "v2" {
		t.Fatalf("version after upgrade = %q, want v2", got)
	}
	// Silent: no "Sleeping…" line is left in the chat's output.
	if strings.Contains(string(p.ReplayTail(64<<10)), SleepingLine) {
		t.Fatal("the upgrade left the sleeping line in the output")
	}
	if p.State() != rproto.PaneStateRunning {
		t.Fatalf("state = %s, want running", p.State())
	}
	if got, _ := p.CurrentSession(); got != sid {
		t.Fatalf("session = %s, want %s", got, sid)
	}
	st := e.m.HolderStatus()
	if st.Upgraded != 1 || st.PendingUpgrade != 0 || st.UpgradeFailed != 0 || st.Versions["v2"] != 1 {
		t.Fatalf("after: status = %+v", st)
	}
	ent, ok, err := e.env.store.Get("p1", sid)
	if err != nil || !ok || ent.LastSleep == nil || ent.LastSleep.Reason != rproto.SleepReasonHolderUpgrade {
		t.Fatalf("session row sleep record = %+v (%v %v)", ent.LastSleep, ok, err)
	}
	if ent.Awake == nil || !*ent.Awake {
		t.Fatal("session row not marked awake after the wake")
	}
	// Nothing left to do.
	if e.m.holderUpgradeTick(time.Now().Add(time.Hour)) {
		t.Fatal("a second tick upgraded again")
	}
}

// Each rule that holds a chat back, checked with the cheap rules and with
// a full tick.
func TestHolderUpgrade_skipsUnsafeChats(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *upgradeEnv, p *Pane)
		why   string // in upgradeCheck's or upgradeDeepCheck's reason
	}{
		{"agent working", func(_ *upgradeEnv, p *Pane) {
			p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
		}, "agent is working"},
		// Review M1: only a reported idle counts, not "unknown".
		{"agent state unknown", func(_ *upgradeEnv, p *Pane) {
			p.mu.Lock()
			p.agentState = rproto.AgentStateUnknown
			p.mu.Unlock()
		}, "agent is unknown"},
		// Review M2: someone has it open, or touched it lately (focus and
		// mouse reports are input too).
		{"open in a window", func(_ *upgradeEnv, p *Pane) {
			id, _, _, _, _ := p.Subscribe(make(chan []byte, 8), make(chan rproto.Stoplight, 8), make(chan int, 1), make(chan string, 1))
			_ = id
		}, "open in a window"},
		{"input or a focus report within 10 minutes", func(e *upgradeEnv, p *Pane) {
			five := 5
			if _, err := e.m.UpdateHolderUpgradeSettings(rproto.HolderUpgradeSettingsUpdate{IdleMinutes: &five}); err != nil {
				panic(err)
			}
			p.mu.Lock()
			p.lastInputAt = time.Now().Add(-7 * time.Millisecond) // 7 "minutes"
			p.mu.Unlock()
		}, "input "},
		// Review H3: a background subagent writes its own transcript.
		{"a subagent wrote lately", func(_ *upgradeEnv, p *Pane) {
			dir := strings.TrimSuffix(transcriptOf(p), ".jsonl") + "/subagents"
			if err := os.MkdirAll(dir, 0o700); err != nil {
				panic(err)
			}
			if err := os.WriteFile(dir+"/agent-a1.jsonl", []byte("{}\n"), 0o600); err != nil {
				panic(err)
			}
		}, "used "},
		// Review H2: scheduled work that lives only in Claude's memory.
		{"a session-only cron", func(e *upgradeEnv, p *Pane) {
			appendTranscript(e.t, p, tsLine(`"type":"assistant","message":{"content":[{"type":"tool_use","name":"CronCreate","input":{"cron":"*/5 * * * *","prompt":"check","recurring":true}}]}`))
		}, "scheduled"},
		{"a recent ScheduleWakeup (/loop)", func(e *upgradeEnv, p *Pane) {
			appendTranscript(e.t, p, tsLine(`"type":"assistant","message":{"content":[{"type":"tool_use","name":"ScheduleWakeup","input":{"delaySeconds":1200}}]}`))
		}, "scheduled"},
		// Review M3: what a resume would not bring back.
		{"permission mode changed", func(e *upgradeEnv, p *Pane) {
			appendTranscript(e.t, p, tsLine(`"type":"user","message":{"content":"hi"}`),
				`{"type":"permission-mode","permissionMode":"default"}`,
				`{"type":"permission-mode","permissionMode":"plan"}`)
		}, "permission mode"},
		// Review N3: one mode, but not the one a wake starts with.
		{"a mode other than the launch's", func(e *upgradeEnv, p *Pane) {
			appendTranscript(e.t, p, tsLine(`"type":"user","message":{"content":"hi"}`),
				`{"type":"permission-mode","permissionMode":"plan"}`)
		}, "permission mode"},
		// Review N1: an MCP tool's child started after this run's first
		// prompt, though within 90 s of Claude, is a job.
		{"a child started after the first prompt", func(e *upgradeEnv, p *Pane) {
			_, hp, _, _ := p.holderInfo()
			e.jobs = []chatProc{
				{Pid: 8800, Ppid: hp + 1, Comm: "node", Stdin: "socket:[1]", Start: 1000 + 10*clockTicksPerSecond},
				{Pid: 8801, Ppid: 8800, Comm: "vite", Stdin: "pipe:[2]", Start: 1000 + 40*clockTicksPerSecond},
			}
			p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: p.StartedAt().Add(20 * time.Second)})
			p.RecordEvent(events.Event{Kind: events.KindStop, At: p.StartedAt().Add(25 * time.Second)})
		}, "vite[8801]"},
		{"/model used", func(e *upgradeEnv, p *Pane) {
			appendTranscript(e.t, p, tsLine(`"type":"user","message":{"content":"<command-name>/model</command-name>\n<command-args>opus</command-args>"}`))
		}, "/model"},
		{"/add-dir used", func(e *upgradeEnv, p *Pane) {
			appendTranscript(e.t, p, tsLine(`"type":"user","message":{"content":"<command-name>/add-dir</command-name>\n<command-args>/x</command-args>"}`))
		}, "/add-dir"},
		{"permission prompt open", func(_ *upgradeEnv, p *Pane) {
			p.mu.Lock()
			p.prompts = append(p.prompts, openPrompt{key: "Bash {}"})
			p.mu.Unlock()
		}, "prompt or question is open"},
		{"unsent typed text", func(_ *upgradeEnv, p *Pane) {
			if err := p.Write([]byte("half a messa")); err != nil {
				panic(err)
			}
			idle(p)
		}, "not sent yet"},
		{"used recently", func(_ *upgradeEnv, p *Pane) {
			p.mu.Lock()
			p.startedAt = time.Now()
			p.mu.Unlock()
		}, "used "},
		{"recent output", func(_ *upgradeEnv, p *Pane) {
			p.mu.Lock()
			p.lastOutputAt = time.Now()
			p.mu.Unlock()
		}, "wrote output"},
		{"a job runs in the chat", func(e *upgradeEnv, p *Pane) {
			_, hp, _, _ := p.holderInfo()
			e.jobs = []chatProc{{Pid: 7777, Ppid: hp + 1, Comm: "bash", Stdin: "/dev/null"}}
		}, "something besides Claude runs"},
		{"kept awake by the user", func(e *upgradeEnv, p *Pane) {
			if err := e.m.SetPaneKeepAwake(p.ProjectID, p.ID, true); err != nil {
				panic(err)
			}
		}, "kept awake"},
		{"guard vetoes", func(e *upgradeEnv, _ *Pane) {
			e.m.SetHolderUpgradeGuard(func(*Pane) string { return "busy elsewhere" })
		}, "busy elsewhere"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newUpgradeEnv(t)
			e.t = t
			p := e.chat("p1")
			e.setCurrent("v2")
			idle(p)
			tc.setup(e, p)
			cfg := e.m.holderUpgradeCfg()
			c, pending, why := e.m.upgradeCheck(p, "v2", cfg, time.Now(), time.Millisecond)
			if !pending {
				t.Fatal("chat on v1 not pending")
			}
			if why == "" {
				why = e.m.upgradeDeepCheck(c)
			}
			if !strings.Contains(why, tc.why) {
				t.Fatalf("reason = %q, want it to mention %q", why, tc.why)
			}
			if e.m.holderUpgradeTick(time.Now()) {
				t.Fatal("tick upgraded a chat it must leave alone")
			}
			if got := versionOf(t, p); got != "v1" {
				t.Fatalf("version = %q, want v1 (untouched)", got)
			}
			if p.State() != rproto.PaneStateRunning {
				t.Fatalf("state = %s", p.State())
			}
		})
	}
}

// Machine-wide gates: the setting, the switch, degraded holders, macOS.
func TestHolderUpgrade_inertWhenOffDegradedOrDarwin(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *upgradeEnv)
	}{
		{"setting off", func(e *upgradeEnv) {
			off := false
			if _, err := e.m.UpdateHolderUpgradeSettings(rproto.HolderUpgradeSettingsUpdate{Enabled: &off}); err != nil {
				panic(err)
			}
		}},
		{"switch off", func(*upgradeEnv) { DisablePaneHolders() }},
		{"degraded (adopt only)", func(e *upgradeEnv) { setAdoptOnlyHolderHost(e.host, "no holder binary") }},
		{"darwin", func(*upgradeEnv) { holderUpgradeGOOS = "darwin" }},
		{"current build unknown", func(e *upgradeEnv) { setPaneHolderHost(noBuildHost{e.host}) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newUpgradeEnv(t)
			p := e.chat("p1")
			e.setCurrent("v2")
			idle(p)
			tc.setup(e)
			if e.m.holderUpgradeTick(time.Now()) {
				t.Fatal("tick upgraded a chat")
			}
			if got := versionOf(t, p); got != "v1" {
				t.Fatalf("version = %q, want v1", got)
			}
		})
	}
}

// noBuildHost is a host that cannot say which build it starts.
type noBuildHost struct{ holderHost }

func TestHolderUpgrade_settingsAvailability(t *testing.T) {
	e := newUpgradeEnv(t)
	if s := e.m.HolderUpgradeSettings(); !s.Available || !s.Enabled || s.IdleMinutes != DefaultHolderUpgradeIdleMinutes || s.Paused != "" {
		t.Fatalf("station settings = %+v", s)
	}
	holderUpgradeGOOS = "darwin"
	if s := e.m.HolderUpgradeSettings(); s.Available || s.Note == "" {
		t.Fatalf("darwin settings = %+v, want unavailable with a note", s)
	}
	holderUpgradeGOOS = "linux"
	setAdoptOnlyHolderHost(e.host, "no holder binary")
	if s := e.m.HolderUpgradeSettings(); s.Available || !strings.Contains(s.Note, "degraded") {
		t.Fatalf("degraded settings = %+v", s)
	}
}

// One chat per tick, and the next only after the gap.
func TestHolderUpgrade_oneAtATimeWithAGap(t *testing.T) {
	e := newUpgradeEnv(t)
	e.m.SetHolderUpgradeMinute(time.Millisecond)
	if _, err := e.m.UpdateHolderUpgradeSettings(rproto.HolderUpgradeSettingsUpdate{GapMinutes: intp(240)}); err != nil {
		t.Fatal(err)
	}
	a, b := e.chat("p1"), e.chat("p2")
	e.setCurrent("v2")
	idle(a)
	idle(b)
	// a has been idle longest: it goes first.
	a.mu.Lock()
	a.startedAt = a.startedAt.Add(-time.Hour)
	a.mu.Unlock()

	if !e.m.holderUpgradeTick(time.Now()) {
		t.Fatal("first tick did nothing")
	}
	if versionOf(t, a) != "v2" || versionOf(t, b) != "v1" {
		t.Fatalf("after one tick: a=%s b=%s, want only a (longest idle) moved", versionOf(t, a), versionOf(t, b))
	}
	idle(a)
	if e.m.holderUpgradeTick(time.Now()) {
		t.Fatal("second tick within the gap upgraded another chat")
	}
	if versionOf(t, b) != "v1" {
		t.Fatal("b moved within the gap")
	}
	if !e.m.holderUpgradeTick(time.Now().Add(time.Second)) {
		t.Fatal("tick after the gap did nothing")
	}
	if versionOf(t, b) != "v2" {
		t.Fatalf("b = %s after the gap", versionOf(t, b))
	}
}

func intp(n int) *int { return &n }

// A wake that lands on a holder of another build is counted and that chat
// is not tried again for that build.
func TestHolderUpgrade_failedLandingIsNotRetried(t *testing.T) {
	e := newUpgradeEnv(t)
	p := e.chat("p1")
	e.host.mu.Lock()
	e.host.current = "v2" // reported as current, but Start still makes v1
	e.host.mu.Unlock()
	idle(p)
	if !e.m.holderUpgradeTick(time.Now()) {
		t.Fatal("tick did not try")
	}
	st := e.m.HolderStatus()
	if st.UpgradeFailed != 1 || st.Upgraded != 0 || st.PendingUpgrade != 1 {
		t.Fatalf("status = %+v", st)
	}
	if p.State() != rproto.PaneStateRunning {
		t.Fatalf("chat not running after the cycle: %s", p.State())
	}
	idle(p)
	if e.m.holderUpgradeTick(time.Now().Add(time.Hour)) {
		t.Fatal("a failed chat was tried again")
	}
}

// Orchestrator chats (hidden projects): a longer idle time, never with the
// setting at 0, never while the guard says it has work in flight.
func TestHolderUpgrade_orchestratorChats(t *testing.T) {
	e := newUpgradeEnv(t)
	if err := e.m.EnsureHiddenProject("__orch_test__", "Orchestrator", e.env.dir, ""); err != nil {
		t.Fatal(err)
	}
	p := e.chat("__orch_test__")
	// Orchestrator panes are kept awake by the daemon; that does not hold
	// them back (they wake again at once).
	if err := e.m.SetPaneKeepAwake(p.ProjectID, p.ID, true); err != nil {
		t.Fatal(err)
	}
	e.setCurrent("v2")
	e.m.SetHolderUpgradeMinute(time.Second)
	cfg := e.m.holderUpgradeCfg()

	// Idle 60 s: enough for a chat (30 "minutes" = 30 s), not for an
	// orchestrator (120 s).
	idle(p)
	p.mu.Lock()
	p.startedAt = time.Now().Add(-60 * time.Second)
	p.mu.Unlock()
	if _, _, why := e.m.upgradeCheck(p, "v2", cfg, time.Now(), time.Second); !strings.HasPrefix(why, "used ") {
		t.Fatalf("orchestrator idle 60s: reason = %q, want held as recently used", why)
	}

	p.mu.Lock()
	p.startedAt = time.Now().Add(-time.Hour)
	p.mu.Unlock()
	busy := "a chat it started is still working"
	e.m.SetHolderUpgradeGuard(func(q *Pane) string {
		if q.ID == p.ID {
			return busy
		}
		return ""
	})
	if _, _, why := e.m.upgradeCheck(p, "v2", cfg, time.Now(), time.Second); why != busy {
		t.Fatalf("busy orchestrator: reason = %q", why)
	}
	if e.m.holderUpgradeTick(time.Now()) {
		t.Fatal("busy orchestrator upgraded")
	}

	never := 0
	if _, err := e.m.UpdateHolderUpgradeSettings(rproto.HolderUpgradeSettingsUpdate{OrchestratorIdleMinutes: &never}); err != nil {
		t.Fatal(err)
	}
	e.m.SetHolderUpgradeGuard(nil)
	if _, _, why := e.m.upgradeCheck(p, "v2", e.m.holderUpgradeCfg(), time.Now(), time.Second); !strings.Contains(why, "not upgraded") {
		t.Fatalf("orchestrator setting 0: reason = %q", why)
	}

	two := 120
	if _, err := e.m.UpdateHolderUpgradeSettings(rproto.HolderUpgradeSettingsUpdate{OrchestratorIdleMinutes: &two}); err != nil {
		t.Fatal(err)
	}
	if !e.m.holderUpgradeTick(time.Now()) {
		t.Fatal("idle orchestrator with nothing in flight not upgraded")
	}
	if versionOf(t, p) != "v2" {
		t.Fatalf("orchestrator on %s", versionOf(t, p))
	}
}

// Holders left alone at boot (held elsewhere) are not panes: the rule
// never reaches them, and only real panes count as pending.
func TestHolderUpgrade_heldElsewhereUntouched(t *testing.T) {
	e := newUpgradeEnv(t)
	e.setCurrent("v2")
	other := newFakeHolder(t)
	other.version = "v1"
	e.host.mu.Lock()
	e.host.holders["/fake/p_elsewhere.sock"] = other
	e.host.mu.Unlock()
	e.m.holderStatusMu.Lock()
	if e.m.heldElsewhere == nil {
		e.m.heldElsewhere = map[string]heldHolder{}
	}
	e.m.heldElsewhere["p_elsewhere"] = heldHolder{sock: "/fake/p_elsewhere.sock", projectID: "p1", reason: "incompatible", host: e.host}
	e.m.holderStatusMu.Unlock()
	if e.m.holderUpgradeTick(time.Now()) {
		t.Fatal("tick acted with no pane to upgrade")
	}
	if other.count("stop") != 0 || other.count("attach") != 0 {
		t.Fatalf("held-elsewhere holder was touched: %v", other.calls)
	}
	if st := e.m.HolderStatus(); st.PendingUpgrade != 0 {
		t.Fatalf("pending = %d, want 0", st.PendingUpgrade)
	}
}

// With real holders (in process): a chat started on build v1 survives a
// restart onto a daemon whose holders are v2, is upgraded, keeps its pane
// id and session, and its new process answers input.
func TestHolderUpgrade_realHoldersAcrossARestart(t *testing.T) {
	restoreHolderHost(t)
	prevGOOS := holderUpgradeGOOS
	holderUpgradeGOOS = "linux"
	t.Cleanup(func() { holderUpgradeGOOS = prevGOOS })
	host := &inprocHolderHost{t: t, dir: shortTempDir(t), version: "v1"}
	setPaneHolderHost(host)
	env := newReattachEnv(t, `echo up; exec cat`)
	scrollDir := t.TempDir() // phase 7's saved output, kept as in the daemon
	m1 := env.manager()
	m1.scrollback = newScrollbackStore(scrollDir)
	p1, err := m1.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	waitReplay(t, p1, "up")
	sid, _ := p1.CurrentSession()
	writeFakeTranscript(t, env.dir, sid)
	p1.RecordEvent(events.Event{Kind: events.KindStop})
	shutdownAndWait(t, m1)

	host.version = "v2" // the new install
	m2 := env.manager()
	m2.scrollback = newScrollbackStore(scrollDir)
	m2.SetHolderUpgradeMinute(time.Millisecond)
	on := true
	if _, err := m2.UpdateHolderUpgradeSettings(rproto.HolderUpgradeSettingsUpdate{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	t.Cleanup(func() { killAndSettle(t, p2) })
	if v := versionOf(t, p2); v != "v1" {
		t.Fatalf("reattached on %q, want v1", v)
	}
	if st := m2.HolderStatus(); st.Current != "v2" || st.PendingUpgrade != 1 {
		t.Fatalf("status = %+v", st)
	}
	// The holders run in this test process: the chat's own pid stands in
	// for the process tree.
	pid, _ := p2.Pid()
	m2.holderUp.procs = func(hp int, _ bool) (chatProcSnapshot, error) {
		return chatProcSnapshot{Members: []int{pid}, Procs: map[int]chatProc{pid: {Pid: pid, Ppid: hp}}}, nil
	}
	// The reattach's redraw may still be arriving; once it has, the chat
	// is idle and the tick upgrades it.
	deadline := time.Now().Add(5 * time.Second)
	for {
		idle(p2)
		if m2.holderUpgradeTick(time.Now()) {
			break
		}
		if time.Now().After(deadline) {
			m2.holderUp.mu.Lock()
			held := m2.holderUp.held
			m2.holderUp.mu.Unlock()
			t.Fatalf("no upgrade once the reattach output settled; held: %v", held)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if v := versionOf(t, p2); v != "v2" {
		t.Fatalf("after upgrade on %q, want v2", v)
	}
	if got, _ := p2.CurrentSession(); got != sid {
		t.Fatalf("session %s, want %s", got, sid)
	}
	waitFor(t, 5*time.Second, "woken child output", func() bool {
		return strings.Count(string(p2.ReplayTail(64<<10)), "up") >= 2
	})
	if err := p2.Write([]byte("ping\r")); err != nil {
		t.Fatal(err)
	}
	waitReplay(t, p2, "ping")
	if st := m2.HolderStatus(); st.Upgraded != 1 || st.Versions["v2"] != 1 || st.PendingUpgrade != 0 {
		t.Fatalf("status after = %+v", st)
	}
	// Silent: no sleeping line, no phase-7 "resumed" separator, no
	// Continue offer.
	tail := string(p2.ReplayTail(64 << 10))
	if strings.Contains(tail, SleepingLine) || strings.Contains(tail, "resumed after") {
		t.Fatalf("upgrade left a visible line: %q", tail)
	}
	if p2.ContinueOffered() {
		t.Fatal("upgrade offered Continue")
	}
}

// Review M1: when another rule puts the chat to sleep between the check
// and the upgrade's own sleep, the upgrade leaves it asleep (it does not
// wake it) and leaves no quiet flag behind for a later sleep.
func TestHolderUpgrade_sleptByAnotherRuleFirstIsNotWoken(t *testing.T) {
	e := newUpgradeEnv(t)
	p := e.chat("p1")
	e.setCurrent("v2")
	idle(p)
	cfg := e.m.holderUpgradeCfg()
	c, _, why := e.m.upgradeCheck(p, "v2", cfg, time.Now(), time.Millisecond)
	if why != "" {
		t.Fatalf("not a candidate: %s", why)
	}
	if err := e.m.HibernatePane(p.ID); err != nil { // the memory rule, say
		t.Fatal(err)
	}
	if e.m.upgradeHolderChat(c, "v2", time.Now()) {
		t.Fatal("upgrade went ahead on a chat another rule put to sleep")
	}
	if !p.IsHibernated() {
		t.Fatalf("state = %s, want still asleep", p.State())
	}
	p.mu.Lock()
	quiet := p.quietSleep
	p.mu.Unlock()
	if quiet {
		t.Fatal("quiet flag left set")
	}
	if !strings.Contains(string(p.ReplayTail(64<<10)), SleepingLine) {
		t.Fatal("the other rule's sleep lost its sleeping line")
	}
}

// Review H1: a new build whose holder cannot start must not end chats.
// The chat stays asleep (the usual line, waking on input) and no further
// chat is upgraded to that build until another install.
func TestHolderUpgrade_wakeFailureKeepsTheChatAndPausesUpgrades(t *testing.T) {
	e := newUpgradeEnv(t)
	a, b := e.chat("p1"), e.chat("p2")
	e.setCurrent("v2")
	idle(a)
	idle(b)
	a.mu.Lock()
	a.startedAt = a.startedAt.Add(-time.Hour)
	a.mu.Unlock()
	e.host.mu.Lock()
	e.host.startErr = errors.New("holder v2 crashed at start")
	e.host.mu.Unlock()

	if !e.m.holderUpgradeTick(time.Now()) {
		t.Fatal("tick did not try")
	}
	if a.State() != rproto.PaneStateHibernated {
		t.Fatalf("chat state = %s, want asleep (not ended)", a.State())
	}
	if !strings.Contains(string(a.ReplayTail(64<<10)), SleepingLine) {
		t.Fatal("a chat kept asleep after a failed wake must show the sleeping line")
	}
	if st := e.m.HolderStatus(); st.UpgradeFailed != 1 || !strings.Contains(st.UpgradesPaused, "v2") {
		t.Fatalf("status = %+v", st)
	}
	if s := e.m.HolderUpgradeSettings(); !strings.Contains(s.Paused, "v2") {
		t.Fatalf("settings = %+v, want the pause explained", s)
	}
	// Paused for v2: b is left alone, even after the gap.
	if e.m.holderUpgradeTick(time.Now().Add(time.Hour)) {
		t.Fatal("upgrades went on to a build that failed to start")
	}
	if versionOf(t, b) != "v1" {
		t.Fatal("b was touched")
	}
	// The holder works again (a fixed install, a new build): input wakes
	// a, and b is upgraded.
	e.host.mu.Lock()
	e.host.startErr = nil
	e.host.mu.Unlock()
	e.setCurrent("v3")
	if err := e.m.WakePane(a.ID); err != nil {
		t.Fatalf("wake after the fix: %v", err)
	}
	idle(b)
	if !e.m.holderUpgradeTick(time.Now().Add(2 * time.Hour)) {
		t.Fatal("tick after a new install did nothing")
	}
	if versionOf(t, b) != "v3" && versionOf(t, a) != "v3" {
		t.Fatal("no chat moved to the new build")
	}
}

// Session state that a resume keeps, or that is not since this start,
// does not hold a chat back.
func TestHolderUpgrade_harmlessTranscriptDoesNotHold(t *testing.T) {
	cases := map[string][]string{
		"a durable cron": {tsLine(`"type":"assistant","message":{"content":[{"type":"tool_use","name":"CronCreate","input":{"cron":"0 9 * * *","prompt":"x","durable":true}}]}`)},
		"a cron before this start": {`{"timestamp":"` + time.Now().Add(-2*time.Hour).UTC().Format(time.RFC3339Nano) +
			`","type":"assistant","message":{"content":[{"type":"tool_use","name":"CronCreate","input":{"cron":"* * * * *","prompt":"x"}}]}}`},
		"the launch's permission mode": {tsLine(`"type":"user","message":{"content":"hi"}`),
			`{"type":"permission-mode","permissionMode":"default"}`, `{"type":"permission-mode","permissionMode":"default"}`},
		"a ScheduleWakeup over a day ago": {`{"timestamp":"` + time.Now().Add(-26*time.Hour).UTC().Format(time.RFC3339Nano) +
			`","type":"assistant","message":{"content":[{"type":"tool_use","name":"ScheduleWakeup","input":{}}]}}`},
	}
	for name, lines := range cases {
		t.Run(name, func(t *testing.T) {
			e := newUpgradeEnv(t)
			p := e.chat("p1")
			e.setCurrent("v2")
			idle(p)
			if name == "a ScheduleWakeup over a day ago" {
				p.mu.Lock()
				p.startedAt = time.Now().Add(-48 * time.Hour)
				p.mu.Unlock()
			}
			appendTranscript(t, p, lines...)
			c, _, why := e.m.upgradeCheck(p, "v2", e.m.holderUpgradeCfg(), time.Now(), time.Millisecond)
			if why == "" {
				why = e.m.upgradeDeepCheck(c)
			}
			if why != "" {
				t.Fatalf("held: %s", why)
			}
		})
	}
}

// Review N1: helpers started before this run's first prompt still pass.
func TestHolderUpgrade_helpersBeforeTheFirstPromptPass(t *testing.T) {
	e := newUpgradeEnv(t)
	p := e.chat("p1")
	e.setCurrent("v2")
	idle(p)
	_, hp, _, _ := p.holderInfo()
	e.jobs = []chatProc{{Pid: 8800, Ppid: hp + 1, Comm: "node", Stdin: "socket:[1]", Start: 1000 + 40*clockTicksPerSecond}}
	p.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: p.StartedAt().Add(60 * time.Second)})
	p.RecordEvent(events.Event{Kind: events.KindStop, At: p.StartedAt().Add(70 * time.Second)})
	c, _, why := e.m.upgradeCheck(p, "v2", e.m.holderUpgradeCfg(), time.Now(), time.Millisecond)
	if why == "" {
		why = e.m.upgradeDeepCheck(c)
	}
	if why != "" {
		t.Fatalf("held: %s", why)
	}
}

// M4 note: a process of the chat outside its scope is logged once per
// pane, so it is clear why that chat is never upgraded.
func TestHolderUpgrade_outsideTheScopeNotedOnce(t *testing.T) {
	e := newUpgradeEnv(t)
	p := e.chat("p1")
	e.setCurrent("v2")
	idle(p)
	_, hp, _, _ := p.holderInfo()
	read := e.m.holderUp.procs
	e.m.holderUp.procs = func(holderPid int, scoped bool) (chatProcSnapshot, error) {
		s, err := read(holderPid, scoped)
		s.Procs[9900] = chatProc{Pid: 9900, Ppid: hp + 1, Comm: "node", Stdin: "socket:[3]", Start: 1000 + 10*clockTicksPerSecond}
		s.Members = append(s.Members, 9900)
		s.Outside = map[int]bool{9900: true}
		return s, err
	}
	c, _, _ := e.m.upgradeCheck(p, "v2", e.m.holderUpgradeCfg(), time.Now(), time.Millisecond)
	for i := 0; i < 3; i++ {
		if why := e.m.upgradeDeepCheck(c); !strings.Contains(why, "outside") {
			t.Fatalf("why = %q, want it to say the process runs outside the scope", why)
		}
	}
	e.m.holderUp.mu.Lock()
	n := e.m.holderUp.outsideNoted[p.ID]
	e.m.holderUp.mu.Unlock()
	if !n {
		t.Fatal("not noted")
	}
}
