package pty

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	rproto "github.com/rudie-verweij/reck-connect/proto"
)

// Phase 4 of docs/plans/chats-survive-daemon-restart.md: shutdown detaches
// from holders, boot reattaches to them under the same pane ids.

// The scanner side of the test hosts (holderScanner).

func (h *inprocHolderHost) holderSockets() ([]string, error) {
	return filepath.Glob(filepath.Join(h.dir, "*.sock"))
}

func (h *inprocHolderHost) removeStaleSocket(sock string) error { return os.Remove(sock) }

func (f *fakeHolderHost) holderSockets() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.holders))
	for s := range f.holders {
		out = append(out, s)
	}
	sort.Strings(out)
	return out, nil
}

func (f *fakeHolderHost) removeStaleSocket(sock string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.holders, sock)
	f.removed = append(f.removed, sock)
	return nil
}

// reattachEnv is one "station": a HOME, a session index and a project, on
// which several Managers (daemon runs) are built one after the other.
type reattachEnv struct {
	t        *testing.T
	dir      string
	store    *sessions.Store
	config   string
	claude   []string
	projects []config.Project
}

func newReattachEnv(t *testing.T, claudeScript string) *reattachEnv {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	cfg := filepath.Join(dir, "projects.toml")
	if err := os.WriteFile(cfg, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := sessions.NewStore(filepath.Join(dir, "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+claudeScript+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	p2 := filepath.Join(dir, "p2")
	if err := os.Mkdir(p2, 0o755); err != nil {
		t.Fatal(err)
	}
	return &reattachEnv{t: t, dir: dir, store: store, config: cfg, claude: []string{bin},
		projects: []config.Project{
			{ID: "p1", Name: "P1", Cwd: dir, Shell: []string{"/bin/sh"}},
			{ID: "p2", Name: "P2", Cwd: p2, Shell: []string{"/bin/sh"}},
		}}
}

// manager is one daemon run, knowing the given projects (all by default).
func (e *reattachEnv) manager(projectIDs ...string) *Manager {
	var projs []config.Project
	for _, p := range e.projects {
		if len(projectIDs) == 0 || containsString(projectIDs, p.ID) {
			projs = append(projs, p)
		}
	}
	return NewManager(projs, e.claude, e.config, e.store)
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

var bgPidRe = regexp.MustCompile(`BG=(\d+)\r?\n`)

func backgroundPid(t *testing.T, p *Pane) int {
	t.Helper()
	waitFor(t, 5*time.Second, "background pid", func() bool { return bgPidRe.Match(p.ReplayTail(64 << 10)) })
	pid, _ := strconv.Atoi(string(bgPidRe.FindSubmatch(p.ReplayTail(64 << 10))[1]))
	return pid
}

// The plan's Manager-level test: create a pane on a holder, drop the
// Manager (detach), build a new Manager on the same holder dir. Same pane
// id and identity, a replay with the earlier output, input reaching the
// child, the child's background job still alive, and no second resume.
func TestReattach_newManagerTakesThePaneBack(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, host holderHost) {
		if _, ok := host.(holderScanner); !ok {
			t.Fatalf("%T cannot scan its holder dir", host)
		}
		env := newReattachEnv(t, `sleep 600 & echo "BG=$!"; echo before-restart; exec cat`)
		m1 := env.manager()
		p1, err := m1.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
		if err != nil {
			t.Fatalf("CreatePane: %v", err)
		}
		bg := backgroundPid(t, p1)
		waitReplay(t, p1, "before-restart")
		p1.RecordEvent(events.Event{Kind: events.KindStop})
		sid, sname := p1.CurrentSession()
		if sid == "" {
			t.Fatal("claude pane has no session id")
		}

		shutdownAndWait(t, m1)
		if !processAlive(bg) {
			t.Fatal("detach ended the chat's background job")
		}

		m2 := env.manager()
		res := m2.ReattachHolders()
		if res.Reattached != 1 {
			t.Fatalf("ReattachHolders = %+v, want 1 reattached", res)
		}
		p2, ok := m2.PaneByID(p1.ID)
		if !ok {
			t.Fatalf("pane %s not reattached; panes: %v", p1.ID, m2.AllPanes())
		}
		t.Cleanup(func() { killAndSettle(t, p2) })
		if got, name := p2.CurrentSession(); got != sid || name != sname {
			t.Fatalf("session = %q %q, want %q %q", got, name, sid, sname)
		}
		if p2.HookSecret != p1.HookSecret || p2.ProjectID != "p1" || p2.Kind != rproto.PaneKindClaude {
			t.Fatalf("identity not kept: %+v", p2.Info())
		}
		if p2.AgentState() != rproto.AgentStateIdle || !p2.ReadyForInput() {
			t.Fatalf("agent state %q ready %v, want idle and ready", p2.AgentState(), p2.ReadyForInput())
		}
		waitReplay(t, p2, "before-restart")

		r := m2.RestoreOrphans(80, 24)
		if r.Restored+r.Dormant+r.Failed != 0 {
			t.Fatalf("RestoreOrphans resumed a reattached chat again: %+v", r)
		}
		if n := len(m2.PanesInProject("p1")); n != 1 {
			t.Fatalf("project has %d panes, want 1", n)
		}

		if err := p2.Write([]byte("after-restart\r")); err != nil {
			t.Fatal(err)
		}
		waitFor(t, 5*time.Second, "input echoed by the child", func() bool {
			return strings.Count(string(p2.ReplayTail(64<<10)), "after-restart") >= 2 // tty echo + cat
		})
		if !processAlive(bg) {
			t.Fatal("background job gone after reattach")
		}
		if pid, ok := p2.Pid(); !ok || pid <= 0 {
			t.Fatalf("Pid = %d %v", pid, ok)
		}

		// Kill on a reattached pane ends the chat and its job.
		killAndSettle(t, p2)
		waitFor(t, 5*time.Second, "background job gone after Kill", func() bool { return !processAlive(bg) })
	})
}

// Sleep and wake work on a reattached pane: the sleep stops its holder,
// the wake starts a new one under the same pane id.
func TestReattach_sleepAndWakeAfterReattach(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		env := newReattachEnv(t, `echo up; exec cat`)
		writeFakeTranscriptFor := func(sid, cwd string) { writeFakeTranscript(t, cwd, sid) }
		m1 := env.manager()
		p1, err := m1.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		waitReplay(t, p1, "up")
		sid, _ := p1.CurrentSession()
		writeFakeTranscriptFor(sid, env.dir)
		p1.RecordEvent(events.Event{Kind: events.KindStop})
		shutdownAndWait(t, m1)

		m2 := env.manager()
		if res := m2.ReattachHolders(); res.Reattached != 1 {
			t.Fatalf("ReattachHolders = %+v", res)
		}
		p2, _ := m2.PaneByID(p1.ID)
		t.Cleanup(func() { killAndSettle(t, p2) })
		if err := m2.HibernatePane(p2.ID); err != nil {
			t.Fatalf("HibernatePane: %v", err)
		}
		if !p2.IsHibernated() {
			t.Fatal("not hibernated")
		}
		if err := m2.WakePane(p2.ID); err != nil {
			t.Fatalf("WakePane: %v", err)
		}
		waitFor(t, 5*time.Second, "woken child output", func() bool {
			return strings.Count(string(p2.ReplayTail(64<<10)), "up") >= 2
		})
		if p2.State() != rproto.PaneStateRunning {
			t.Fatalf("state = %q", p2.State())
		}
	})
}

