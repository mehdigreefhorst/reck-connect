package pty

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	hproto "github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Detach and reattach: phase 4 of docs/plans/chats-survive-daemon-restart.md.
//
// With the pane-holder switch on, a daemon that shuts down lets every
// holder-backed chat run on (ShutdownPanes), and the next daemon takes each
// one back under the same pane id (ReattachHolders) before RestoreOrphans
// runs, so a chat that kept running is not resumed a second time. With the
// switch off neither does anything new: shutdown kills panes as before and
// the boot scan is skipped.

// holderScanner is a holder host that can list the holder sockets in its
// dir and remove a stale one.
type holderScanner interface {
	holderSockets() ([]string, error)
	removeStaleSocket(sock string) error
}

func (h *execHolderHost) socketDir() (string, error) {
	if h.dir != "" {
		return h.dir, nil
	}
	return holder.DefaultDir()
}

// holderSockets lists <dir>/*.sock. The dir must be private to this user
// (holder.EnsureDir, which also creates a missing one).
func (h *execHolderHost) holderSockets() ([]string, error) {
	dir, err := h.socketDir()
	if err != nil {
		return nil, err
	}
	if err := holder.EnsureDir(dir); err != nil {
		return nil, err
	}
	return filepath.Glob(filepath.Join(dir, "*.sock"))
}

func (h *execHolderHost) removeStaleSocket(sock string) error {
	return holder.RemoveStaleSocket(sock)
}

// HolderEnvResolver gives back the value of a launch env variable that was
// withheld from a holder's meta (the orchestrator token), recognised by
// the digest of its value (EnvDigest). ok is false for a value it doesn't
// know.
type HolderEnvResolver func(paneID, projectID, name, digest string) (value string, ok bool)

// SetHolderEnvResolver installs the resolver used by ReattachHolders.
func (m *Manager) SetHolderEnvResolver(fn HolderEnvResolver) {
	if fn == nil {
		m.holderEnv.Store(nil)
		return
	}
	m.holderEnv.Store(&fn)
}

// ReattachResult summarises a boot scan of the holder dir.
type ReattachResult struct {
	// Reattached chats got their pane back under the same id.
	Reattached int
	// Stale sockets (nobody listening) were removed.
	Stale int
	// Stopped holders could not be claimed: their meta names a project
	// this daemon doesn't have (or an archived one), or is missing or
	// unreadable, or their chat's session already runs in another pane.
	Stopped int
	// Failed holders could not be reached or taken back for another
	// reason; they are left as they are.
	Failed int
	// Incompatible holders speak a protocol (or carry a meta version) this
	// daemon doesn't; they are reported and left running.
	Incompatible []proto.PaneHolderIssue
}

// HolderStatus is what the last boot scan found, for /health; nil when the
// scan did not run (the switch is off).
func (m *Manager) HolderStatus() *proto.PaneHolderStatus {
	m.holderStatusMu.Lock()
	defer m.holderStatusMu.Unlock()
	if m.holderStatus == nil {
		return nil
	}
	st := *m.holderStatus
	st.Incompatible = append([]proto.PaneHolderIssue(nil), st.Incompatible...)
	return &st
}

// ReattachHolders takes back the chats a previous daemon run left running
// in pane holders. Call it once at boot, after the projects (hidden ones
// included) are registered and before RestoreOrphans. Does nothing with
// the pane-holder switch off.
//
// Every socket in the holder dir is dialled; the client checks the peer
// uid and that the socket's pid is the one in the hello. Then:
//   - nobody listening: the socket is stale and removed;
//   - a protocol major (or meta version) this daemon doesn't speak:
//     reported and left running;
//   - a meta naming an unknown or archived project, or no usable meta:
//     the holder is stopped (its chat and jobs end);
//   - otherwise the pane is registered under its old id with its old
//     identity, and the holder's ring becomes its replay.
func (m *Manager) ReattachHolders() ReattachResult {
	var res ReattachResult
	host := currentHolderHost()
	if host == nil {
		return res
	}
	sc, ok := host.(holderScanner)
	if !ok {
		return res
	}
	socks, err := sc.holderSockets()
	if err != nil {
		slog.Warn("pane holder: cannot scan the holder dir; no chat is reattached", "err", err)
	}
	for _, sock := range socks {
		m.reattachHolder(host, sc, sock, &res)
	}
	m.holderStatusMu.Lock()
	m.holderStatus = &proto.PaneHolderStatus{Reattached: res.Reattached, Incompatible: res.Incompatible}
	m.holderStatusMu.Unlock()
	if res.Reattached+res.Stale+res.Stopped+res.Failed+len(res.Incompatible) > 0 {
		slog.Info("pane holder: reattach complete", "reattached", res.Reattached, "stale", res.Stale,
			"stopped", res.Stopped, "failed", res.Failed, "incompatible", len(res.Incompatible))
	}
	return res
}

