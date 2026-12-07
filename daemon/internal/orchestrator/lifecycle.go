package orchestrator

// Starting, restarting and resetting orchestrators.

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Size of a pane the daemon starts on its own; the app resizes it when it
// attaches.
const (
	autostartCols = 120
	autostartRows = 40
)

// autostartFallbackExtras are used when the app never sent its flags.
var autostartFallbackExtras = []string{"--remote-control"}

// legacyLastSession is the most recently active stored Claude
// conversation of the hidden project that is not in skip, or "".
func legacyLastSession(store *sessions.Store, skip map[string]bool) string {
	entries, err := store.List(ProjectID, sessions.ListOptions{})
	if err != nil || len(entries) == 0 {
		return ""
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].LastActiveAt.After(entries[j].LastActiveAt) })
	for _, e := range entries {
		if e.Kind == proto.PaneKindClaude && e.SessionID != "" && !skip[e.SessionID] {
			return e.SessionID
		}
	}
	return ""
}

// removeDead clears orchestrator panes whose process has gone, so a new
// one can resume their conversation.
func (c *Controller) removeDead() {
	for _, p := range c.cfg.Manager.PanesInProject(ProjectID) {
		if p.State() == proto.PaneStateExited {
			_ = c.cfg.Manager.DeletePane(ProjectID, p.ID)
		}
	}
}

// rememberAppExtras stores the flags the app sent, for starts the daemon
// makes on its own.
func (c *Controller) rememberAppExtras(extras []string) {
	extras = append([]string{}, extras...)
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	if c.settings.LastAppExtras != nil && slices.Equal(c.settings.LastAppExtras, extras) {
		return
	}
	next := c.settings.normalized()
	next.LastAppExtras = extras
	if err := SaveSettingsTo(c.settingsBlob, next); err != nil {
		slog.Warn("orchestrator: remember the app's launch flags", "err", err)
		return
	}
	c.settings = next
}

// Autostart starts (resuming) the first orchestrator without the app. See
// autostart.
func (c *Controller) Autostart() (*pty.Pane, error) { return c.autostart(FirstID) }

// autostart starts (resuming) orchestrator id without the app, with the
// flags the app last sent, so it is reachable from the Claude app after a
// daemon restart. For the first orchestrator it does nothing, returning
// nil, on a daemon where it never ran; every other one was added by the
// user and always runs.
func (c *Controller) autostart(id string) (*pty.Pane, error) {
	if c.closed(id) {
		return nil, nil // closed by the user: started only once reopened
	}
	if p, ok := c.PaneFor(id); ok {
		return p, nil
	}
	extras := c.Settings().LastAppExtras
	if extras == nil {
		if id == FirstID && c.lastSessionFor(id) == "" {
			return nil, nil
		}
		extras = autostartFallbackExtras
	}
	return c.ensureFor(id, autostartCols, autostartRows, extras)
}

// autostartAll runs autostart for every orchestrator and returns the
// errors by id.
func (c *Controller) autostartAll() map[string]error {
	errs := map[string]error{}
	for _, info := range c.List() {
		if _, err := c.autostart(info.ID); err != nil {
			errs[info.ID] = err
		}
	}
	return errs
}

// Ensure returns the first orchestrator's pane, starting it if needed
// with no app extras. See EnsureFor.
func (c *Controller) Ensure(cols, rows int) (*pty.Pane, error) {
	return c.EnsureWith(cols, rows, nil)
}

// EnsureWith is EnsureFor for the first orchestrator.
func (c *Controller) EnsureWith(cols, rows int, appExtras []string) (*pty.Pane, error) {
	return c.EnsureFor(FirstID, cols, rows, appExtras)
}

// EnsureFor returns orchestrator id's pane, starting it if needed:
// resuming its conversation when there is one, else a fresh one.
// appExtras are the flags the app launches regular Claude panes with;
// they are used when the settings say so. A pane already running is
// returned as it is. Concurrent calls share one start.
func (c *Controller) EnsureFor(id string, cols, rows int, appExtras []string) (*pty.Pane, error) {
	if _, ok := c.instance(id); !ok {
		return nil, ErrUnknownOrchestrator
	}
	if c.closed(id) {
		return nil, ErrOrchestratorClosed
	}
	c.rememberAppExtras(appExtras)
	return c.ensureFor(id, cols, rows, appExtras)
}