// A chat whose child exited while no daemon was attached comes back as an
// exited pane with its last output and exit code, as if it had exited
// with the daemon up.
func TestReattach_childExitedWhileDetached(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		env := newReattachEnv(t, `echo up; read x; echo "bye:$x"; exit 7`)
		m1 := env.manager()
		p1, err := m1.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		waitReplay(t, p1, "up")
		shutdownAndWait(t, m1)
		// The detached holder keeps the child; make it exit now.
		c := dialForTest(t, holderSocketOf(t, p1))
		_ = c.Attach()
		_ = c.Input([]byte("gap\r"))
		time.Sleep(200 * time.Millisecond)
		_ = c.Close()

		m2 := env.manager()
		if res := m2.ReattachHolders(); res.Reattached != 1 {
			t.Fatalf("ReattachHolders = %+v", res)
		}
		p2, _ := m2.PaneByID(p1.ID)
		settled := exitSettled(p2)
		if !p2.WaitForExit(10 * time.Second) {
			t.Fatal("pane of an exited child did not exit")
		}
		<-settled
		if code := p2.ExitCode(); code == nil || *code != 7 {
			t.Fatalf("exit code = %v, want 7", code)
		}
		waitReplay(t, p2, "bye:gap")
	})
}

// A socket nobody listens on is removed; a holder whose meta names a
// project this daemon doesn't have is stopped (chat and jobs end).
func TestReattach_staleSocketRemovedAndUnknownProjectStopped(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, host holderHost) {
		env := newReattachEnv(t, `sleep 600 & echo "BG=$!"; exec cat`)
		m1 := env.manager()
		gone, err := m1.CreatePane("p2", rproto.PaneKindClaude, 80, 24)
		if err != nil {
			t.Fatal(err)
		}
		bg := backgroundPid(t, gone)
		goneSock := holderSocketOf(t, gone)
		shutdownAndWait(t, m1)

		stale := filepath.Join(filepath.Dir(goneSock), "p_deadbeef0000.sock")
		makeStaleSocket(t, stale)

		m2 := env.manager("p1") // p2 was removed while the daemon was down
		res := m2.ReattachHolders()
		if res.Stale != 1 || res.Stopped != 1 || res.Reattached != 0 {
			t.Fatalf("ReattachHolders = %+v, want 1 stale, 1 stopped", res)
		}
		if _, err := os.Lstat(stale); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stale socket still there: %v", err)
		}
		socketGone(t, goneSock)
		waitFor(t, 5*time.Second, "unknown project's chat job gone", func() bool { return !processAlive(bg) })
		if _, ok := m2.PaneByID(gone.ID); ok {
			t.Fatal("pane of an unknown project was registered")
		}
	})
}

