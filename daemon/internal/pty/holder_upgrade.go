package pty

import (
	"context"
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

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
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

// holderUpgradeTouchMinutes: no input for this long (in the upgrade's
// minutes), whatever the idle setting. Focus and mouse reports a window
// sends are input too, so this also means nobody looked at it lately.
const holderUpgradeTouchMinutes = 10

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
	// failed: "<pane id>|<build>" upgrades that did not land; that pane is
	// not tried again for that build.
	failed            map[string]bool
	upgraded, nFailed int
	// broken is a build a wake failed to start a holder of: no chat is
	// upgraded to it (a new install changes the build and lifts it).
	broken string
	// held: the last reason each pending pane was held, logged on change.
	held map[string]string
	// outsideNoted: panes already logged for a process outside their
	// scope (logged once: it explains why that chat never moves).
	outsideNoted map[string]bool
	// scans caches transcript scans (holder_upgrade_transcript.go).
	scans transcriptScanCache

	// Test hooks; nil: the real ones.
	procs func(holderPid int, scoped bool) (chatProcSnapshot, error)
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

// cachedBuildReporter is a host that can say its build without running
// anything (for /health); ok false when it doesn't know yet.
type cachedBuildReporter interface {
	cachedBuildVersion() (string, bool)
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

// knownHolderBuild is currentHolderBuild without running the binary: the
// value the upgrade check last read, for /health.
func knownHolderBuild() (string, bool) {
	host := holderHostForStart()
	if host == nil {
		return "", false
	}
	if c, ok := host.(cachedBuildReporter); ok {
		return c.cachedBuildVersion()
	}
	if r, ok := host.(holderBuildReporter); ok { // test hosts: no cost
		v, err := r.buildVersion()
		return v, err == nil
	}
	return "", false
}

// holderBuildCache maps "<bin>|<size>|<mtime>" to the build it reports;
// holderBuildMu runs one --version at a time.
var (
	holderBuildCache sync.Map
	holderBuildMu    sync.Mutex
)

func (h *execHolderHost) buildKey() (string, error) {
	fi, err := os.Stat(h.bin)
	if err != nil {
		return "", fmt.Errorf("holder binary: %w", err)
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return "", fmt.Errorf("holder binary %s is not an executable file", h.bin)
	}
	return fmt.Sprintf("%s|%d|%d", h.bin, fi.Size(), fi.ModTime().UnixNano()), nil
}

// cachedBuildVersion is the build of the binary as it is now, if a
// --version run already read it.
func (h *execHolderHost) cachedBuildVersion() (string, bool) {
	key, err := h.buildKey()
	if err != nil {
		return "", false
	}
	v, ok := holderBuildCache.Load(key)
	if !ok {
		return "", false
	}
	return v.(string), true
}

// buildVersion asks the holder binary for its version, once per file. It
// fails when the binary is gone, so no chat is put to sleep that could not
// be woken onto a holder.
func (h *execHolderHost) buildVersion() (string, error) {
	key, err := h.buildKey()
	if err != nil {
		return "", err
	}
	holderBuildMu.Lock()
	defer holderBuildMu.Unlock()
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

// holderInfo is the build and pid of the holder the pane runs on, and
// whether it runs in a systemd scope; ok is false for a pane not on a
// holder, or whose chat has exited.
func (p *Pane) holderInfo() (version string, holderPid int, scoped, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	hb, isHolder := p.backend.(*holderBackend)
	if !isHolder || hb == nil || p.exitCode != nil {
		return "", 0, false, false
	}
	pid := hb.holderPid
	if pid <= 0 {
		pid = hb.proc.Pid
	}
	return hb.version, pid, hb.proc.unit != "", true
}

// RunHolderUpgrader checks every interval for a chat to move to the
// current holder build. It returns when ctx is done; on macOS at once.
func (m *Manager) RunHolderUpgrader(ctx context.Context, interval time.Duration) {
	if holderUpgradeGOOS != "linux" || interval <= 0 {
		return
	}
	// Read the build once now, so /health can show it before the first
	// check (it never runs the binary itself).
	if holderUpgradeUnavailable() == "" {
		_, _ = currentHolderBuild()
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
	scoped     bool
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
	panes := m.AllPanes()
	m.pruneUpgradeState(panes)
	m.holderUp.mu.Lock()
	last, broken := m.holderUp.lastCycle, m.holderUp.broken
	m.holderUp.mu.Unlock()
	if broken != "" && broken == current {
		m.noteHeld("", "a wake could not start a holder of build "+current+"; waiting for another install")
		return false
	}
	if !last.IsZero() && now.Sub(last) < time.Duration(cfg.GapMinutes)*minute {
		return false
	}

	var cands []upgradeCandidate
	for _, p := range panes {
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
	version, holderPid, scoped, ok := p.holderInfo()
	if !ok || version == current {
		return upgradeCandidate{}, false, ""
	}
	c := upgradeCandidate{pane: p, version: version, holderPid: holderPid, scoped: scoped}
	m.holderUp.mu.Lock()
	failed, guard := m.holderUp.failed[p.ID+"|"+current], m.holderUp.guard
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
	// Only an idle its hooks reported: "unknown" may be a turn whose
	// events were lost.
	if a := p.AgentState(); a != proto.AgentStateIdle {
		if a == proto.AgentStateUnknown {
			return c, true, "agent is unknown (no idle reported)"
		}
		return c, true, "agent is " + string(a)
	}
	if n := p.viewerCount(); n > 0 {
		return c, true, fmt.Sprintf("open in a window (%d)", n)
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
	if in := p.LastInputAt(); !in.IsZero() && now.Sub(in) < holderUpgradeTouchMinutes*minute {
		return c, true, fmt.Sprintf("input %s ago (typing, focus or mouse)", now.Sub(in).Round(time.Second))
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
	p := c.pane
	argv, _, err := m.ResumeArgv(p.ProjectID, c.session)
	if err != nil {
		return "its session would not resume: " + err.Error()
	}
	scan, why := m.upgradeSessionScan(c)
	if why != "" {
		return why
	}
	p.mu.Lock()
	cwd := p.Cwd
	p.mu.Unlock()
	if why := scan.hold(launchPermissionMode(argv, filepath.Dir(m.claudeProjectsDirOrDefault()), cwd)); why != "" {
		return why
	}

	read := m.holderUp.procs
	if read == nil {
		read = readChatProcs
	}
	snap, err := read(c.holderPid, c.scoped)
	if err != nil {
		return "cannot list the chat's processes: " + err.Error()
	}
	if _, ok := snap.Procs[c.claudePid]; !ok {
		return "the chat's process is not in its holder's process list"
	}
	if len(snap.Outside) > 0 {
		m.noteOutside(p, snap)
	}
	if jobs := chatJobsWithin(snap, c.holderPid, c.claudePid, m.helperWindow(p, scan)); len(jobs) > 0 {
		names := make([]string, 0, len(jobs))
		for _, j := range jobs {
			name := fmt.Sprintf("%s[%d]", j.Comm, j.Pid)
			if snap.Outside[j.Pid] {
				name += " (outside its scope)"
			}
			names = append(names, name)
		}
		sort.Strings(names)
		return "something besides Claude runs in it: " + strings.Join(names, ", ")
	}
	return ""
}

// helperWindow is how long after Claude started a helper may have
// started, in clock ticks: helperStartWindow, or less when this run's
// first prompt (the hook's, or the transcript's first user line) came
// sooner. The pane's start stands in for Claude's (a little earlier).
func (m *Manager) helperWindow(p *Pane, scan sessionScan) uint64 {
	started := p.StartedAt()
	first := p.firstPrompt()
	if t := scan.firstPrompt; !t.IsZero() && (first.IsZero() || t.Before(first)) {
		first = t
	}
	if first.IsZero() {
		return helperStartWindow
	}
	d := first.Sub(started)
	if d < 0 {
		return 0
	}
	ticks := uint64(d / (time.Second / clockTicksPerSecond))
	if ticks > helperStartWindow {
		return helperStartWindow
	}
	return ticks
}

// upgradeSessionScan reads what this run of Claude wrote to its
// transcript (holder_upgrade_transcript.go); why is set when it can't.
func (m *Manager) upgradeSessionScan(c upgradeCandidate) (sessionScan, string) {
	p := c.pane
	p.mu.Lock()
	cwd := p.Cwd
	p.mu.Unlock()
	path, ok := sessions.FindTranscript(m.claudeProjectsDirOrDefault(), cwd, c.session)
	if !ok {
		return sessionScan{}, "its transcript was not found"
	}
	scan, err := m.holderUp.scans.scan(path, p.StartedAt(), time.Now())
	if err != nil {
		return sessionScan{}, "cannot read its transcript: " + err.Error()
	}
	return scan, ""
}

// noteOutside logs, once per pane, that a process of the chat runs
// outside its scope (Claude Code can move tools and MCP servers to
// cgroups of their own): such a chat is never upgraded.
func (m *Manager) noteOutside(p *Pane, snap chatProcSnapshot) {
	m.holderUp.mu.Lock()
	if m.holderUp.outsideNoted == nil {
		m.holderUp.outsideNoted = map[string]bool{}
	}
	done := m.holderUp.outsideNoted[p.ID]
	m.holderUp.outsideNoted[p.ID] = true
	m.holderUp.mu.Unlock()
	if done {
		return
	}
	names := make([]string, 0, len(snap.Outside))
	for pid := range snap.Outside {
		names = append(names, fmt.Sprintf("%s[%d]", snap.Procs[pid].Comm, pid))
	}
	sort.Strings(names)
	slog.Info("holder upgrade: a process of the chat runs outside its scope; the chat is not upgraded while it runs",
		"pane", p.ID, "project", p.ProjectID, "processes", strings.Join(names, ", "))
}

// noteFirstPrompt records this run's first prompt.
func (p *Pane) noteFirstPrompt(at time.Time) {
	if at.IsZero() {
		at = time.Now()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if at.Before(p.startedAt) {
		return
	}
	if p.firstPromptAt.IsZero() || at.Before(p.firstPromptAt) {
		p.firstPromptAt = at
	}
}

func (p *Pane) firstPrompt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.firstPromptAt
}

// viewerCount is how many clients have the pane open.
func (p *Pane) viewerCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.subs)
}

// holderUpgradesPaused says why upgrades are paused: a wake could not
// start a holder of the build installed now. "" when not paused.
func (m *Manager) holderUpgradesPaused() string {
	m.holderUp.mu.Lock()
	broken := m.holderUp.broken
	m.holderUp.mu.Unlock()
	if broken == "" {
		return ""
	}
	if cur, ok := knownHolderBuild(); !ok || cur != broken {
		return ""
	}
	return "a wake could not start a holder of build " + broken + "; paused until another holder build is installed"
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
	if prev == why || strings.HasPrefix(why, "used ") || strings.HasPrefix(why, "wrote output ") || strings.HasPrefix(why, "input ") {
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
	if err := m.hibernateForUpgrade(p, measured, rec); err != nil {
		if !errors.Is(err, ErrHibernateTimeout) {
			// Refused before anything was stopped (used meanwhile, or
			// another rule put it to sleep first): leave it as it is.
			slog.Info("holder upgrade: chat not put to sleep", "pane", p.ID, "err", err)
			return false
		}
		// Committed but slow: wait for it to land asleep, then wake it.
		select {
		case <-p.exitedChan():
		case <-time.After(holderUpgradeSettleTimeout):
		}
		if !p.giveUpQuietSleep() {
			// Still not down: when it lands, it shows the usual line and
			// waits for input like any sleeping chat.
			m.markUpgradeFailed(p.ID, current, "")
			slog.Warn("holder upgrade: chat did not stop in time; left to sleep normally", "pane", p.ID, "err", err)
			return true
		}
		m.markAsleep(p, rec)
		m.recomputeAggregate(p.ProjectID)
	}
	m.holderUp.mu.Lock()
	m.holderUp.lastCycle = time.Now()
	delete(m.holderUp.held, p.ID)
	m.holderUp.mu.Unlock()

	p.mu.Lock()
	p.upgradeWake = proto.SleepReasonHolderUpgrade
	p.mu.Unlock()
	err := m.WakePane(p.ID)
	p.takeUpgradeWake()
	got, _, _, onHolder := p.holderInfo()
	if err == nil && onHolder && got == current {
		m.holderUp.mu.Lock()
		m.holderUp.upgraded++
		m.holderUp.mu.Unlock()
		sid, _ := p.CurrentSession()
		slog.Info("holder upgrade: chat moved to the current holder build",
			"pane", p.ID, "project", p.ProjectID, "session", shortSessionID(sid), "from", c.version, "to", current)
		return true
	}
	// The wake did not land on the current build. When it could not start
	// at all, the build itself is suspect: stop upgrading to it.
	broken := ""
	if err != nil || !onHolder {
		broken = current
	}
	m.markUpgradeFailed(p.ID, current, broken)
	slog.Warn("holder upgrade: chat did not land on the current holder build",
		"pane", p.ID, "project", p.ProjectID, "from", c.version, "to", current,
		"now_on", got, "on_holder", onHolder, "state", p.State(), "err", err,
		"upgrades_paused", broken != "")
	return true
}

// hibernateForUpgrade is hibernatePaneIfQuietSince with a quiet sleep.
func (m *Manager) hibernateForUpgrade(p *Pane, measured time.Time, rec proto.SleepRecord) error {
	if err := p.hibernateQuietIfQuietSince(hibernateKillTimeout, measured); err != nil {
		return err
	}
	if m.afterHibernateHook != nil {
		m.afterHibernateHook(p)
	}
	m.markAsleep(p, rec)
	m.recomputeAggregate(p.ProjectID)
	return nil
}

func (m *Manager) markUpgradeFailed(paneID, build, broken string) {
	m.holderUp.mu.Lock()
	defer m.holderUp.mu.Unlock()
	m.holderUp.nFailed++
	if m.holderUp.failed == nil {
		m.holderUp.failed = map[string]bool{}
	}
	m.holderUp.failed[paneID+"|"+build] = true
	if broken != "" {
		m.holderUp.broken = broken
	}
}

// pruneUpgradeState forgets panes that are gone.
func (m *Manager) pruneUpgradeState(panes []*Pane) {
	live := make(map[string]bool, len(panes))
	for _, p := range panes {
		live[p.ID] = true
	}
	m.holderUp.mu.Lock()
	defer m.holderUp.mu.Unlock()
	for k := range m.holderUp.failed {
		if id, _, _ := strings.Cut(k, "|"); !live[id] {
			delete(m.holderUp.failed, k)
		}
	}
	for id := range m.holderUp.held {
		if id != "" && !live[id] {
			delete(m.holderUp.held, id)
		}
	}
	for id := range m.holderUp.outsideNoted {
		if !live[id] {
			delete(m.holderUp.outsideNoted, id)
		}
	}
}

// takeUpgradeWake returns and clears the sleep reason of a wake that keeps
// the chat asleep if it fails (a holder upgrade's or a model change's); ""
// for any other wake.
func (p *Pane) takeUpgradeWake() proto.SleepReason {
	p.mu.Lock()
	defer p.mu.Unlock()
	was := p.upgradeWake
	p.upgradeWake = ""
	return was
}

// keepAsleepAfterUpgradeWake handles a failed wake of such a restart:
// the chat stays asleep, with the usual sleeping line and record, so the
// user's next input tries again (and shows any error then).
func (m *Manager) keepAsleepAfterUpgradeWake(p *Pane, reason proto.SleepReason) {
	banner := []byte(sleepingBanner)
	p.mu.Lock()
	if p.state != proto.PaneStateHibernated {
		p.mu.Unlock()
		return
	}
	p.replay.write(banner)
	subs := make([]*Subscriber, 0, len(p.subs))
	for _, s := range p.subs {
		subs = append(subs, s)
	}
	p.mu.Unlock()
	for _, s := range subs {
		select {
		case s.Output <- banner:
		default:
		}
	}
	m.markAsleep(p, proto.SleepRecord{SleptAt: time.Now().UTC(), Reason: reason})
	m.recomputeAggregate(p.ProjectID)
}

// addHolderUpgradeStatus fills /health's upgrade fields.
func (m *Manager) addHolderUpgradeStatus(st *proto.PaneHolderStatus) {
	if holderUpgradeUnavailable() != "" {
		return
	}
	current, ok := knownHolderBuild()
	if !ok {
		return
	}
	st.Current = current
	for _, p := range m.AllPanes() {
		if p.Kind != proto.PaneKindClaude {
			continue
		}
		if v, _, _, ok := p.holderInfo(); ok && v != current {
			st.PendingUpgrade++
		}
	}
	m.holderUp.mu.Lock()
	st.Upgraded, st.UpgradeFailed = m.holderUp.upgraded, m.holderUp.nFailed
	m.holderUp.mu.Unlock()
	st.UpgradesPaused = m.holderUpgradesPaused()
}

// giveUpQuietSleep decides, under the pane's lock, a slow upgrade sleep:
// asleep already (true: wake it now), or not yet, and then its sleep is
// no longer quiet, so when it lands it shows the usual line. One lock, so
// it can't land quiet in between.
func (p *Pane) giveUpQuietSleep() (asleep bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == proto.PaneStateHibernated {
		return true
	}
	p.quietSleep = false
	return false
}
