package pty

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// Phase 10 of docs/plans/chats-survive-daemon-restart.md: move chats off
// old pane-holder builds on purpose.
//
// A running holder keeps its build until its chat sleeps or closes, so a
// long-lived chat (an orchestrator above all) would stay on an old build
// forever. While the setting is on (holder_upgrade_setting.go), the daemon
// puts such a chat to sleep and wakes it at once, through the same
// HibernatePane/WakePane paths every other sleep and wake takes; the wake
// starts a holder of the current build. It does so only when nobody can
// tell, and never at the cost of work:
//
//   - only on Linux, with holders on and not degraded (adopt-only), and
//     only when the build new chats get is known and its binary is there:
//     a wake must land on a holder, never on a daemon-held pty;
//   - only a Claude chat on a holder of another build (holders this daemon
//     left alone, held elsewhere, are not panes and never touched);
//   - only a chat that is running and idle: agent idle or unknown, no open
//     permission prompt or question, no unsent typed text, no input or
//     transcript write for IdleMinutes, no output for a couple of minutes,
//     and not kept awake by the user;
//   - only when nothing runs in the chat but Claude and its MCP servers
//     (holder_upgrade_procs.go): a sleep ends every job in the chat;
//   - only when its session still resumes (the wake's own plan is built
//     first, as a dry run);
//   - an orchestrator's chat (any chat of a hidden project) only after
//     OrchestratorIdleMinutes (0: never), and never while the orchestrator
//     has work in flight (the guard: reports waiting to be typed, a chat
//     it started still working);
//   - one chat at a time, at most one every GapMinutes; a chat whose
//     upgrade did not land on the current build is not tried again.
//
// Each upgrade is logged ("holder upgrade:") and counted in /health
// (pane_holders.upgraded, pending_upgrade, upgrade_failed).

// HolderUpgradeCheckInterval is how often the daemon looks for a chat to
// upgrade.
const HolderUpgradeCheckInterval = time.Minute

// holderUpgradeQuietMinutes: no output for this long (in the upgrade's
// minutes, see SetHolderUpgradeMinute) besides the idle time, so a chat
// that is drawing something (a long tool's progress the hooks don't show)
// is left alone.
const holderUpgradeQuietMinutes = 2

// holderUpgradeSettleTimeout bounds the wait for a chat whose sleep went
// past its kill timeout to land asleep, so it can still be woken.
const holderUpgradeSettleTimeout = 20 * time.Second

// holderUpgradeGOOS is runtime.GOOS; tests pin it.
var holderUpgradeGOOS = runtime.GOOS

// holderUpgrader is the manager's upgrade state (Manager.holderUp).
type holderUpgrader struct {
	mu   sync.Mutex
	path string               // settings file; "" not persisted
	cfg  *holderUpgradeConfig // nil: defaults
	// guard vetoes a chat ("" lets it through); set by the daemon to the
	// orchestrator's "work in flight" check.
	guard func(*Pane) string
	// minute is how long one minute of the setting is; 0: a minute.
	// The daemon's --holder-upgrade-minute (tests) shortens it.
	minute    time.Duration
	lastCycle time.Time
	// failed: panes whose upgrade did not land; never tried again.
	failed            map[string]bool
	upgraded, nFailed int
	// held: the last reason each pending pane was held, logged on change.
	held map[string]string

	// Test hooks; nil: the real ones.
	procs func(holderPid int) (chatProcSnapshot, error)
}

// SetHolderUpgradeGuard sets the check that can veto upgrading a chat
// (non-empty reason). The daemon wires the orchestrator's "work in
// flight" check here.
func (m *Manager) SetHolderUpgradeGuard(fn func(*Pane) string) {
	m.holderUp.mu.Lock()
	m.holderUp.guard = fn
	m.holderUp.mu.Unlock()
}

// SetHolderUpgradeMinute sets the length of one minute in the upgrade
// setting (idle time, gap). Only tests shorten it; <= 0 means a minute.
func (m *Manager) SetHolderUpgradeMinute(d time.Duration) {
	m.holderUp.mu.Lock()
	m.holderUp.minute = d
	m.holderUp.mu.Unlock()
}

func (m *Manager) upgradeMinute() time.Duration {
	m.holderUp.mu.Lock()
	defer m.holderUp.mu.Unlock()
	if m.holderUp.minute <= 0 {
		return time.Minute
	}
	return m.holderUp.minute
}