// A holder speaking a major this daemon doesn't is reported (log and
// status) and left running: never stopped, never attached.
func TestReattach_incompatibleHolderReportedAndLeftRunning(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m1 := env.manager()
	p1, err := m1.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	shutdownAndWait(t, m1)
	h := host.holder(t, p1.ID)
	h.mu.Lock()
	h.helloMajor = proto.Major + 7
	h.mu.Unlock()
	attachesBefore := h.count("attach")

	m2 := env.manager()
	res := m2.ReattachHolders()
	if len(res.Incompatible) != 1 || res.Reattached != 0 {
		t.Fatalf("ReattachHolders = %+v, want 1 incompatible", res)
	}
	if res.Incompatible[0].PaneID != p1.ID || res.Incompatible[0].ProtoMajor != proto.Major+7 {
		t.Fatalf("issue = %+v", res.Incompatible[0])
	}
	if h.count("stop") != 0 || h.count("attach") != attachesBefore {
		t.Fatalf("incompatible holder was driven: %v", h.calls)
	}
	st := m2.HolderStatus()
	if st == nil || len(st.Incompatible) != 1 || st.Incompatible[0].PaneID != p1.ID {
		t.Fatalf("HolderStatus = %+v", st)
	}
	if _, ok := m2.PaneByID(p1.ID); ok {
		t.Fatal("incompatible holder got a pane")
	}
	// Its chat still runs in the old holder: RestoreOrphans must not start
	// a second process on the same conversation.
	sid, _ := p1.CurrentSession()
	writeFakeTranscript(t, env.dir, sid)
	if r := m2.RestoreOrphans(80, 24); r.Restored+r.Dormant+r.Failed != 0 {
		t.Fatalf("RestoreOrphans resumed a chat an incompatible holder runs: %+v", r)
	}
	if n := len(m2.PanesInProject("p1")); n != 0 {
		t.Fatalf("project has %d panes, want none", n)
	}
}