func (c *Controller) ensureFor(id string, cols, rows int, appExtras []string) (*pty.Pane, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	inst, ok := c.instance(id)
	if !ok {
		return nil, ErrUnknownOrchestrator
	}
	if c.closed(id) {
		// Checked again under the lock: a Close may have come between.
		return nil, ErrOrchestratorClosed
	}
	if p, ok := c.PaneFor(id); ok {
		return p, nil
	}
	c.removeDead()
	useUserFlags, err := inst.starts.admit(time.Now())
	if err != nil {
		return nil, err
	}
	if err := writeFiles(c.folder, c.cfg.DaemonURL, c.cfg.HookCommand); err != nil {
		return nil, fmt.Errorf("orchestrator: write files: %w", err)
	}
	opts, user := c.launchOptions(id, inst.token, appExtras, useUserFlags)
	if sid := c.lastSessionFor(id); sid != "" {
		resume := opts
		resume.ResumeSessionID = sid
		if p, err := c.cfg.Manager.CreatePaneWith(ProjectID, proto.PaneKindClaude, cols, rows, resume); err == nil {
			inst.resetFrom = "" // a conversation was resumed, not replaced
			c.started(inst, p, user)
			return p, nil
		}
		// The stored conversation cannot be resumed (transcript gone,
		// index stale). Start a new one rather than leave the user with
		// no orchestrator.
	}
	if e, ok := c.entryOf(id); ok {
		opts.Name = e.Name // its title in Claude Code and the Claude app
	}
	p, err := c.cfg.Manager.CreatePaneWith(ProjectID, proto.PaneKindClaude, cols, rows, opts)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: start pane: %w", err)
	}
	if inst.resetFrom != "" {
		// New conversation: the same tab under a new session id.
		if sid, _ := p.CurrentSession(); sid != "" {
			c.cfg.Manager.NotifySessionSwitch(ProjectID, inst.resetFrom, sid)
		}
		inst.resetFrom = ""
	}
	c.started(inst, p, user)
	return p, nil
}

// started marks a new orchestrator pane keep-awake, so hibernation never
// puts it to sleep (which would also end its remote control), notes that
// it is this orchestrator's and in which conversation, and watches how
// its start goes.
func (c *Controller) started(inst *instance, p *pty.Pane, user []string) {
	if err := c.cfg.Manager.SetPaneKeepAwake(ProjectID, p.ID, true); err != nil {
		slog.Warn("orchestrator: mark keep-awake", "err", err)
	}
	c.regMu.Lock()
	inst.paneID = p.ID
	c.regMu.Unlock()
	sid, _ := p.CurrentSession()
	c.recordSession(inst.id, sid)
	inst.starts.watch(p, user)
}

// Restart closes every orchestrator's pane and keeps the conversations,
// so the next start resumes each with the current settings.
func (c *Controller) Restart() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	c.clearStartGuards()
	var errs []error
	for _, p := range c.cfg.Manager.PanesInProject(ProjectID) {
		if err := c.closePane(p); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// RestartFor closes orchestrator id's pane and keeps its conversation.
func (c *Controller) RestartFor(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	inst, ok := c.instance(id)
	if !ok {
		return ErrUnknownOrchestrator
	}
	inst.starts.clear()
	if p, ok := c.PaneFor(id); ok {
		return c.closePane(p)
	}
	return nil
}

// Reset ends the first orchestrator's conversation. See ResetFor.
func (c *Controller) Reset() error { return c.ResetFor(FirstID) }

// ResetFor ends orchestrator id's conversation: its pane is closed and
// its conversation forgotten, so its next start is fresh. Transcripts on
// disk and the other orchestrators are left alone.
func (c *Controller) ResetFor(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	inst, ok := c.instance(id)
	if !ok {
		return ErrUnknownOrchestrator
	}
	inst.starts.clear()
	ended := c.lastSessionFor(id)
	if p, ok := c.PaneFor(id); ok {
		if sid, _ := p.CurrentSession(); sid != "" {
			ended = sid
		}
		if err := c.closePane(p); err != nil {
			return err
		}
	}
	if ended != "" {
		inst.resetFrom = ended
	}
	c.regMu.Lock()
	inst.paneID = ""
	c.regMu.Unlock()
	return c.updateEntry(id, func(e entry) entry { e.SessionID, e.Adopted = "", true; return e })
}
