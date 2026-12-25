package pty

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	hproto "github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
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

// holderSockets lists the sockets <dir>/*.sock. The dir must be private to
// this user (holder.EnsureDir, which also creates a missing one). Anything
// that is not a socket, a symlink among them, is skipped, never dialled.
func (h *execHolderHost) holderSockets() ([]string, error) {
	dir, err := h.socketDir()
	if err != nil {
		return nil, err
	}
	if err := holder.EnsureDir(dir); err != nil {
		return nil, err
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*.sock"))
	if err != nil {
		return nil, err
	}
	var socks []string
	for _, path := range matches {
		fi, err := os.Lstat(path)
		if err != nil || fi.Mode().Type() != os.ModeSocket {
			continue
		}
		socks = append(socks, path)
	}
	return socks, nil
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

// HolderStatus is /health's view of the pane holders: the switch, whether
// new holders get scopes (and why not), the holders panes run on now and
// their versions, what the boot scan found (zero when it did not run), the
// holders left alone, and the spool replay counters. Never nil.
func (m *Manager) HolderStatus() *proto.PaneHolderStatus {
	st := &proto.PaneHolderStatus{Enabled: PaneHoldersEnabled()}
	st.Degraded, st.DegradedReason = PaneHoldersDegraded()
	if !st.Degraded {
		st.DegradedReason = ""
	}
	st.Scoped, st.ScopeNote = PaneHolderScopes()
	for _, p := range m.AllPanes() {
		v, ok := p.holderVersion()
		if !ok {
			continue
		}
		if st.Versions == nil {
			st.Versions = map[string]int{}
		}
		st.Count++
		st.Versions[v]++
	}
	m.holderStatusMu.Lock()
	incompatible := map[string]bool{}
	if m.holderStatus != nil {
		st.Reattached = m.holderStatus.Reattached
		st.Incompatible = append([]proto.PaneHolderIssue(nil), m.holderStatus.Incompatible...)
		for _, i := range st.Incompatible {
			incompatible[i.PaneID] = true
		}
	}
	for id, h := range m.heldElsewhere {
		if !incompatible[id] {
			st.Unreachable = append(st.Unreachable, proto.PaneHolderIssue{PaneID: id, Reason: h.reason})
		}
	}
	m.holderStatusMu.Unlock()
	sort.Slice(st.Unreachable, func(i, j int) bool { return st.Unreachable[i].PaneID < st.Unreachable[j].PaneID })
	st.Spool = m.spoolStatsSnapshot()
	m.addHolderUpgradeStatus(st)
	return st
}

// holderVersion is the version of the holder the pane runs on; ok is false
// for a pane not on a holder, or whose chat has exited.
func (p *Pane) holderVersion() (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	hb, ok := p.backend.(*holderBackend)
	if !ok || hb == nil || p.exitCode != nil {
		return "", false
	}
	return hb.version, true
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
	m.reattachOnce.Do(func() { m.reattachResult = m.reattachHolders() })
	res := m.reattachResult
	res.Incompatible = append([]proto.PaneHolderIssue(nil), res.Incompatible...)
	return res
}

// holderScanParallel bounds the holders dialled at once at boot.
const holderScanParallel = 8

// scanTally collects the scan's outcomes from parallel workers.
type scanTally struct {
	mu  sync.Mutex
	res ReattachResult
}

func (t *scanTally) add(fn func(r *ReattachResult)) {
	t.mu.Lock()
	defer t.mu.Unlock()
	fn(&t.res)
}

func (m *Manager) reattachHolders() ReattachResult {
	host := currentHolderHost()
	if host == nil {
		return ReattachResult{}
	}
	sc, ok := host.(holderScanner)
	if !ok {
		return ReattachResult{}
	}
	socks, err := sc.holderSockets()
	if err != nil {
		slog.Warn("pane holder: cannot scan the holder dir; no chat is reattached", "err", err)
	}
	var (
		tally scanTally
		wg    sync.WaitGroup
		slots = make(chan struct{}, holderScanParallel)
	)
	for _, sock := range socks {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			m.reattachHolder(host, sc, sock, &tally)
		}()
	}
	wg.Wait()
	res := tally.res
	sort.Slice(res.Incompatible, func(i, j int) bool { return res.Incompatible[i].PaneID < res.Incompatible[j].PaneID })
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

func (m *Manager) reattachHolder(host holderHost, sc holderScanner, sock string, tally *scanTally) {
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
				tally.add(func(r *ReattachResult) { r.Failed++ })
				return
			}
			slog.Info("pane holder: removed a stale socket", "pane_id", id)
			// Before its spool goes: a turn that ended while no daemon
			// was up is not offered a Continue.
			m.settleMidTurnFromSpool(host, id)
			holderCleanup(host, id, sock)
			tally.add(func(r *ReattachResult) { r.Stale++ })
			return
		}
		// A squatted socket (another uid, a pid that isn't the hello's) or
		// one that doesn't answer: not ours to touch. One that doesn't
		// answer may still run its chat, so that chat is not resumed.
		slog.Warn("pane holder: cannot reach holder, leaving it", "socket", sock, "err", err)
		if !errors.Is(err, client.ErrNotOwner) {
			m.markHeldElsewhere(host, id, sock, "", "unreachable: "+err.Error())
		}
		tally.add(func(r *ReattachResult) { r.Failed++ })
		return
	}
	hello := c.Hello()
	if err := hello.Compatible(); err != nil {
		m.reportIncompatible(tally, host, id, sock, hello, err)
		_ = c.Close()
		return
	}
	meta, err := decodeHolderMeta(hello.State, id)
	if errors.Is(err, errHolderMetaNewer) {
		m.reportIncompatible(tally, host, id, sock, hello, err)
		_ = c.Close()
		return
	}
	if err == nil {
		var started int64
		if hello.State != nil {
			started = hello.State.StartedUnixMs
		}
		meta, err = m.checkReattachable(meta, started)
		if err != nil && m.keepUnclaimedHolders {
			// The project list is a degraded copy (reck.db unavailable):
			// "unknown" may only mean the copy is old. Leave the chat
			// running for a healthy start to take back.
			slog.Warn("pane holder: not taken back, left running: the project list is degraded", "pane_id", id, "reason", err)
			_ = c.Close()
			m.markHeldElsewhere(host, id, sock, meta.ProjectID, "left running: project list degraded")
			tally.add(func(r *ReattachResult) { r.Failed++ })
			return
		}
	}
	if err != nil {
		slog.Warn("pane holder: unclaimed holder stopped", "pane_id", id, "reason", err)
		stopHolderConn(c)
		holderCleanup(host, id, sock)
		tally.add(func(r *ReattachResult) { r.Stopped++ })
		return
	}
	p, err := m.adoptHolderPane(host, sock, c, meta)
	if err != nil {
		if errors.Is(err, ErrSessionAlreadyLive) || errors.Is(err, ErrSlotAlreadyLive) || errors.Is(err, errHolderUnusable) {
			slog.Warn("pane holder: holder not taken back, stopped", "pane_id", id, "reason", err)
			stopHolderConn(c)
			holderCleanup(host, id, sock)
			tally.add(func(r *ReattachResult) { r.Stopped++ })
			return
		}
		slog.Warn("pane holder: reattach failed, leaving the holder", "pane_id", id, "err", err)
		_ = c.Close()
		m.markHeldElsewhere(host, id, sock, meta.ProjectID, "reattach failed: "+err.Error())
		tally.add(func(r *ReattachResult) { r.Failed++ })
		return
	}
	// Hook events the chat fired while no daemon was up (phase 5).
	m.replaySpool(host, p)
	tally.add(func(r *ReattachResult) { r.Reattached++ })
}