// holderUpgradeUnavailable says why chats can't be upgraded on this
// daemon; "" when they can.
func holderUpgradeUnavailable() string {
	if holderUpgradeGOOS != "linux" {
		return "chats on this machine don't run in pane holders"
	}
	if degraded, why := PaneHoldersDegraded(); degraded {
		return "pane holders are degraded (" + why + "): a woken chat would not get a holder"
	}
	if holderHostForStart() == nil {
		return "pane holders are off"
	}
	return ""
}

// holderBuildReporter is a host that knows the build it starts holders
// with.
type holderBuildReporter interface {
	buildVersion() (string, error)
}

// currentHolderBuild is the build new (and woken) chats start on.
func currentHolderBuild() (string, error) {
	host := holderHostForStart()
	if host == nil {
		return "", errors.New("pane holders are off")
	}
	r, ok := host.(holderBuildReporter)
	if !ok {
		return "", fmt.Errorf("%T cannot report its holder build", host)
	}
	return r.buildVersion()
}

// holderBuildCache maps "<bin>|<size>|<mtime>" to the build it reports.
var holderBuildCache sync.Map

// buildVersion asks the holder binary for its version, once per file. It
// fails when the binary is gone, so no chat is put to sleep that could not
// be woken onto a holder.
func (h *execHolderHost) buildVersion() (string, error) {
	fi, err := os.Stat(h.bin)
	if err != nil {
		return "", fmt.Errorf("holder binary: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("holder binary %s is not an executable file", h.bin)
	}
	key := fmt.Sprintf("%s|%d|%d", h.bin, fi.Size(), fi.ModTime().UnixNano())
	if v, ok := holderBuildCache.Load(key); ok {
		return v.(string), nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, h.bin, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w", h.bin, err)
	}
	v, err := parseHolderVersionLine(string(out))
	if err != nil {
		return "", err
	}
	holderBuildCache.Store(key, v)
	return v, nil
}

// parseHolderVersionLine reads "reck-pane-holder <version> (protocol M.m)".
func parseHolderVersionLine(s string) (string, error) {
	f := strings.Fields(s)
	if len(f) < 2 || f[0] != "reck-pane-holder" {
		return "", fmt.Errorf("unexpected holder --version output %q", strings.TrimSpace(s))
	}
	return f[1], nil
}

// holderInfo is the build and pid of the holder the pane runs on; ok is
// false for a pane not on a holder, or whose chat has exited.
func (p *Pane) holderInfo() (version string, holderPid int, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	hb, isHolder := p.backend.(*holderBackend)
	if !isHolder || hb == nil || p.exitCode != nil {
		return "", 0, false
	}
	pid := hb.holderPid
	if pid <= 0 {
		pid = hb.proc.Pid
	}
	return hb.version, pid, true
}

// RunHolderUpgrader checks every interval for a chat to move to the
// current holder build. It returns when ctx is done; on macOS at once.
func (m *Manager) RunHolderUpgrader(ctx context.Context, interval time.Duration) {
	if holderUpgradeGOOS != "linux" || interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			m.holderUpgradeTick(now)
		}
	}
}

// upgradeCandidate is a chat that passed the cheap checks.
type upgradeCandidate struct {
	pane       *Pane
	version    string
	holderPid  int
	claudePid  int
	session    string
	idleSince  time.Time
	orchestrat bool
}

// holderUpgradeTick upgrades at most one chat. It reports whether it
// tried one (put it to sleep).
func (m *Manager) holderUpgradeTick(now time.Time) bool {
	if holderUpgradeUnavailable() != "" {
		return false
	}
	cfg := m.holderUpgradeCfg()
	if !cfg.Enabled {
		return false
	}
	current, err := currentHolderBuild()
	if err != nil || current == "" {
		m.noteHeld("", fmt.Sprintf("current holder build unknown: %v", err))
		return false
	}
	minute := m.upgradeMinute()
	m.holderUp.mu.Lock()
	last := m.holderUp.lastCycle
	m.holderUp.mu.Unlock()
	if !last.IsZero() && now.Sub(last) < time.Duration(cfg.GapMinutes)*minute {
		return false
	}

	var cands []upgradeCandidate
	for _, p := range m.AllPanes() {
		c, pending, why := m.upgradeCheck(p, current, cfg, now, minute)
		if !pending {
			continue
		}
		if why != "" {
			m.noteHeld(p.ID, why)
			continue
		}
		cands = append(cands, c)
	}
	sort.SliceStable(cands, func(i, j int) bool { return cands[i].idleSince.Before(cands[j].idleSince) })
	for _, c := range cands {
		if why := m.upgradeDeepCheck(c); why != "" {
			m.noteHeld(c.pane.ID, why)
			continue
		}
		if m.upgradeHolderChat(c, current, now) {
			return true
		}
	}
	return false
}