var (
	errHolderMetaNewer = errors.New("holder meta written by a newer daemon")
	errHolderUnusable  = errors.New("holder meta unusable")
)

func (m *Manager) reattachHolder(host holderHost, sc holderScanner, sock string, res *ReattachResult) {
	id := strings.TrimSuffix(filepath.Base(sock), ".sock")
	if holder.ValidID(id) != nil {
		return // not a holder socket
	}
	if _, live := m.PaneByID(id); live {
		return
	}
	c, err := host.Dial(sock)
	if err != nil {
		if holderAbsent(err) {
			if rerr := sc.removeStaleSocket(sock); rerr != nil {
				slog.Warn("pane holder: stale socket not removed", "socket", sock, "err", rerr)
				res.Failed++
				return
			}
			slog.Info("pane holder: removed a stale socket", "pane_id", id)
			res.Stale++
			return
		}
		// A squatted socket (another uid, a pid that isn't the hello's) or
		// one that doesn't answer: not ours to touch. One that doesn't
		// answer may still run its chat, so that chat is not resumed.
		slog.Warn("pane holder: cannot reach holder, leaving it", "socket", sock, "err", err)
		if !errors.Is(err, client.ErrNotOwner) {
			m.markHeldElsewhere(id)
		}
		res.Failed++
		return
	}
	hello := c.Hello()
	if err := hello.Compatible(); err != nil {
		m.reportIncompatible(res, id, hello, err)
		_ = c.Close()
		return
	}
	meta, err := decodeHolderMeta(hello.State, id)
	if errors.Is(err, errHolderMetaNewer) {
		m.reportIncompatible(res, id, hello, err)
		_ = c.Close()
		return
	}
	if err == nil && !m.reattachableProject(meta.ProjectID) {
		err = fmt.Errorf("unknown project %q", meta.ProjectID)
	}
	if err != nil {
		slog.Warn("pane holder: unclaimed holder stopped", "pane_id", id, "reason", err)
		stopHolderConn(c)
		res.Stopped++
		return
	}
	if _, err := m.adoptHolderPane(host, sock, c, meta); err != nil {
		if errors.Is(err, ErrSessionAlreadyLive) || errors.Is(err, ErrSlotAlreadyLive) || errors.Is(err, errHolderUnusable) {
			slog.Warn("pane holder: holder not taken back, stopped", "pane_id", id, "reason", err)
			stopHolderConn(c)
			res.Stopped++
			return
		}
		slog.Warn("pane holder: reattach failed, leaving the holder", "pane_id", id, "err", err)
		_ = c.Close()
		m.markHeldElsewhere(id)
		res.Failed++
		return
	}
	res.Reattached++
}

// markHeldElsewhere records that pane id's chat may still run in a holder
// this daemon left alone, so RestoreOrphans does not start a second
// process on its conversation.
func (m *Manager) markHeldElsewhere(id string) {
	m.holderStatusMu.Lock()
	defer m.holderStatusMu.Unlock()
	if m.heldElsewhere == nil {
		m.heldElsewhere = map[string]bool{}
	}
	m.heldElsewhere[id] = true
}

// heldElsewhereIDs are the pane ids markHeldElsewhere recorded.
func (m *Manager) heldElsewhereIDs() map[string]bool {
	m.holderStatusMu.Lock()
	defer m.holderStatusMu.Unlock()
	out := make(map[string]bool, len(m.heldElsewhere))
	for id := range m.heldElsewhere {
		out[id] = true
	}
	return out
}

func (m *Manager) reportIncompatible(res *ReattachResult, id string, hello hproto.Hello, why error) {
	m.markHeldElsewhere(id)
	issue := proto.PaneHolderIssue{PaneID: id, HolderVersion: hello.HolderVersion,
		ProtoMajor: hello.ProtoMajor, ProtoMinor: hello.ProtoMinor, Reason: why.Error()}
	res.Incompatible = append(res.Incompatible, issue)
	slog.Warn("pane holder: incompatible holder left running; its chat has no pane here until it is stopped",
		"pane_id", id, "holder_version", hello.HolderVersion,
		"proto_major", hello.ProtoMajor, "proto_minor", hello.ProtoMinor, "reason", why)
}

// stopHolderConn ends a holder through any connection (stop is valid on
// every holder version, attached or not).
func stopHolderConn(c holderConn) {
	_ = c.Stop(0)
	_ = c.Close()
}