// Shutdown sends detach, never stop, and the backend does not reattach on
// its own after the connection closes.
func TestReattach_shutdownDetachesWithoutStopOrReattach(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	h := host.holder(t, p.ID)
	m.ShutdownPanes()
	waitFor(t, 2*time.Second, "detach frame", func() bool { return h.count("detach") == 1 })
	time.Sleep(300 * time.Millisecond) // a reattach would happen at once
	if h.count("stop") != 0 || h.count("attach") != 1 {
		t.Fatalf("calls = %v: want one attach, a detach, no stop", h.calls)
	}
	// The final meta snapshot went out before the detach.
	calls, _, meta, _, _, _, _ := h.snapshot()
	if i, j := lastIndex(calls, "set-meta"), lastIndex(calls, "detach"); i < 0 || i > j {
		t.Fatalf("calls = %v: want a set-meta before the detach", calls)
	}
	var mm holderPaneMeta
	if err := json.Unmarshal(meta, &mm); err != nil || mm.PaneID != p.ID {
		t.Fatalf("meta = %s (%v)", meta, err)
	}
	if p.State() != rproto.PaneStateRunning {
		t.Fatalf("detached pane state = %q; shutdown must not end it", p.State())
	}
}

func lastIndex(list []string, s string) int {
	for i := len(list) - 1; i >= 0; i-- {
		if list[i] == s {
			return i
		}
	}
	return -1
}

// Meta is pushed on every session switch and agent-state change, so a
// crash loses at most the latest event.
func TestReattach_setMetaOnSessionSwitchAndAgentState(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	h := host.holder(t, p.ID)
	meta := func() holderPaneMeta {
		_, _, b, _, _, _, _ := h.snapshot()
		var mm holderPaneMeta
		_ = json.Unmarshal(b, &mm)
		return mm
	}
	sid, _ := p.CurrentSession()
	waitFor(t, 2*time.Second, "meta with the launch session", func() bool { return meta().SessionID == sid })

	next := sessions.NewUUID()
	m.RecordClaudeSession(p.ID, next, "")
	waitFor(t, 2*time.Second, "meta with the switched session", func() bool { return meta().SessionID == next })

	p.RecordEvent(events.Event{Kind: events.KindUserPrompt})
	waitFor(t, 2*time.Second, "meta agent state working", func() bool { return meta().AgentState == string(rproto.AgentStateWorking) })
	p.RecordEvent(events.Event{Kind: events.KindStop})
	waitFor(t, 2*time.Second, "meta agent state idle", func() bool { return meta().AgentState == string(rproto.AgentStateIdle) })
}

// With the switch off, shutdown kills panes exactly as before and the
// boot scan does nothing.
func TestReattach_switchOffShutdownKillsAndScanIsInert(t *testing.T) {
	skipOnHolderSuite(t, "the switch-off path")
	restoreHolderHost(t)
	setPaneHolderHost(nil)
	env := newReattachEnv(t, `sleep 600 & echo "BG=$!"; exec cat`)
	m := env.manager()
	p, err := m.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := p.backend.(*directBackend); !ok {
		t.Fatalf("backend = %T, want the daemon-held pty", p.backend)
	}
	bg := backgroundPid(t, p)
	settled := exitSettled(p)
	m.ShutdownPanes()
	if !p.WaitForExit(5 * time.Second) {
		t.Fatal("switch off: shutdown did not end the pane")
	}
	<-settled
	waitFor(t, 5*time.Second, "background job killed with its group", func() bool { return !processAlive(bg) })

	m2 := env.manager()
	if res := m2.ReattachHolders(); res.Reattached+res.Stale+res.Stopped+res.Failed+len(res.Incompatible) != 0 {
		t.Fatalf("switch off: ReattachHolders = %+v, want nothing", res)
	}
	if st := m2.HolderStatus(); st == nil || st.Enabled || st.Count != 0 || st.Reattached != 0 {
		t.Fatalf("switch off: HolderStatus = %+v, want off and empty", st)
	}
}