// upgradeCheck applies the cheap rules to p. pending is false for a pane
// that needs no upgrade (not a Claude chat on an old holder); why says
// what holds a pending one back ("" for a candidate).
func (m *Manager) upgradeCheck(p *Pane, current string, cfg holderUpgradeConfig, now time.Time, minute time.Duration) (upgradeCandidate, bool, string) {
	if p.Kind != proto.PaneKindClaude {
		return upgradeCandidate{}, false, ""
	}
	version, holderPid, ok := p.holderInfo()
	if !ok || version == current {
		return upgradeCandidate{}, false, ""
	}
	c := upgradeCandidate{pane: p, version: version, holderPid: holderPid}
	m.holderUp.mu.Lock()
	failed, guard := m.holderUp.failed[p.ID], m.holderUp.guard
	m.holderUp.mu.Unlock()
	if failed {
		return c, true, "an earlier upgrade did not land on the current build"
	}
	if st := p.State(); st != proto.PaneStateRunning {
		return c, true, "not running (" + string(st) + ")"
	}
	if pid, ok := p.Pid(); ok {
		c.claudePid = pid
	} else {
		return c, true, "no process"
	}
	if a := p.AgentState(); a != proto.AgentStateIdle && a != proto.AgentStateUnknown {
		return c, true, "agent is " + string(a)
	}
	if p.HasOpenPrompt() {
		return c, true, "a permission prompt or question is open"
	}
	if _, typed := p.UnsubmittedInputAt(); typed {
		return c, true, "text typed into it is not sent yet"
	}
	if p.Waking() {
		return c, true, "being woken"
	}
	sid, _ := p.CurrentSession()
	if sid == "" {
		return c, true, "no session to resume"
	}
	c.session = sid
	idleMin := cfg.IdleMinutes
	if IsHiddenProjectID(p.ProjectID) {
		c.orchestrat = true
		if cfg.OrchestratorIdleMinutes == 0 {
			return c, true, "orchestrator chats are not upgraded (setting)"
		}
		idleMin = cfg.OrchestratorIdleMinutes
	} else if m.PaneKeepAwake(p) {
		// The user asked this chat never to be stopped.
		return c, true, "kept awake"
	}
	c.idleSince = m.lastActivity(p)
	if idle := now.Sub(c.idleSince); idle < time.Duration(idleMin)*minute {
		return c, true, fmt.Sprintf("used %s ago", idle.Round(time.Second))
	}
	if out := now.Sub(p.LastOutputAt()); out < holderUpgradeQuietMinutes*minute {
		return c, true, fmt.Sprintf("wrote output %s ago", out.Round(time.Second))
	}
	if guard != nil {
		if why := guard(p); why != "" {
			return c, true, why
		}
	}
	return c, true, ""
}

// upgradeDeepCheck applies the costly rules: nothing but Claude and its
// helpers runs in the chat, and its session resumes.
func (m *Manager) upgradeDeepCheck(c upgradeCandidate) string {
	read := m.holderUp.procs
	if read == nil {
		read = readChatProcs
	}
	snap, err := read(c.holderPid)
	if err != nil {
		return "cannot list the chat's processes: " + err.Error()
	}
	if _, ok := snap.Procs[c.claudePid]; !ok {
		return "the chat's process is not in its holder's process list"
	}
	if jobs := chatJobs(snap, c.holderPid, c.claudePid); len(jobs) > 0 {
		names := make([]string, 0, len(jobs))
		for _, j := range jobs {
			names = append(names, fmt.Sprintf("%s[%d]", j.Comm, j.Pid))
		}
		sort.Strings(names)
		return "something besides Claude runs in it: " + strings.Join(names, ", ")
	}
	if _, _, err := m.ResumeArgv(c.pane.ProjectID, c.session); err != nil {
		return "its session would not resume: " + err.Error()
	}
	return ""
}