// decodeHolderMeta reads and checks the meta a holder keeps for pane id.
func decodeHolderMeta(st *hproto.State, id string) (holderPaneMeta, error) {
	var m holderPaneMeta
	if st == nil || len(st.Meta) == 0 {
		return m, fmt.Errorf("%w: no meta", errHolderUnusable)
	}
	if err := json.Unmarshal(st.Meta, &m); err != nil {
		return m, fmt.Errorf("%w: %v", errHolderUnusable, err)
	}
	switch {
	case m.V > holderMetaVersion:
		return m, fmt.Errorf("%w (v=%d)", errHolderMetaNewer, m.V)
	case m.V < 1:
		return m, fmt.Errorf("%w: version %d", errHolderUnusable, m.V)
	case m.PaneID != id:
		return m, fmt.Errorf("%w: names pane %q", errHolderUnusable, m.PaneID)
	case m.ProjectID == "" || m.HookSecret == "":
		return m, fmt.Errorf("%w: no project or hook secret", errHolderUnusable)
	}
	switch proto.PaneKind(m.Kind) {
	case proto.PaneKindClaude, proto.PaneKindShell, proto.PaneKindCodex:
	default:
		return m, fmt.Errorf("%w: kind %q", errHolderUnusable, m.Kind)
	}
	return m, nil
}

// reattachableProject: a registered project (hidden ones included) that is
// not archived.
func (m *Manager) reattachableProject(id string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.projects[id]
	return ok && !p.Archived
}

// adoptHolderPane registers a pane for a running holder: the same id, hook
// secret, session or slot, launch settings and agent state as before the
// restart. The agent counts as ready: it reported its session start before.
func (m *Manager) adoptHolderPane(host holderHost, sock string, c holderConn, meta holderPaneMeta) (*Pane, error) {
	kind := proto.PaneKind(meta.Kind)
	st := c.Hello().State
	p := New(meta.ProjectID, kind)
	p.ID, p.HookSecret, p.SlotID = meta.PaneID, meta.HookSecret, meta.SlotID
	if kind == proto.PaneKindClaude {
		p.SessionID, p.SessionName = meta.SessionID, meta.SessionName
	}

	m.mu.Lock()
	switch {
	case m.byID[p.ID] != nil:
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: pane id %s is taken", errHolderUnusable, p.ID)
	case kind == proto.PaneKindClaude && m.isSessionLiveLocked(meta.SessionID):
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrSessionAlreadyLive, shortSessionID(meta.SessionID))
	case p.SlotID != "" && (m.reservedSlots[p.SlotID] || m.isSlotLiveLocked(p.SlotID)):
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: slot %s", ErrSlotAlreadyLive, shortSessionID(p.SlotID))
	}
	// Published before the backend starts, as CreatePaneWith does: a hook
	// arriving now finds its pane.
	m.byID[p.ID] = p
	m.mu.Unlock()
	m.wireAdoptedPane(p)

	cols, rows := st.Cols, st.Rows
	if cols <= 0 || rows <= 0 {
		cols, rows = defaultCols, defaultRows
	}
	hb, err := adoptHolderBackend(host, sock, c, p.ID, cols, rows)
	if err != nil {
		m.mu.Lock()
		delete(m.byID, p.ID)
		m.mu.Unlock()
		return nil, err
	}
	startedAt := time.Now()
	if st.StartedUnixMs > 0 {
		startedAt = time.UnixMilli(st.StartedUnixMs)
	}
	p.adoptHolder(adoptedCmd(meta.Argv, meta.Cwd, hb.Pid()), hb, meta.Cwd, cols, rows,
		m.reattachLaunchEnv(p, meta), startedAt, adoptedAgentState(meta.AgentState))

	m.mu.Lock()
	m.byProj[p.ProjectID] = append(m.byProj[p.ProjectID], p)
	m.mu.Unlock()
	m.markReattached(p)
	m.recomputeAggregate(p.ProjectID)
	sid, _ := p.CurrentSession()
	slog.Info("pane holder: reattached", "pane_id", p.ID, "project", p.ProjectID, "kind", string(kind),
		"session", shortSessionID(sid), "child_pid", hb.Pid(), "holder_pid", hb.holderPid)
	return p, nil
}

// wireAdoptedPane is the exit and stoplight bookkeeping CreatePaneWith
// wires for a spawned pane.
func (m *Manager) wireAdoptedPane(p *Pane) {
	projectID, paneID := p.ProjectID, p.ID
	if m.sessions != nil {
		p.OnExit(func(string) {
			identity, _ := p.CurrentSession()
			if identity == "" {
				identity = p.SlotID
			}
			if err := m.sessions.Touch(projectID, identity, paneID, time.Now().UTC()); err != nil {
				slog.Warn("sessions: touch on exit failed", "err", err, "project", projectID, "id", shortSessionID(identity))
			}
		})
	}
	p.OnStoplightChange(func(proto.Stoplight) { m.recomputeAggregate(projectID) })
	p.OnExit(func(id string) {
		if m.autoNames != nil {
			m.autoNames.Forget(id)
		}
	})
}

