package pty

import (
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Hibernation, manager side: when to stop an idle Claude pane's process
// and how to bring it back. The pane-level mechanics are in hibernate.go.

// hibernateKillTimeout bounds how long HibernatePane waits for the child
// to exit after it has been signalled.
const hibernateKillTimeout = 10 * time.Second

// wakeFlushTimeoutNanos is how long queued input waits for the agent's
// session-start signal before it is delivered anyway (10 s). Atomic so
// tests can shorten it while a flush goroutine from an earlier test is
// still winding down.
var wakeFlushTimeoutNanos atomic.Int64

func init() { wakeFlushTimeoutNanos.Store(int64(10 * time.Second)) }

func wakeFlushTimeout() time.Duration { return time.Duration(wakeFlushTimeoutNanos.Load()) }

// resolveClaudeResume works out where and how a recorded Claude session
// can be resumed: the cwd its transcript really lives under, and whether
// the transcript holds no conversation (in which case the caller starts
// a fresh session under the same id instead of `--resume`).
func (m *Manager) resolveClaudeResume(projectRoot string, e sessions.Entry) (sessions.Entry, bool, error) {
	realCwd, ok := m.resolveResumeCwd(projectRoot, e.Cwd, e.SessionID)
	if !ok {
		return e, false, fmt.Errorf("%w: session %s", ErrResumeWorktreeGone, shortSessionID(e.SessionID))
	}
	e.Cwd = realCwd
	empty := sessions.TranscriptHasNoConversation(m.claudeProjectsDirOrDefault(), e.Cwd, e.SessionID)
	return e, empty, nil
}

// HibernatePane stops an idle Claude pane's process and parks the pane.
// It refuses non-Claude panes, and panes that are working, waiting on a
// permission prompt, or being woken.
func (m *Manager) HibernatePane(paneID string) error {
	pane, ok := m.PaneByID(paneID)
	if !ok {
		return errors.New("pane not found")
	}
	if pane.Kind != proto.PaneKindClaude {
		return fmt.Errorf("only claude panes hibernate, not %s", pane.Kind)
	}
	if err := pane.HibernateIfIdle(hibernateKillTimeout); err != nil {
		return err
	}
	if m.afterHibernateHook != nil {
		m.afterHibernateHook(pane)
	}
	m.markAsleep(pane, manualSleepRecord(time.Now()))
	m.recomputeAggregate(pane.ProjectID)
	return nil
}

// WakePane resumes a hibernated pane's session in a new process. It
// returns once the process has been started (or failed to). Waking a
// pane that is already running is a no-op; concurrent calls share one
// wake.
func (m *Manager) WakePane(paneID string) error {
	pane, ok := m.PaneByID(paneID)
	if !ok {
		return errors.New("pane not found")
	}
	owner, done := pane.wakeBegin()
	if owner {
		m.runWake(pane)
	}
	if done == nil {
		return nil
	}
	<-done
	return pane.wakeErr()
}

// DeliverInput is the single entry point for input bound for a pane's
// child. For a running pane it is Pane.Write. For a hibernated pane it
// wakes the pane and holds the input until the agent is ready; terminal
// chatter (focus reports, mouse reports, query replies) is dropped
// instead, so looking at a sleeping pane does not wake it.
func (m *Manager) DeliverInput(pane *Pane, data []byte) error {
	// Typing into a resumed chat answers its Continue offer, even while
	// the input waits for a wake.
	pane.dropContinueOnInput(data)
	switch pane.wakeEnqueue(data) {
	case wakeStart:
		go m.runWake(pane)
		return nil
	case wakeStartAfterPark:
		parked := pane.exitedChan()
		go func() {
			<-parked
			m.runWake(pane)
		}()
		return nil
	case wakeQueued, wakeDropped:
		return nil
	case wakeFull:
		return ErrWakeQueueFull
	}
	err := pane.Write(data)
	if errors.Is(err, ErrPaneHibernated) {
		// Chatter that raced with the pane going to sleep.
		return nil
	}
	return err
}

// runWake performs the restart phase and hands over to the flush phase.
// The caller must own the wake (wakeEnqueue returned wakeStart, or
// wakeBegin returned owner).
func (m *Manager) runWake(pane *Pane) {
	m.MakeRoom(NewChatMemoryNeed)
	err := m.restartClaude(pane)
	pane.wakeRestartDone(err)
	if err != nil {
		slog.Warn("wake pane failed", "pane", pane.ID, "project", pane.ProjectID, "err", err)
		if reason := pane.takeUpgradeWake(); reason != "" {
			// A holder upgrade's or model change's own wake: the chat
			// stays asleep instead of ending; the next input retries.
			m.keepAsleepAfterUpgradeWake(pane, reason)
			return
		}
		pane.FailWake("resume failed: " + err.Error())
		m.recomputeAggregate(pane.ProjectID)
		return
	}
	slog.Info("woke pane", "pane", pane.ID, "project", pane.ProjectID)
	go m.flushWake(pane)
}

// flushWake delivers queued input once the agent has started, or after
// the flush timeout if it never says so.
func (m *Manager) flushWake(pane *Pane) {
	pane.mu.Lock()
	ready, exited := pane.wake.ready, pane.exited
	pane.mu.Unlock()

	timer := time.NewTimer(wakeFlushTimeout())
	defer timer.Stop()
	select {
	case <-ready:
	case <-timer.C:
	case <-exited:
		pane.wakeAbort()
		return
	}
	for {
		data, ok := pane.wakeTakeQueue()
		if !ok {
			return
		}
		if err := pane.Write(data); err != nil {
			slog.Warn("wake pane: delivering queued input failed", "pane", pane.ID, "err", err)
			pane.wakeAbort()
			return
		}
	}
}

// restartClaude starts `claude --resume <session>` inside a hibernated
// pane, with the cwd and launch extras the session last ran with.
func (m *Manager) restartClaude(pane *Pane) error {
	if pane.Kind != proto.PaneKindClaude {
		return fmt.Errorf("only claude panes can be woken, not %s", pane.Kind)
	}
	if m.sessions == nil {
		return errors.New("session index unavailable")
	}
	projectID := pane.ProjectID
	m.mu.RLock()
	proj, ok := m.projects[projectID]
	m.mu.RUnlock()
	if !ok {
		return errors.New("project not found")
	}
	sid, _ := pane.CurrentSession()
	if sid == "" {
		return errors.New("pane has no session to resume")
	}
	entry, found, err := m.sessions.Get(projectID, sid)
	if err != nil {
		return fmt.Errorf("sessions lookup: %w", err)
	}
	if !found {
		return fmt.Errorf("session %s is no longer in the index", shortSessionID(sid))
	}
	entry, empty, err := m.resolveClaudeResume(proj.Cwd, entry)
	if err != nil {
		return err
	}
	plan, launch, err := m.claudeResumePlan(proj, entry, empty)
	if err != nil {
		return err
	}

	undoSetAside := func() {}
	if empty {
		undo, serr := sessions.SetAsideTranscript(m.claudeProjectsDirOrDefault(), entry.Cwd, entry.SessionID)
		if serr != nil {
			return fmt.Errorf("set aside empty transcript: %w", serr)
		}
		undoSetAside = undo
	}
	cwd := plan.Cwd
	if cwd == "" {
		cwd = proj.Cwd
	}
	slog.Info("wake pane",
		"pane", pane.ID,
		"project", projectID,
		"argv", redactArgv(plan.Argv),
		"cwd", cwd)
	plan = pane.withModelFallback(plan)
	pane.armResumeFallback(plan, cwd, pane.launchEnvCopy())
	if err := pane.Restart(plan.Argv, cwd, pane.launchEnvCopy()); err != nil {
		undoSetAside()
		return err
	}

	now := time.Now().UTC()
	// Ordered with markAsleep: see Pane.awakeMu.
	pane.awakeMu.Lock()
	defer pane.awakeMu.Unlock()
	switch {
	case plan.NewSessionID != "":
		pane.setSession(plan.NewSessionID, plan.SessionName)
		if uerr := m.sessions.Upsert(projectID, sessions.Entry{
			Kind:         proto.PaneKindClaude,
			SessionID:    plan.NewSessionID,
			Name:         plan.SessionName,
			Cwd:          cwd,
			CreatedAt:    now,
			LastActiveAt: now,
			LastPaneID:   pane.ID,
			WasLive:      true,
			Awake:        awakeTrue(),
			Launch:       launch,
		}); uerr != nil {
			slog.Warn("sessions: upsert on wake failed", "err", uerr, "project", projectID, "session", shortSessionID(plan.NewSessionID))
		}
		// The sleeping session's row woke into a fresh session.
		if merr := m.sessions.MarkWoken(projectID, sid, now); merr != nil {
			slog.Warn("sessions: mark woken failed", "err", merr, "project", projectID, "session", shortSessionID(sid))
		}
	default:
		entry.LastActiveAt = now
		entry.LastPaneID = pane.ID
		entry.WasLive = true
		entry.Awake = awakeTrue()
		// Upsert stamps woke_at on the record it holds now; the copy read
		// before Restart is not carried, so a newer record is not lost.
		entry.LastSleep = nil
		if uerr := m.sessions.Upsert(projectID, entry); uerr != nil {
			slog.Warn("sessions: upsert on wake failed", "err", uerr, "project", projectID, "session", shortSessionID(entry.SessionID))
		}
	}
	return nil
}

// ErrPaneNotFound is returned when a pane id does not name a pane in the
// given project. Exported so the HTTP layer can map it to 404.
var ErrPaneNotFound = errors.New("pane not found")

// SetPaneKeepAwake sets or clears the user's opt-out from hibernation
// for a Claude pane. The flag is stored with the pane's session, so it
// survives a daemon restart.
func (m *Manager) SetPaneKeepAwake(projectID, paneID string, keep bool) error {
	pane, ok := m.GetPane(projectID, paneID)
	if !ok {
		return ErrPaneNotFound
	}
	if pane.Kind != proto.PaneKindClaude {
		return fmt.Errorf("keep-awake applies to claude panes only, not %s", pane.Kind)
	}
	if m.sessions == nil {
		return errors.New("session persistence disabled")
	}
	sid, _ := pane.CurrentSession()
	if sid == "" {
		return errors.New("pane has no session to store the flag against")
	}
	if err := m.sessions.SetKeepAwake(projectID, sid, keep); err != nil {
		return fmt.Errorf("persist keep_awake: %w", err)
	}
	return nil
}

// PaneKeepAwake reports whether the pane is opted out of hibernation.
func (m *Manager) PaneKeepAwake(pane *Pane) bool {
	if m.sessions == nil {
		return false
	}
	sid, _ := pane.CurrentSession()
	if sid == "" {
		return false
	}
	e, ok, err := m.sessions.Get(pane.ProjectID, sid)
	return err == nil && ok && e.KeepAwake
}

// registerDormant brings a previously-live Claude session back as a
// hibernated pane: it gets a pane id, its place in the project and its
// session binding, but no process. The first user input wakes it.
//
// It applies the checks a real resume would, so a session that cannot be
// resumed is reported now (and handled by the caller exactly like a
// failed respawn) rather than when the user first types into it.
//
// rec is why the restore brought it back sleeping; nil when the chat was
// already asleep before the restart, which keeps the reason it had.
func (m *Manager) registerDormant(projectID string, e sessions.Entry, rec *proto.SleepRecord) (*Pane, error) {
	if m.sessions == nil {
		return nil, errors.New("session index unavailable")
	}
	if e.Kind != proto.PaneKindClaude || e.SessionID == "" {
		return nil, errors.New("only claude sessions can be restored dormant")
	}
	m.mu.RLock()
	proj, ok := m.projects[projectID]
	m.mu.RUnlock()
	if !ok {
		return nil, errors.New("project not found")
	}
	resolved, _, err := m.resolveClaudeResume(proj.Cwd, e)
	if err != nil {
		return nil, err
	}

	// The chat's last output (and a Continue offer if it was cut off
	// mid-turn) sits above the sleeping line.
	seed, midTurn := m.savedScrollback(e.LastPaneID)
	pane := newDormant(projectID, proto.PaneKindClaude, seed)
	pane.Cwd = resolved.Cwd
	pane.setSession(resolved.SessionID, resolved.Name)
	m.attachScrollback(pane, midTurn)

	reservation := "session:" + e.SessionID
	m.mu.Lock()
	if m.reservedSlots[reservation] || m.isSessionLiveLocked(e.SessionID) {
		m.mu.Unlock()
		pane.discardScrollback()
		return nil, fmt.Errorf("%w: %s", ErrSessionAlreadyLive, shortSessionID(e.SessionID))
	}
	m.byID[pane.ID] = pane
	m.byProj[projectID] = append(m.byProj[projectID], pane)
	m.mu.Unlock()
	m.handOverScrollback(pane, e.LastPaneID)

	// The same exit bookkeeping CreatePaneWith wires for a spawned pane.
	pid := pane.ID
	pane.OnExit(func(string) {
		sid, _ := pane.CurrentSession()
		if terr := m.sessions.Touch(projectID, sid, pid, time.Now().UTC()); terr != nil {
			slog.Warn("sessions: touch on exit failed", "err", terr, "project", projectID, "session", shortSessionID(sid))
		}
	})
	pane.OnStoplightChange(func(proto.Stoplight) {
		m.recomputeAggregate(projectID)
	})
	pane.OnExit(func(paneID string) {
		if m.autoNames != nil {
			m.autoNames.Forget(paneID)
		}
	})

	resolved.LastPaneID = pane.ID
	resolved.WasLive = true
	asleep := false
	resolved.Awake = &asleep
	if rec != nil {
		resolved.LastSleep = rec.Clone()
		logChatSlept(projectID, pane.ID, resolved.SessionID, *rec)
	}
	if uerr := m.sessions.Upsert(projectID, resolved); uerr != nil {
		slog.Warn("sessions: upsert on dormant restore failed", "err", uerr, "project", projectID, "session", shortSessionID(resolved.SessionID))
	}
	slog.Info("restore pane dormant", "project", projectID, "pane", pane.ID, "session", shortSessionID(resolved.SessionID))
	m.recomputeAggregate(projectID)
	return pane, nil
}

// hibernatePaneIfQuietSince is HibernatePane for the idle sweep: it
// also refuses when the pane was used after `measured`, the moment the
// sweep judged it idle.
func (m *Manager) hibernatePaneIfQuietSince(paneID string, measured time.Time, rec proto.SleepRecord) error {
	pane, ok := m.PaneByID(paneID)
	if !ok {
		return errors.New("pane not found")
	}
	if pane.Kind != proto.PaneKindClaude {
		return fmt.Errorf("only claude panes hibernate, not %s", pane.Kind)
	}
	if err := pane.HibernateIfQuietSince(hibernateKillTimeout, measured); err != nil {
		return err
	}
	if m.afterHibernateHook != nil {
		m.afterHibernateHook(pane)
	}
	m.markAsleep(pane, rec)
	m.recomputeAggregate(pane.ProjectID)
	return nil
}

// awakeTrue is a fresh pointer for sessions.Entry.Awake = true.
func awakeTrue() *bool {
	v := true
	return &v
}

// claudeResumePlan builds the spawn plan that resumes (or, when empty,
// freshly starts) a Claude session: the Claude command, the session's
// recorded launch extras and global preamble, through the Claude adapter.
// Extras that no longer validate are dropped (issue #191); launch is the
// spec actually used.
func (m *Manager) claudeResumePlan(proj config.Project, entry sessions.Entry, empty bool) (plan agent.SpawnPlan, launch *sessions.LaunchSpec, err error) {
	adapter, err := m.adapters.Lookup(proto.PaneKindClaude)
	if err != nil {
		return agent.SpawnPlan{}, nil, err
	}
	launch = m.recordedLaunchFor(proj.ID, proto.PaneKindClaude, &entry)
	var sessionModel sessions.ModelSettings
	if !empty {
		sessionModel = m.sessionModelFor(entry)
	}
	build := func(l *sessions.LaunchSpec) (agent.SpawnPlan, error) {
		req := agent.SpawnRequest{
			Project:          proj,
			DefaultClaudeCmd: m.claudeCmd,
			Sessions:         m.sessions,
			Preamble:         m.buildPreambleCtx(proj),
		}
		if l != nil {
			req.ExtraArgs = append([]string(nil), l.ExtraArgs...)
			req.GlobalPreamble = l.GlobalPreamble
			req.PinnedFlags = append([]string(nil), l.PinnedFlags...)
		}
		if empty {
			req.ExtraArgs = chosenArgs(req.ExtraArgs, &entry, req.PinnedFlags)
			req.FreshSession = &entry
		} else {
			req.ResumeSessionID = entry.SessionID
			req.ResumeEntry = &entry
			req.SessionModel = sessionModel
		}
		return adapter.BuildSpawn(req)
	}
	plan, err = build(launch)
	if err != nil && !launch.IsEmpty() {
		slog.Warn("claude resume: recorded launch extras rejected — retrying without them",
			"project", proj.ID, "session", shortSessionID(entry.SessionID), "err", err)
		launch = &sessions.LaunchSpec{}
		plan, err = build(launch)
	}
	return plan, launch, err
}

// ResumeArgv is the command line and cwd that would resume a Claude
// session of the project now, as waking its pane would: for a sleeping
// pane or a closed chat, which have no running command to copy.
func (m *Manager) ResumeArgv(projectID, sessionID string) ([]string, string, error) {
	if m.sessions == nil {
		return nil, "", errors.New("session index unavailable")
	}
	m.mu.RLock()
	proj, ok := m.projects[projectID]
	m.mu.RUnlock()
	if !ok {
		return nil, "", errors.New("project not found")
	}
	entry, found, err := m.sessions.Get(projectID, sessionID)
	if err != nil {
		return nil, "", fmt.Errorf("sessions lookup: %w", err)
	}
	if !found {
		return nil, "", fmt.Errorf("session %s is not in the index", shortSessionID(sessionID))
	}
	entry, _, err = m.resolveClaudeResume(proj.Cwd, entry)
	if err != nil {
		return nil, "", err
	}
	plan, _, err := m.claudeResumePlan(proj, entry, false)
	if err != nil {
		return nil, "", err
	}
	cwd := plan.Cwd
	if cwd == "" {
		cwd = proj.Cwd
	}
	return plan.Argv, cwd, nil
}