// holderCleanup is what the end of a holder this daemon stopped, or found
// gone, leaves to do: stop its scope (jobs that escaped its session) and
// remove its log.
func holderCleanup(host holderHost, id, sock string) {
	e, ok := host.(holderEnder)
	if !ok {
		return
	}
	proc := holderProcess{Socket: sock}
	if n, ok := host.(holderUnitNamer); ok {
		proc.unit = n.unitFor(id)
	}
	e.holderEnded(proc, id, true)
}

// checkReattachable: the meta's project is registered and not archived,
// its cwd lies in that project, and the user did not close the chat or put
// it to sleep (a holder whose stop failed then is not revived). It returns
// the meta to adopt under, which may name a newer session than the
// holder's (see switchedSession). startedMs is when the holder started (0
// unknown).
func (m *Manager) checkReattachable(meta holderPaneMeta, startedMs int64) (holderPaneMeta, error) {
	m.mu.RLock()
	proj, ok := m.projects[meta.ProjectID]
	m.mu.RUnlock()
	switch {
	case !ok || proj.Archived:
		return meta, fmt.Errorf("unknown project %q", meta.ProjectID)
	case !isWithinProject(meta.Cwd, proj.Cwd):
		return meta, fmt.Errorf("%w: cwd %q is outside project %q", errHolderUnusable, meta.Cwd, meta.ProjectID)
	}
	identity := meta.SessionID
	claude := proto.PaneKind(meta.Kind) == proto.PaneKindClaude
	if !claude {
		identity = meta.SlotID
	}
	if m.sessions == nil || identity == "" {
		return meta, nil
	}
	e, ok, err := m.sessions.Get(meta.ProjectID, identity)
	if err != nil || !ok || e.LastPaneID != meta.PaneID {
		return meta, nil
	}
	if !e.WasLive {
		// A crash between a session switch's index writes and the
		// asynchronous set-meta leaves the meta naming the switched-from
		// session (no longer live); the switched-to row points at this
		// pane and is live. Only without such a row did the user close it.
		next, found := m.switchedSession(meta)
		if !claude || !found {
			return meta, errors.New("the user closed this chat")
		}
		slog.Info("pane holder: meta names a switched-from session; taking the chat back under the new one",
			"pane_id", meta.PaneID, "from", shortSessionID(meta.SessionID), "to", shortSessionID(next.SessionID))
		meta.SessionID, meta.SessionName = next.SessionID, next.Name
		e = next
	}
	if userSleptBeforeStart(e, startedMs) {
		return meta, errors.New("the user put this chat to sleep")
	}
	return meta, nil
}