// noteHeld logs why a pending chat is held back, once per change of
// reason ("" pane id: the whole rule).
func (m *Manager) noteHeld(paneID, why string) {
	m.holderUp.mu.Lock()
	if m.holderUp.held == nil {
		m.holderUp.held = map[string]string{}
	}
	prev := m.holderUp.held[paneID]
	m.holderUp.held[paneID] = why
	m.holderUp.mu.Unlock()
	if prev == why || strings.HasPrefix(why, "used ") || strings.HasPrefix(why, "wrote output ") {
		// Idle time changes every check; it is not news.
		return
	}
	slog.Info("holder upgrade: chat held back", "pane", paneID, "why", why)
}

// upgradeHolderChat puts c to sleep and wakes it. It reports whether the
// chat was put to sleep (the gap then starts).
func (m *Manager) upgradeHolderChat(c upgradeCandidate, current string, measured time.Time) bool {
	p := c.pane
	rec := proto.SleepRecord{SleptAt: time.Now().UTC(), Reason: proto.SleepReasonHolderUpgrade,
		IdleSeconds: int64(measured.Sub(c.idleSince) / time.Second)}
	slog.Info("holder upgrade: putting an idle chat to sleep to wake it on the current holder build",
		"pane", p.ID, "project", p.ProjectID, "session", shortSessionID(c.session),
		"from", c.version, "to", current, "orchestrator", c.orchestrat)
	p.setQuietSleep(true)
	if err := m.hibernatePaneIfQuietSince(p.ID, measured, rec); err != nil {
		if !p.IsHibernated() && !p.isHibernating() {
			// Refused before anything was stopped: used meanwhile.
			p.setQuietSleep(false)
			slog.Info("holder upgrade: chat not put to sleep", "pane", p.ID, "err", err)
			return false
		}
		// Past the kill timeout: wait for it to land asleep, then wake it.
		select {
		case <-p.exitedChan():
		case <-time.After(holderUpgradeSettleTimeout):
		}
		slog.Warn("holder upgrade: sleep was slow", "pane", p.ID, "err", err)
	}
	m.holderUp.mu.Lock()
	m.holderUp.lastCycle = time.Now()
	delete(m.holderUp.held, p.ID)
	m.holderUp.mu.Unlock()

	err := m.WakePane(p.ID)
	got, _, onHolder := p.holderInfo()
	if err == nil && onHolder && got == current {
		m.holderUp.mu.Lock()
		m.holderUp.upgraded++
		m.holderUp.mu.Unlock()
		sid, _ := p.CurrentSession()
		slog.Info("holder upgrade: chat moved to the current holder build",
			"pane", p.ID, "project", p.ProjectID, "session", shortSessionID(sid), "from", c.version, "to", current)
		return true
	}
	m.holderUp.mu.Lock()
	m.holderUp.nFailed++
	if m.holderUp.failed == nil {
		m.holderUp.failed = map[string]bool{}
	}
	m.holderUp.failed[p.ID] = true
	m.holderUp.mu.Unlock()
	slog.Warn("holder upgrade: chat did not land on the current holder build",
		"pane", p.ID, "project", p.ProjectID, "from", c.version, "to", current,
		"now_on", got, "on_holder", onHolder, "state", p.State(), "err", err)
	return true
}

func (p *Pane) setQuietSleep(on bool) {
	p.mu.Lock()
	p.quietSleep = on
	p.mu.Unlock()
}

// isHibernating reports whether a sleep of the pane is under way.
func (p *Pane) isHibernating() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.hibernating
}

// addHolderUpgradeStatus fills /health's upgrade fields.
func (m *Manager) addHolderUpgradeStatus(st *proto.PaneHolderStatus) {
	if holderUpgradeUnavailable() != "" {
		return
	}
	current, err := currentHolderBuild()
	if err != nil {
		return
	}
	st.Current = current
	for _, p := range m.AllPanes() {
		if p.Kind != proto.PaneKindClaude {
			continue
		}
		if v, _, ok := p.holderInfo(); ok && v != current {
			st.PendingUpgrade++
		}
	}
	m.holderUp.mu.Lock()
	st.Upgraded, st.UpgradeFailed = m.holderUp.upgraded, m.holderUp.nFailed
	m.holderUp.mu.Unlock()
}
