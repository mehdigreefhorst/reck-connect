package orchestrator

// The list of orchestrators: add, rename, remove, and which pane and
// conversation is whose.

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Info describes one orchestrator.
type Info struct {
	ID   string
	Name string
	// First is the orchestrator every daemon has; it cannot be removed.
	First bool
	// Closed: the user closed it; it is not started until reopened.
	Closed bool
	// Hidden: its tab is hidden; it keeps running.
	Hidden         bool
	PaneID         string // "" while it has no running pane
	Stoplight      proto.Stoplight
	LastStartError string
}

func (c *Controller) instance(id string) (*instance, bool) {
	c.regMu.RLock()
	defer c.regMu.RUnlock()
	inst, ok := c.insts[id]
	return inst, ok
}

func (c *Controller) instances() []*instance {
	c.regMu.RLock()
	defer c.regMu.RUnlock()
	out := make([]*instance, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, c.insts[e.ID])
	}
	return out
}

func (c *Controller) entryOf(id string) (entry, bool) {
	c.regMu.RLock()
	defer c.regMu.RUnlock()
	for _, e := range c.entries {
		if e.ID == id {
			return e, true
		}
	}
	return entry{}, false
}

// updateEntry stores fn's version of orchestrator id's entry.
func (c *Controller) updateEntry(id string, fn func(entry) entry) error {
	c.regMu.Lock()
	defer c.regMu.Unlock()
	next, found := withEntry(c.entries, id, fn)
	if !found {
		return ErrUnknownOrchestrator
	}
	if err := c.storeList(next); err != nil {
		return fmt.Errorf("orchestrator: save list: %w", err)
	}
	c.entries = next
	return nil
}

// List is every orchestrator, the first one first.
func (c *Controller) List() []Info {
	c.regMu.RLock()
	entries := append([]entry(nil), c.entries...)
	c.regMu.RUnlock()
	out := make([]Info, 0, len(entries))
	for _, e := range entries {
		info := Info{ID: e.ID, Name: e.Name, First: e.ID == FirstID, Closed: e.Closed, Hidden: e.Hidden, Stoplight: proto.StoplightGray,
			LastStartError: c.lastStartErrorOf(e.ID)}
		if p, ok := c.PaneFor(e.ID); ok {
			info.PaneID, info.Stoplight = p.ID, p.Info().Stoplight
		}
		out = append(out, info)
	}
	return out
}

func (c *Controller) info(id string) (Info, bool) {
	for _, i := range c.List() {
		if i.ID == id {
			return i, true
		}
	}
	return Info{}, false
}

