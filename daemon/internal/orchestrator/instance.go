package orchestrator

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"net/http"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// instance is one orchestrator at run time: its credential, its view, its
// tools (which act as it) and the reporter that types its reports.
// Everything else (folder, prompt, notes, flags) is shared.
type instance struct {
	id       string
	token    string
	view     *View
	tools    *Tools
	handler  http.Handler // its tools, served over MCP
	reporter *Reporter
	starts   *startGuard
	// paneID is the pane last started or found for it; guarded by
	// Controller.regMu.
	paneID string
	// resetFrom is the session a Reset ended, announced as a session
	// switch at the next fresh start so the chat's inbox follows its tab.
	// Guarded by Controller.mu.
	// ponytail: in memory, so a daemon restart between Reset and the next
	// start loses the move; persist it in the entry if that bites.
	resetFrom string
}

// newInstance loads (or creates) the orchestrator's token and view and
// wires its tools and reporter.
func (c *Controller) newInstance(id string) (*instance, error) {
	token, err := loadOrCreateToken(c.state, tokenFile(id))
	if err != nil {
		return nil, fmt.Errorf("orchestrator %s: token: %w", id, err)
	}
	view, err := c.store.newView(id)
	if err != nil {
		return nil, fmt.Errorf("orchestrator %s: view state: %w", id, err)
	}
	view.OnChange(c.peers.Broadcast)
	inst := &instance{id: id, token: token, view: view, starts: c.newStartGuard()}
	inst.tools = &Tools{Local: c.local, View: view, Remote: c.remoteBackends, Orchestrator: id,
		Perms: func() Permissions { return c.permsFor(id) },
		Inbox: c.cfg.Inbox, Self: func() string { return c.chatIDFor(id) }, Orchestrators: c,
		ChatStart: func() *proto.ChatStartSettings { return c.Settings().ChatStart }}
	inst.handler = newToolsHandler(inst.tools)
	inst.reporter = NewReporter(ReporterConfig{
		// Its permissions may change while a report waits.
		Keep: func(rep proto.ChatReport) bool { return c.keepReport(id, rep) },
		Target: func() (ReportTarget, bool) {
			p, ok := c.PaneFor(id)
			if !ok {
				return nil, false
			}
			return chats.NewPaneTypist(c.cfg.Manager, p), true
		},
		// Wakes this orchestrator's own pane, never another's.
		Wake: func() {
			if p, ok := c.PaneFor(id); ok {
				if err := c.cfg.Manager.WakePane(p.ID); err != nil {
					slog.Warn("orchestrator: waking for a report failed", "id", id, "pane", p.ID, "err", err)
				}
			}
		},
		Now:       time.Now,
		AfterFunc: func(d time.Duration, fn func()) func() { t := time.AfterFunc(d, fn); return func() { t.Stop() } },
		Pause:     time.Sleep,
		Batch:     c.reportBatch,
		Recheck:   c.reportRecheck,
	})
	return inst, nil
}

// forget removes the orchestrator's own files: its credential (so the
// token stops working at once) and its placed chats. Never the first's.
func (c *Controller) forget(id string) error {
	if id == FirstID {
		return ErrFirstOrchestrator
	}
	// The list's end first: a token left behind costs nothing once the
	// orchestrator is gone, the other way round it would come back.
	if err := c.store.forgetView(id); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(c.state, tokenFile(id))); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// livePane is the pane with id if it is a running orchestrator pane.
func (c *Controller) livePane(paneID string) (*pty.Pane, bool) {
	if paneID == "" {
		return nil, false
	}
	p, ok := c.cfg.Manager.PaneByID(paneID)
	if !ok || p.ProjectID != ProjectID || p.State() == proto.PaneStateExited {
		return nil, false
	}
	return p, true
}