// switchedSession finds the live Claude row of the meta's project whose
// last pane is the meta's pane, other than the meta's own session; the
// newest one when there are several.
func (m *Manager) switchedSession(meta holderPaneMeta) (sessions.Entry, bool) {
	rows, err := m.sessions.LiveByPane(meta.ProjectID, meta.PaneID)
	if err != nil {
		return sessions.Entry{}, false
	}
	var best sessions.Entry
	found := false
	for _, r := range rows {
		if r.Kind != proto.PaneKindClaude || r.SessionID == "" || r.SessionID == meta.SessionID {
			continue
		}
		// The newest activity is the session switched to last.
		if !found || r.LastActiveAt.After(best.LastActiveAt) {
			best, found = r, true
		}
	}
	return best, found
}

// userSleptBeforeStart: the row says the user put the chat to sleep, and
// that sleep is not older than the holder. A holder started after the
// sleep is the woken chat (a crash before the wake wrote Awake=true).
func userSleptBeforeStart(e sessions.Entry, startedMs int64) bool {
	if e.Awake == nil || *e.Awake || e.LastSleep == nil || e.LastSleep.Reason != proto.SleepReasonUser {
		return false
	}
	return startedMs <= 0 || !e.LastSleep.SleptAt.Before(time.UnixMilli(startedMs))
}