// Create adds an orchestrator under name. It shares the folder, prompt,
// notes and tools, and has its own credential, view and conversation.
// The daemon starts it on its next round (see Run), or the app does when
// it opens it.
func (c *Controller) Create(name string) (Info, error) {
	name, err := cleanName(name)
	if err != nil {
		return Info{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	// From now on each orchestrator's conversation is named in the list,
	// so the first never takes over another's.
	if err := c.adoptFirst(); err != nil {
		return Info{}, err
	}
	id, err := newExtraID()
	for err == nil {
		if _, taken := c.instance(id); !taken {
			break
		}
		id, err = newExtraID()
	}
	if err != nil {
		return Info{}, err
	}
	inst, err := c.newInstance(id)
	if err != nil {
		return Info{}, err
	}
	c.regMu.Lock()
	next := append(append([]entry(nil), c.entries...), entry{ID: id, Name: name, Adopted: true})
	if err := c.storeList(next); err != nil {
		c.regMu.Unlock()
		_ = c.forget(id)
		return Info{}, fmt.Errorf("orchestrator: save list: %w", err)
	}
	c.entries = next
	c.insts[id] = inst
	c.regMu.Unlock()
	info, _ := c.info(id)
	return info, nil
}

// adoptFirst names the first orchestrator's conversation in the list if
// it is not yet: the one it is running, or the one it would resume. Until
// that is saved, the first may take any orchestrator pane for its own, so
// no other orchestrator may be made.
func (c *Controller) adoptFirst() error {
	e, ok := c.entryOf(FirstID)
	if !ok || e.Adopted {
		return nil
	}
	sid := c.lastSessionFor(FirstID)
	if p, ok := c.PaneFor(FirstID); ok {
		sid, _ = p.CurrentSession()
	}
	if err := c.updateEntry(FirstID, func(e entry) entry { e.SessionID, e.Adopted = sid, true; return e }); err != nil {
		return fmt.Errorf("orchestrator: record the first orchestrator's conversation: %w", err)
	}
	return nil
}

// Rename gives orchestrator id a new name.
func (c *Controller) Rename(id, name string) error {
	name, err := cleanName(name)
	if err != nil {
		return err
	}
	if err := c.updateEntry(id, func(e entry) entry { e.Name = name; return e }); err != nil {
		return err
	}
	c.peers.Broadcast()
	return nil
}

// Remove takes orchestrator id off the list: its credential stops working
// at once, its pane is closed (its conversation stays on disk) and it is
// not started again. The first orchestrator cannot be removed.
func (c *Controller) Remove(id string) error {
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
	pane, running := c.PaneFor(id)
	gone := c.leavingOf(id)
	c.regMu.Lock()
	next := withoutEntry(c.entries, id)
	if err := c.storeList(next); err != nil {
		c.regMu.Unlock()
		return fmt.Errorf("orchestrator: save list: %w", err)
	}
	c.entries = next
	delete(c.insts, id)
	c.regMu.Unlock()
	c.showFirstIfNoneVisible(gone)
	inst.starts.clear()
	if running {
		if err := c.closePane(pane); err != nil {
			slog.Warn("orchestrator: close a removed orchestrator", "orchestrator", id, "err", err)
		}
	}
	if err := c.forget(id); err != nil {
		slog.Warn("orchestrator: remove a removed orchestrator's files", "orchestrator", id, "err", err)
	}
	return nil
}

// PaneFor returns orchestrator id's pane if it has one that has not
// exited: the one last started for it, else the running pane of its
// conversation. The first orchestrator of a folder from before the list
// existed takes any running pane, as it always did.
func (c *Controller) PaneFor(id string) (*pty.Pane, bool) {
	c.regMu.Lock()
	defer c.regMu.Unlock()
	inst, ok := c.insts[id]
	if !ok {
		return nil, false
	}
	if p, ok := c.livePane(inst.paneID); ok {
		return p, true
	}
	inst.paneID = ""
	var mine entry
	others := map[string]bool{}
	for _, e := range c.entries {
		if e.ID == id {
			mine = e
		} else if e.SessionID != "" {
			others[e.SessionID] = true
		}
	}
	taken := map[string]bool{}
	for oid, o := range c.insts {
		if oid != id && o.paneID != "" {
			taken[o.paneID] = true
		}
	}
	for _, p := range c.cfg.Manager.PanesInProject(ProjectID) {
		if p.Kind != proto.PaneKindClaude || p.State() == proto.PaneStateExited || taken[p.ID] {
			continue
		}
		sid, _ := p.CurrentSession()
		if (mine.SessionID != "" && sid == mine.SessionID) || (!mine.Adopted && !others[sid]) {
			inst.paneID = p.ID
			return p, true
		}
	}
	return nil, false
}

// lastSessionFor is the conversation orchestrator id continues, "" for a
// new one. Unadopted (the first, from before the list), it is the
// folder's most recently active conversation.
func (c *Controller) lastSessionFor(id string) string {
	e, ok := c.entryOf(id)
	store := c.cfg.Manager.Sessions()
	if !ok || store == nil {
		return ""
	}
	if e.SessionID != "" {
		if got, found, err := store.Get(ProjectID, e.SessionID); err == nil && found && got.Kind == proto.PaneKindClaude {
			return e.SessionID
		}
		return ""
	}
	if e.Adopted {
		return ""
	}
	return legacyLastSession(store, c.otherSessions(id))
}

func (c *Controller) otherSessions(id string) map[string]bool {
	c.regMu.RLock()
	defer c.regMu.RUnlock()
	out := map[string]bool{}
	for _, e := range c.entries {
		if e.ID != id && e.SessionID != "" {
			out[e.SessionID] = true
		}
	}
	return out
}

// recordSession notes the conversation orchestrator id is in.
func (c *Controller) recordSession(id, sid string) {
	e, ok := c.entryOf(id)
	if !ok || sid == "" || (e.Adopted && e.SessionID == sid) {
		return
	}
	if err := c.noteEntry(id, func(e entry) entry { e.SessionID, e.Adopted = sid, true; return e }); err != nil {
		slog.Warn("orchestrator: record conversation", "orchestrator", id, "err", err)
	}
}

// syncSessions follows each running orchestrator into a conversation it
// switched to (/clear, /resume), so it resumes that one next time.
func (c *Controller) syncSessions() {
	for _, info := range c.List() {
		if p, ok := c.PaneFor(info.ID); ok {
			sid, _ := p.CurrentSession()
			c.recordSession(info.ID, sid)
		}
	}
}

func (c *Controller) closePane(p *pty.Pane) error {
	if err := c.cfg.Manager.DeletePane(ProjectID, p.ID); err != nil {
		return fmt.Errorf("orchestrator: close pane: %w", err)
	}
	p.WaitForExit(3 * time.Second)
	return nil
}