// markReattached points the pane's session-index row at it, so the row
// reads as live and awake under this pane id (it normally already does).
func (m *Manager) markReattached(p *Pane) {
	identity, _ := p.CurrentSession()
	if identity == "" {
		identity = p.SlotID
	}
	if m.sessions == nil || identity == "" {
		return
	}
	e, ok, err := m.sessions.Get(p.ProjectID, identity)
	if err != nil || !ok {
		slog.Warn("pane holder: reattached chat has no session-index row", "pane_id", p.ID,
			"project", p.ProjectID, "id", shortSessionID(identity), "err", err)
		return
	}
	claude := p.Kind == proto.PaneKindClaude
	if e.LastPaneID == p.ID && e.WasLive && (!claude || (e.Awake != nil && *e.Awake)) {
		return
	}
	e.LastPaneID, e.WasLive = p.ID, true
	if claude {
		e.Awake = awakeTrue()
	}
	if err := m.sessions.Upsert(p.ProjectID, e); err != nil {
		slog.Warn("sessions: upsert on reattach failed", "err", err, "project", p.ProjectID, "id", shortSessionID(identity))
	}
}

// reattachEnvDropped are variables never taken from a meta's launch env:
// the ones Start sets itself, the daemon's bearer, and the withheld ones
// (restored only through the resolver).
var reattachEnvDropped = append([]string{"DAEMON_TOKEN=", "RECK_PANE_ID=", "RECK_PROJECT_ID=", "RECK_HOOK_SECRET="}, metaEnvDenied...)

// reattachLaunchEnv is the launch env a reattached pane is woken with: the
// meta's, minus reattachEnvDropped, plus the withheld variables the
// resolver can give back.
func (m *Manager) reattachLaunchEnv(p *Pane, meta holderPaneMeta) []string {
	var env []string
	for _, kv := range meta.LaunchEnv {
		if !strings.Contains(kv, "=") || hasAnyPrefix(kv, reattachEnvDropped) {
			continue
		}
		env = append(env, kv)
	}
	resolve := m.holderEnv.Load()
	for _, ref := range meta.EnvRefs {
		if !hasAnyPrefix(ref.Name+"=", metaEnvDenied) {
			continue
		}
		if resolve != nil {
			if v, ok := (*resolve)(p.ID, p.ProjectID, ref.Name, ref.Digest); ok {
				env = append(env, ref.Name+"="+v)
				continue
			}
		}
		slog.Warn("pane holder: a withheld launch variable was not restored; a wake starts without it",
			"pane_id", p.ID, "project", p.ProjectID, "name", ref.Name)
	}
	return env
}

func hasAnyPrefix(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// adoptedCmd is the Cmd a reattached pane exposes: the argv and dir its
// child was started with (from the meta), and the child's pid.
func adoptedCmd(argv []string, cwd string, pid int) *exec.Cmd {
	if len(argv) > 0 {
		return stubCmd(argv, cwd, nil, pid)
	}
	proc, _ := os.FindProcess(pid)
	return &exec.Cmd{Dir: cwd, Process: proc}
}

func adoptedAgentState(s string) proto.AgentState {
	switch st := proto.AgentState(s); st {
	case proto.AgentStateWorking, proto.AgentStateIdle, proto.AgentStateAttention:
		return st
	}
	return proto.AgentStateUnknown
}

// adoptHolder makes b, a reattached holder, the pane's running child.
func (p *Pane) adoptHolder(cmd *exec.Cmd, b *holderBackend, cwd string, cols, rows int, launchEnv []string, startedAt time.Time, agent proto.AgentState) {
	p.mu.Lock()
	p.Cwd = cwd
	p.cols, p.rows = cols, rows
	p.Cmd = cmd
	p.backend = b
	p.startedAt = startedAt
	p.launchEnv = launchEnv
	p.agentReady = true
	p.agentState = agent
	readDone := make(chan struct{})
	p.readDone = readDone
	p.mu.Unlock()
	go p.readLoop(b, readDone)
	go p.waitLoop(b)
}

// detachHolder lets the pane's holder run on without this daemon, after
// sending it the pane's final meta. It reports false for a pane not on a
// holder.
func (p *Pane) detachHolder() bool {
	p.metaMu.Lock()
	defer p.metaMu.Unlock()
	hb, meta := p.currentHolderMeta()
	if hb == nil {
		return false
	}
	hb.detach(meta)
	return true
}

// ShutdownPanes is the daemon's last act on its panes. A pane on a holder
// is detached: its chat and the jobs it started keep running for the next
// daemon to reattach. Every other pane is killed, as before holders.
func (m *Manager) ShutdownPanes() {
	for _, p := range m.AllPanes() {
		if p.detachHolder() {
			continue
		}
		p.Kill()
	}
}