// heldHolder is a holder this daemon left running without a pane: its
// chat must not be resumed next to it.
type heldHolder struct {
	sock, projectID, reason string
	// host is the host that found it, so it can be stopped with the
	// switch off too (a leftover found by StopLeftoverHolders).
	host holderHost
	// stopping: a StopHeldElsewhere runs; the entry stays (the chat may
	// still run) until it is done.
	stopping bool
}

// ErrHolderStopInProgress: another StopHeldElsewhere for the pane runs.
var ErrHolderStopInProgress = errors.New("this pane holder is being stopped already")

// ErrNoHeldHolder: StopHeldElsewhere was given a pane with no holder left
// alone.
var ErrNoHeldHolder = errors.New("no pane holder left alone for this pane")

// ErrHeldElsewhere: the chat still runs in a pane holder this daemon could
// not take back (an incompatible or unreachable one).
var ErrHeldElsewhere = errors.New("chat still runs in a pane holder this daemon did not take back")

// markHeldElsewhere records that pane id's chat may still run in a holder
// this daemon left alone, so neither RestoreOrphans nor a resume starts a
// second process on its conversation.
func (m *Manager) markHeldElsewhere(host holderHost, id, sock, projectID, reason string) {
	m.holderStatusMu.Lock()
	defer m.holderStatusMu.Unlock()
	if m.heldElsewhere == nil {
		m.heldElsewhere = map[string]heldHolder{}
	}
	m.heldElsewhere[id] = heldHolder{sock: sock, projectID: projectID, reason: reason, host: host}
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

// heldElsewhereErr refuses a resume of a chat whose last pane is held by a
// holder left alone; nil otherwise.
func (m *Manager) heldElsewhereErr(paneID string) error {
	if paneID == "" {
		return nil
	}
	m.holderStatusMu.Lock()
	h, ok := m.heldElsewhere[paneID]
	m.holderStatusMu.Unlock()
	if !ok {
		return nil
	}
	how := "close the project, or end the holder process"
	if h.projectID == "" {
		// Its meta was never read: closing a project would not find it.
		how = "end the holder process"
	}
	return fmt.Errorf("%w: pane %s, holder socket %s (%s); stop that holder (%s) before resuming",
		ErrHeldElsewhere, paneID, h.sock, h.reason, how)
}

// StopHeldElsewhere stops the holder of pane id that the boot scan left
// alone (incompatible or unreachable), and cleans up after it. Stop is a
// frozen frame every holder version understands; a holder that does not
// answer is stopped through its systemd scope, where it has one.
func (m *Manager) StopHeldElsewhere(id string) error {
	// Marked first, so two concurrent stops do the work once; the entry
	// stays until the stop is done, so the chat is not resumed meanwhile.
	m.holderStatusMu.Lock()
	h, ok := m.heldElsewhere[id]
	if ok && h.stopping {
		m.holderStatusMu.Unlock()
		return fmt.Errorf("%w: %s", ErrHolderStopInProgress, id)
	}
	if ok {
		h.stopping = true
		m.heldElsewhere[id] = h
	}
	m.holderStatusMu.Unlock()
	if !ok {
		return fmt.Errorf("%w: %s", ErrNoHeldHolder, id)
	}
	if err := stopHeldHolder(h, id); err != nil {
		m.holderStatusMu.Lock()
		if cur, still := m.heldElsewhere[id]; still {
			cur.stopping = false
			m.heldElsewhere[id] = cur
		}
		m.holderStatusMu.Unlock()
		return err
	}
	m.holderStatusMu.Lock()
	delete(m.heldElsewhere, id)
	m.holderStatusMu.Unlock()
	m.holderStatusMu.Lock()
	if st := m.holderStatus; st != nil {
		kept := st.Incompatible[:0:0]
		for _, issue := range st.Incompatible {
			if issue.PaneID != id {
				kept = append(kept, issue)
			}
		}
		st.Incompatible = kept
	}
	m.holderStatusMu.Unlock()
	slog.Info("pane holder: stopped a holder left alone at boot", "pane_id", id, "reason", h.reason)
	return nil
}

// stopHeldHolder ends one holder left alone: through its socket, or, when
// it does not answer, by stopping its scope.
func stopHeldHolder(h heldHolder, id string) error {
	host := h.host
	if host == nil {
		host = currentHolderHost()
	}
	if host == nil {
		return errors.New("pane holders are off")
	}
	c, err := host.Dial(h.sock)
	switch {
	case err == nil:
		stopHolderConn(c)
	case holderAbsent(err):
	default:
		n, scoped := host.(holderUnitNamer)
		if !scoped || n.unitFor(id) == "" {
			return fmt.Errorf("stop holder of pane %s: %w (and it has no systemd scope to stop)", id, err)
		}
		slog.Warn("pane holder: holder left alone does not answer; stopping its scope", "pane_id", id, "err", err)
	}
	holderCleanup(host, id, h.sock)
	return nil
}

// stopHeldElsewhereInProject stops the left-alone holders whose meta names
// projectID (the project is being closed or removed).
func (m *Manager) stopHeldElsewhereInProject(projectID string) {
	m.holderStatusMu.Lock()
	var ids []string
	for id, h := range m.heldElsewhere {
		if h.projectID == projectID {
			ids = append(ids, id)
		}
	}
	m.holderStatusMu.Unlock()
	for _, id := range ids {
		if err := m.StopHeldElsewhere(id); err != nil {
			slog.Warn("pane holder: could not stop a holder left alone", "pane_id", id, "project", projectID, "err", err)
		}
	}
}

func (m *Manager) reportIncompatible(tally *scanTally, host holderHost, id, sock string, hello hproto.Hello, why error) {
	m.markHeldElsewhere(host, id, sock, metaProjectID(hello.State), "incompatible: "+why.Error())
	issue := proto.PaneHolderIssue{PaneID: id, HolderVersion: hello.HolderVersion,
		ProtoMajor: hello.ProtoMajor, ProtoMinor: hello.ProtoMinor, Reason: why.Error()}
	tally.add(func(r *ReattachResult) { r.Incompatible = append(r.Incompatible, issue) })
	slog.Warn("pane holder: incompatible holder left running; its chat has no pane here until it is stopped",
		"pane_id", id, "holder_version", hello.HolderVersion,
		"proto_major", hello.ProtoMajor, "proto_minor", hello.ProtoMinor, "reason", why)
}

// metaProjectID reads just the project id from a meta of any version, for
// a holder this daemon can't otherwise use; "" if there is none.
func metaProjectID(st *hproto.State) string {
	if st == nil {
		return ""
	}
	var m struct {
		ProjectID string `json:"project_id"`
	}
	_ = json.Unmarshal(st.Meta, &m)
	return m.ProjectID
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

	// Its files are wired before the pane is shared (as CreatePaneWith
	// does), so nothing reads p.scroll while it is set.
	m.adoptScrollback(p)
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
		p.closeScrollback() // nothing was written: the files stay as they were
		return nil, err
	}
	startedAt := time.Now()
	if st.StartedUnixMs > 0 {
		startedAt = time.UnixMilli(st.StartedUnixMs)
	}
	p.lastEventMs.Store(meta.LastEventMs)
	p.seedStateTime(meta)
	p.restoreDraft(meta)
	p.adoptHolder(adoptedCmd(meta.Argv, meta.Cwd, hb.Pid()), hb, meta.Cwd, cols, rows,
		m.reattachLaunchEnv(p, meta), startedAt, adoptedAgentState(meta.AgentState))
	m.adoptedContinueOffer(p)
	// A chat mid-turn when this daemon came up (the first deploy of
	// saved output, too) gets its marker now, not at its next event.
	p.persistMidTurn()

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

// reattachLaunchEnv is the launch env a reattached pane is woken with:
// only the withheld variables (metaEnvDenied) the resolver gives back.
// Nothing else in the meta's env is trusted: the holder dir is ours, but a
// meta is still input from outside this process.
func (m *Manager) reattachLaunchEnv(p *Pane, meta holderPaneMeta) []string {
	var env []string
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
	if len(meta.LaunchEnv) > 0 {
		slog.Debug("pane holder: launch env from the meta not reused on wake", "pane_id", p.ID, "vars", len(meta.LaunchEnv))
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

// seedStateTime takes the meta's state-change time (an older meta has
// only the last event's time, the closest it knows). Never moves it back.
func (p *Pane) seedStateTime(meta holderPaneMeta) {
	at := meta.StateAtMs
	if at == 0 {
		at = meta.LastEventMs
	}
	p.mu.Lock()
	if at > p.stateAtMs {
		p.stateAtMs = at
	}
	p.mu.Unlock()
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
	// The final meta is taken under metaMu, so no later push overtakes it;
	// the writes happen outside it (bounded, but a hook must not wait).
	p.metaMu.Lock()
	hb, meta := p.currentHolderMeta()
	marked := hb != nil && hb.markDetaching(meta)
	p.metaMu.Unlock()
	if hb == nil {
		return false
	}
	if marked {
		hb.finishDetach()
	}
	return true
}

func (p *Pane) onHolder() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.backend.(*holderBackend)
	return ok
}

// ShutdownPanes is the daemon's last act on its panes. A pane on a holder
// is detached: its chat and the jobs it started keep running for the next
// daemon to reattach. Every other pane is killed, as before holders.
func (m *Manager) ShutdownPanes() {
	var wg sync.WaitGroup
	for _, p := range m.AllPanes() {
		if !p.onHolder() {
			p.Kill() // as before holders, in order
			continue
		}
		wg.Add(1)
		go func() { // in parallel: each write is bounded, not instant
			defer wg.Done()
			if !p.detachHolder() {
				p.Kill()
			}
		}()
	}
	wg.Wait()
	// Last: the panes' output reaches the disk, for chats that a later
	// start resumes rather than reattaches.
	for _, p := range m.AllPanes() {
		p.closeScrollback()
	}
}

// LeftoverResult is what StopLeftoverHolders did.
type LeftoverResult struct {
	// Stopped holders were told to stop (chat and jobs end).
	Stopped int
	// Stale sockets (nobody listening) were removed.
	Stale int
	// Failed holders could not be reached; they are left as they are.
	Failed int
}

// StopLeftoverHolders is the boot step with the pane-holder switch off: a
// holder left by an earlier run with the switch on (or by a failed enable)
// would otherwise run its chat on unseen while RestoreOrphans resumes the
// same conversation in a new pane. Every holder in the dir is stopped, its
// scope stopped and its log removed, before RestoreOrphans. Linux only (the
// Mac never starts a holder); a missing dir is nothing to do. unitPrefix
// names the scopes as with the switch on.
func (m *Manager) StopLeftoverHolders(dir, unitPrefix string) LeftoverResult {
	if runtime.GOOS != "linux" {
		return LeftoverResult{}
	}
	if dir == "" {
		d, err := holder.DefaultDir()
		if err != nil {
			return LeftoverResult{}
		}
		dir = d
	}
	if _, err := os.Lstat(dir); err != nil {
		return LeftoverResult{}
	}
	host := &execHolderHost{goos: runtime.GOOS, dir: dir}
	if unitPrefix == "" {
		unitPrefix = DefaultHolderUnitPrefix
	}
	if ctl, err := exec.LookPath("systemctl"); err == nil && checkUnitPrefix(unitPrefix) == nil {
		host.scope = &systemdScope{ctl: ctl, prefix: unitPrefix}
	}
	res := m.stopLeftoverHolders(host)
	// Nothing replays a spool with the switch off: keep only those of
	// holders left alone (their chats may still run).
	m.sweepHolderSpools(host)
	return res
}

func (m *Manager) stopLeftoverHolders(host holderHost) LeftoverResult {
	sc, ok := host.(holderScanner)
	if !ok {
		return LeftoverResult{}
	}
	socks, err := sc.holderSockets()
	if err != nil {
		slog.Warn("pane holder (off): cannot scan the holder dir", "err", err)
		return LeftoverResult{}
	}
	var (
		mu    sync.Mutex
		res   LeftoverResult
		wg    sync.WaitGroup
		slots = make(chan struct{}, holderScanParallel)
	)
	for _, sock := range socks {
		id := strings.TrimSuffix(filepath.Base(sock), ".sock")
		if holder.ValidID(id) != nil {
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			out := m.stopLeftoverHolder(host, sc, id, sock)
			mu.Lock()
			res.Stopped += out.Stopped
			res.Stale += out.Stale
			res.Failed += out.Failed
			mu.Unlock()
		}()
	}
	wg.Wait()
	return res
}

// stopLeftoverHolder stops one holder left by an earlier run (switch off).
func (m *Manager) stopLeftoverHolder(host holderHost, sc holderScanner, id, sock string) LeftoverResult {
	c, err := host.Dial(sock)
	switch {
	case err == nil:
		stopHolderConn(c)
		holderCleanup(host, id, sock)
		slog.Warn("pane holder (off): stopped a holder left by an earlier run with --pane-holder=on; its chat is resumed in a new pane",
			"pane_id", id)
		return LeftoverResult{Stopped: 1}
	case holderAbsent(err):
		if rerr := sc.removeStaleSocket(sock); rerr != nil {
			slog.Warn("pane holder (off): stale socket not removed", "socket", sock, "err", rerr)
			return LeftoverResult{Failed: 1}
		}
		holderCleanup(host, id, sock)
		slog.Info("pane holder (off): removed a stale holder socket", "pane_id", id)
		return LeftoverResult{Stale: 1}
	default:
		slog.Warn("pane holder (off): cannot reach a leftover holder, leaving it; its chat is not resumed while it may run",
			"socket", sock, "err", err)
		if !errors.Is(err, client.ErrNotOwner) {
			// The host is kept, so StopHeldElsewhere works with the switch off.
			m.markHeldElsewhere(host, id, sock, "", "unreachable: "+err.Error())
		}
		return LeftoverResult{Failed: 1}
	}
}

// SweepHolderLogs removes holder logs (<dir>/<id>.log) that belong to no
// live holder socket and no pane this daemon knows: logs of chats that
// ended on their own and were collected, which no later close removes.
// Run it at boot after RestoreOrphans. It reports how many it removed.
func (m *Manager) SweepHolderLogs() int {
	h, ok := currentHolderHost().(*execHolderHost)
	if !ok {
		return 0
	}
	dir, err := h.socketDir()
	if err != nil {
		return 0
	}
	logs, _ := filepath.Glob(filepath.Join(dir, "*.log"))
	held := m.heldElsewhereIDs()
	removed := 0
	for _, path := range logs {
		id := strings.TrimSuffix(filepath.Base(path), ".log")
		if holder.ValidID(id) != nil || held[id] {
			continue
		}
		if _, known := m.PaneByID(id); known {
			continue
		}
		if fi, err := os.Lstat(filepath.Join(dir, id+".sock")); err == nil && fi.Mode().Type() == os.ModeSocket {
			continue
		}
		if err := os.Remove(path); err == nil {
			removed++
		}
	}
	if removed > 0 {
		slog.Info("pane holder: removed logs of chats that ended", "count", removed)
	}
	m.sweepHolderSpools(h)
	return removed
}

// forgetHolderLog removes a closed pane's holder log when no running
// holder will (its chat had already ended on its own).
func forgetHolderLog(paneID string) {
	if e, ok := currentHolderHost().(holderEnder); ok {
		e.holderEnded(holderProcess{}, paneID, true)
	}
}
