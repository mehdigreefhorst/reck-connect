package orchestrator

// Each orchestrator's permissions, and closing and reopening one.

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/proto"
)

// ErrOrchestratorClosed: the orchestrator was closed; Reopen it first.
var ErrOrchestratorClosed = errors.New("that orchestrator is closed; open it again first")

// PermissionsOf are orchestrator id's permissions.
func (c *Controller) PermissionsOf(id string) (Permissions, error) {
	e, ok := c.entryOf(id)
	if !ok {
		return Permissions{}, ErrUnknownOrchestrator
	}
	return e.permissions(), nil
}

// permsFor are the permissions orchestrator id's tools act under: none
// at all once it is gone, so a token that outlives its entry can do
// nothing.
func (c *Controller) permsFor(id string) Permissions {
	p, err := c.PermissionsOf(id)
	if err != nil {
		return lockedPermissions()
	}
	return p
}

// SetPermissions validates and stores orchestrator id's permissions. The
// tool rules apply to its next call; the launch preferences and extra
// instructions at its next start.
func (c *Controller) SetPermissions(id string, p Permissions) error {
	// Checked as sent (limits apply to the request), then as stored.
	if err := p.Validate(); err != nil {
		return err
	}
	p = p.normalized()
	if err := p.Validate(); err != nil {
		return err
	}
	if err := c.checkExtraInstructions(id, p.ExtraInstructions); err != nil {
		return err
	}
	if err := c.updateEntry(id, func(e entry) entry { e.Permissions = &p; return e }); err != nil {
		return err
	}
	if inst, ok := c.instance(id); ok {
		// New launch preferences deserve a start with the user's flags.
		inst.starts.clear()
	}
	c.peers.Broadcast()
	return nil
}

// Close stops orchestrator id and keeps it: its conversation, credential,
// view and permissions stay, and it is not started (by the daemon or an
// app opening the view) until Reopen. The first cannot be closed.
func (c *Controller) Close(id string) error {
	if id == FirstID {
		return ErrFirstOrchestrator
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	inst, ok := c.instance(id)
	if !ok {
		return ErrUnknownOrchestrator
	}
	gone := c.leavingOf(id)
	if err := c.updateEntry(id, func(e entry) entry { e.Closed = true; return e }); err != nil {
		return err
	}
	c.showFirstIfNoneVisible(gone)
	inst.starts.clear()
	if p, ok := c.PaneFor(id); ok {
		// Its conversation is in the list, so the next start resumes it.
		if sid, _ := p.CurrentSession(); sid != "" {
			c.recordSession(id, sid)
		}
		if err := c.closePane(p); err != nil {
			slog.Warn("orchestrator: close pane of a closed orchestrator", "orchestrator", id, "err", err)
		}
	}
	return nil
}

// Reopen lets a closed orchestrator start again; the daemon starts it on
// its next round, or the app when it opens it. Its conversation resumes.
func (c *Controller) Reopen(id string) error {
	e, ok := c.entryOf(id)
	if !ok {
		return ErrUnknownOrchestrator
	}
	if !e.Closed {
		return nil
	}
	if err := c.updateEntry(id, func(e entry) entry { e.Closed, e.Hidden = false, false; return e }); err != nil {
		return fmt.Errorf("orchestrator: reopen: %w", err)
	}
	c.peers.Broadcast()
	return nil
}

// keepReport reports whether orchestrator id may be given rep now: it
// wants reports and may use the chat's project. Asked when a report
// arrives and again just before it is typed.
func (c *Controller) keepReport(id string, rep proto.ChatReport) bool {
	p := c.permsFor(id)
	if !p.Reports {
		return false
	}
	if p.Projects.Mode == ScopeAll {
		return true
	}
	machine, projectID, _, _, err := chats.ParseID(rep.ChatID)
	return err == nil && p.AllowsProject(machine, projectID)
}

// closed reports whether orchestrator id is closed.
func (c *Controller) closed(id string) bool {
	e, ok := c.entryOf(id)
	return ok && e.Closed
}