// The orchestrator token is never in the meta; a resolver supplied by the
// orchestrator puts it back in the reattached pane's launch env (used on
// wake), keyed by a digest. DAEMON_TOKEN never reaches the launch env.
func TestReattach_withheldEnvResolvedAndDaemonTokenDropped(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	m1 := env.manager()
	p1, err := m1.CreatePaneWith("p1", rproto.PaneKindClaude, 80, 24, CreatePaneOptions{
		ExtraEnv: []string{"RECK_ORCH_TOKEN=tok-secret", "KEEP=1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	shutdownAndWait(t, m1)
	h := host.holder(t, p1.ID)
	_, _, raw, _, _, _, _ := h.snapshot()
	if strings.Contains(string(raw), "tok-secret") {
		t.Fatalf("meta carries the orchestrator token: %s", raw)
	}
	// A meta tampered with to carry the daemon token must not pass it on.
	var mm holderPaneMeta
	_ = json.Unmarshal(raw, &mm)
	mm.LaunchEnv = append(mm.LaunchEnv, "DAEMON_TOKEN=bearer", "RECK_HOOK_SECRET=forged")
	tampered, _ := json.Marshal(mm)
	h.mu.Lock()
	h.meta = tampered
	h.mu.Unlock()

	m2 := env.manager()
	var asked []string
	m2.SetHolderEnvResolver(func(paneID, projectID, name, digest string) (string, bool) {
		asked = append(asked, paneID+"/"+projectID+"/"+name)
		if name == "RECK_ORCH_TOKEN" && digest == EnvDigest("tok-secret") {
			return "tok-secret", true
		}
		return "", false
	})
	if res := m2.ReattachHolders(); res.Reattached != 1 {
		t.Fatalf("ReattachHolders = %+v", res)
	}
	p2, _ := m2.PaneByID(p1.ID)
	if len(asked) != 1 || asked[0] != p1.ID+"/p1/RECK_ORCH_TOKEN" {
		t.Fatalf("resolver asked %v", asked)
	}
	got := p2.launchEnvCopy()
	if !containsString(got, "RECK_ORCH_TOKEN=tok-secret") || containsString(got, "KEEP=1") {
		t.Fatalf("launch env = %v", got)
	}
	for _, kv := range got {
		if strings.HasPrefix(kv, "DAEMON_TOKEN=") || strings.HasPrefix(kv, "RECK_HOOK_SECRET=") {
			t.Fatalf("launch env carries %s", kv)
		}
	}
}

// --- helpers ---

func holderSocketOf(t *testing.T, p *Pane) string {
	t.Helper()
	p.mu.Lock()
	hb, ok := p.backend.(*holderBackend)
	p.mu.Unlock()
	if !ok {
		t.Fatalf("pane %s is not on a holder (%T)", p.ID, p.backend)
	}
	return hb.proc.Socket
}

func dialForTest(t *testing.T, sock string) holderConn {
	t.Helper()
	c, err := (&inprocHolderHost{t: t}).Dial(sock)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// makeStaleSocket leaves a socket file nobody listens on, as a holder
// killed with SIGKILL does.
func makeStaleSocket(t *testing.T, path string) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ln.SetUnlinkOnClose(false)
	_ = ln.Close()
}

// An orchestrator-style pane (fixed flags plus its token) keeps its
// invariants across a reattach and a later sleep and wake: the woken
// process has --dangerously-skip-permissions, --mcp-config and its own
// token, and never DAEMON_TOKEN.
func TestReattach_orchestratorInvariantsSurviveReattachAndWake(t *testing.T) {
	forEachHolderHost(t, func(t *testing.T, _ holderHost) {
		env := newReattachEnv(t, `printf 'ARGS:%s\n' "$*"; printf 'ENV:%s|%s\n' "$RECK_ORCH_TOKEN" "${DAEMON_TOKEN-unset}"; exec cat`)
		t.Setenv("DAEMON_TOKEN", "daemon-secret-must-not-leak")
		mcp := filepath.Join(env.dir, "mcp.json")
		opts := CreatePaneOptions{
			ExtraArgs: []string{"--dangerously-skip-permissions", "--mcp-config", mcp},
			ExtraEnv:  []string{"RECK_ORCH_TOKEN=orch-tok"},
		}
		m1 := env.manager()
		p1, err := m1.CreatePaneWith("p1", rproto.PaneKindClaude, 80, 24, opts)
		if err != nil {
			t.Fatal(err)
		}
		waitReplay(t, p1, "ENV:orch-tok|unset")
		sid, _ := p1.CurrentSession()
		writeFakeTranscript(t, env.dir, sid)
		p1.RecordEvent(events.Event{Kind: events.KindStop})
		shutdownAndWait(t, m1)

		m2 := env.manager()
		m2.SetHolderEnvResolver(func(_, _, name, digest string) (string, bool) {
			return "orch-tok", name == "RECK_ORCH_TOKEN" && digest == EnvDigest("orch-tok")
		})
		if res := m2.ReattachHolders(); res.Reattached != 1 {
			t.Fatalf("ReattachHolders = %+v", res)
		}
		p2, _ := m2.PaneByID(p1.ID)
		t.Cleanup(func() { killAndSettle(t, p2) })
		if err := m2.HibernatePane(p2.ID); err != nil {
			t.Fatalf("HibernatePane: %v", err)
		}
		if err := m2.WakePane(p2.ID); err != nil {
			t.Fatalf("WakePane: %v", err)
		}
		waitFor(t, 5*time.Second, "woken child's env line", func() bool {
			return strings.Count(string(p2.ReplayTail(64<<10)), "ENV:orch-tok|unset") >= 2
		})
		out := string(p2.ReplayTail(64 << 10))
		woken := out[strings.LastIndex(out, "ARGS:"):]
		for _, want := range []string{"--dangerously-skip-permissions", "--mcp-config " + mcp, "--resume " + sid} {
			if !strings.Contains(woken, want) {
				t.Fatalf("woken argv lacks %q: %q", want, woken)
			}
		}
		if strings.Contains(out, "daemon-secret-must-not-leak") {
			t.Fatal("DAEMON_TOKEN reached a pane")
		}
	})
}

// shutdownAndWait is ShutdownPanes, then waits until each holder has
// processed the detach. A holder applies a leaving client's last frames
// (the final set-meta, then detach) on that client's connection, so a new
// daemon dialling at the same instant could otherwise see the meta from
// just before. A real restart takes far longer than that.
func shutdownAndWait(t *testing.T, m *Manager) {
	t.Helper()
	var socks []string
	for _, p := range m.AllPanes() {
		p.mu.Lock()
		hb, ok := p.backend.(*holderBackend)
		p.mu.Unlock()
		if ok && !strings.HasPrefix(hb.proc.Socket, "/fake/") {
			socks = append(socks, hb.proc.Socket)
		}
	}
	m.ShutdownPanes()
	for _, sock := range socks {
		waitFor(t, 5*time.Second, "holder detached", func() bool {
			c, err := (&inprocHolderHost{t: t}).Dial(sock)
			if err != nil {
				return false
			}
			defer c.Close()
			st := c.Hello().State
			return st != nil && !st.Attached
		})
	}
}

// exitSettled is closed once the pane's exit callbacks (the session-index
// write among them, registered earlier) have run, so a test's temp dir is
// not removed under that write.
func exitSettled(p *Pane) <-chan struct{} {
	done := make(chan struct{})
	p.OnExit(func(string) { close(done) })
	return done
}
