// Package orchestrator owns the orchestrator chat: one Claude pane in a
// hidden project, with its own folder, its own credential and a fixed
// role. Every daemon has a controller; the pane starts only when a
// satellite opens the Orchestrate view against that daemon.
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// ProjectID is the hidden project the orchestrator pane lives in.
const ProjectID = "__reck_orchestrator__"

const folderName = ".orchestrator"

// Config is what a Controller needs from the daemon.
type Config struct {
	Manager *pty.Manager
	// Root is the directory the orchestrator's folder is created in.
	Root string
	// DaemonURL is how a pane on this machine reaches the daemon.
	DaemonURL string
	// HookCommand is the daemon executable that runs the pre-edit hook.
	// Empty means this process's own executable.
	HookCommand string
	// Machine is this daemon's machine id, as it appears in chat ids.
	Machine string
	// Summaries, when set, gives the tools each chat's stored summaries.
	Summaries chats.SummarySource
}

// Controller starts, finds and resets the orchestrator pane.
type Controller struct {
	cfg      Config
	folder   string
	token    string
	view     *View
	peers    *Peers
	tools    *Tools
	mcp      http.Handler
	reporter *Reporter
	mu       sync.Mutex // serialises Ensure, Reset and Restart

	settingsMu sync.Mutex
	settings   Settings
	starts     *startGuard
}

// New registers the hidden project and loads the credential. It starts no
// process.
func New(cfg Config) (*Controller, error) {
	if cfg.Manager == nil || cfg.Root == "" || cfg.DaemonURL == "" {
		return nil, errors.New("orchestrator: manager, root and daemon url are required")
	}
	if cfg.HookCommand == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("orchestrator: locate daemon executable: %w", err)
		}
		cfg.HookCommand = exe
	}
	folder := filepath.Join(cfg.Root, folderName)
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return nil, fmt.Errorf("orchestrator: create folder: %w", err)
	}
	token, err := loadOrCreateToken(folder)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: token: %w", err)
	}
	settings, err := LoadSettings(folder)
	if err != nil {
		// A damaged settings file must not cost the user their
		// orchestrator; the defaults apply until settings are saved.
		slog.Warn("orchestrator: settings unreadable, using defaults", "err", err)
	}
	if err := cfg.Manager.EnsureHiddenProject(ProjectID, "Orchestrator", folder, settings.EffectivePrompt()); err != nil {
		return nil, err
	}
	view, err := NewView(filepath.Join(folder, "view.json"))
	if err != nil {
		return nil, fmt.Errorf("orchestrator: view state: %w", err)
	}
	c := &Controller{cfg: cfg, folder: folder, token: token, view: view, settings: settings, starts: newStartGuard()}
	c.peers = NewPeers(c.Snapshot)
	view.OnChange(c.peers.Broadcast)
	c.tools = &Tools{
		Local:  NewLocalBackend(cfg.Manager, localLister(cfg)),
		View:   view,
		Remote: c.remoteBackends,
	}
	c.mcp = NewMCPHandler(c.tools, c.Token)
	c.reporter = NewReporter(ReporterConfig{
		Target: func() (ReportTarget, bool) {
			p, ok := c.Pane()
			if !ok {
				return nil, false
			}
			return p, true
		},
		Deliver: func(b []byte) error {
			p, ok := c.Pane()
			if !ok {
				return errors.New("no orchestrator pane")
			}
			return cfg.Manager.DeliverInput(p, b)
		},
		Now:       time.Now,
		AfterFunc: func(d time.Duration, fn func()) func() { t := time.AfterFunc(d, fn); return func() { t.Stop() } },
		Pause:     time.Sleep,
	})
	// Reports from the other machine arrive through its satellite.
	c.peers.OnReports(func(_ string, reports []proto.ChatReport) {
		for _, r := range reports {
			c.Report(r)
		}
	})
	return c, nil
}

// Report hands a chat's report to the orchestrator pane. It is delivered
// in a batch, when the pane can take it.
func (c *Controller) Report(rep proto.ChatReport) { c.reporter.Add(rep) }

// SetReportTiming changes how long reports are batched and how often held
// ones are retried.
func (c *Controller) SetReportTiming(batch, recheck time.Duration) {
	c.reporter.SetTiming(batch, recheck)
}

// MCPHandler serves the tools to the orchestrator pane. It checks the
// orchestrator token itself.
func (c *Controller) MCPHandler() http.Handler { return c.mcp }

// Tools are the orchestrator's abilities, wired to this daemon.
func (c *Controller) Tools() *Tools { return c.tools }

// remoteBackends lists the other machines reachable through a connected
// satellite, and those seen earlier that are not connected now.
func (c *Controller) remoteBackends() (live []Backend, missing []string) {
	connected := c.peers.Machines()
	for _, m := range connected {
		if m != c.cfg.Machine {
			live = append(live, NewPeerBackend(c.peers, m))
		}
	}
	for _, m := range c.peers.Known() {
		if m != c.cfg.Machine && !contains(connected, m) {
			missing = append(missing, m)
		}
	}
	return live, missing
}

// View is what the orchestrator has placed in the Orchestrate view.
func (c *Controller) View() *View { return c.view }

// Peers are the satellites connected to the orchestrator channel.
func (c *Controller) Peers() *Peers { return c.peers }

// Snapshot is the current view message for satellites.
func (c *Controller) Snapshot() proto.OrchViewMessage {
	m := proto.OrchViewMessage{
		Type:      "view",
		Machine:   c.cfg.Machine,
		Stoplight: proto.StoplightGray,
		Placed:    c.view.Placed(),
		Show:      c.view.LastShow(),
	}
	if p, ok := c.Pane(); ok {
		m.PaneID = p.ID
		m.Stoplight = p.Info().Stoplight
	}
	return m
}

// stoplightRefresh is how often connected satellites are checked against
// the pane's stoplight, which has no change notification of its own.
const stoplightRefresh = time.Second

// Run keeps connected satellites current until ctx ends.
func (c *Controller) Run(ctx context.Context) {
	tick := time.NewTicker(stoplightRefresh)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if c.peers.Count() > 0 {
				c.peers.Broadcast()
			}
		}
	}
}

// Folder is the orchestrator's working directory.
func (c *Controller) Folder() string { return c.folder }

// Token is the credential the orchestrator pane presents to its tools.
func (c *Controller) Token() string { return c.token }

// Pane returns the orchestrator pane if one exists and has not exited.
func (c *Controller) Pane() (*pty.Pane, bool) {
	for _, p := range c.cfg.Manager.PanesInProject(ProjectID) {
		if p.Kind == proto.PaneKindClaude && p.State() != proto.PaneStateExited {
			return p, true
		}
	}
	return nil, false
}

// Settings are the orchestrator's launch settings.
func (c *Controller) Settings() Settings {
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	return c.settings.normalized()
}

// SetSettings validates, stores and adopts new launch settings. They
// apply the next time the orchestrator starts.
func (c *Controller) SetSettings(s Settings) error {
	s = s.normalized()
	if err := s.Validate(c.folder); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	// The prompt is applied first and put back if the save fails, so the
	// stored and the applied settings never differ.
	if err := c.cfg.Manager.EnsureHiddenProject(ProjectID, "Orchestrator", c.folder, s.EffectivePrompt()); err != nil {
		return fmt.Errorf("orchestrator: apply prompt: %w", err)
	}
	if err := SaveSettings(c.folder, s); err != nil {
		if rerr := c.cfg.Manager.EnsureHiddenProject(ProjectID, "Orchestrator", c.folder, c.settings.EffectivePrompt()); rerr != nil {
			slog.Error("orchestrator: put back prompt after failed save", "err", rerr)
		}
		return fmt.Errorf("orchestrator: save settings: %w", err)
	}
	c.settings = s
	c.starts.clear()
	return nil
}

// ErrInvalidSettings marks settings refused by SetSettings.
var ErrInvalidSettings = errors.New("invalid orchestrator settings")

// launchOptions builds the pane's flags and environment. The fixed flags
// and the token come first and always. The user's flags (the app's extras
// for regular Claude panes, or the orchestrator's own) follow when
// useUserFlags is set, limited to the ones the orchestrator takes; each
// other token is left out on its own. It also returns the user flags used.
func (c *Controller) launchOptions(appExtras []string, useUserFlags bool) (pty.CreatePaneOptions, []string) {
	var user []string
	if useUserFlags {
		s := c.Settings()
		raw := appExtras
		if !s.UsePaneDefaults {
			raw = s.ExtraArgs
		}
		var dropped []string
		user, dropped = userLaunchArgs(raw, c.folder)
		if len(dropped) > 0 {
			slog.Warn("orchestrator: launch flags left out", "flags", dropped)
		}
	}
	args := []string{"--dangerously-skip-permissions", "--mcp-config", filepath.Join(c.folder, "mcp.json")}
	return pty.CreatePaneOptions{
		ExtraArgs: append(args, user...),
		ExtraEnv:  []string{TokenEnv + "=" + c.token},
	}, user
}

// lastSession is the conversation to continue: the most recently active
// stored session, or "" when there is none.
func (c *Controller) lastSession() string {
	store := c.cfg.Manager.Sessions()
	if store == nil {
		return ""
	}
	entries, err := store.List(ProjectID, sessions.ListOptions{})
	if err != nil || len(entries) == 0 {
		return ""
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].LastActiveAt.After(entries[j].LastActiveAt) })
	for _, e := range entries {
		if e.Kind == proto.PaneKindClaude && e.SessionID != "" {
			return e.SessionID
		}
	}
	return ""
}

// removeDead clears panes whose process has gone, so a new one can resume
// their session.
func (c *Controller) removeDead() {
	for _, p := range c.cfg.Manager.PanesInProject(ProjectID) {
		if p.State() == proto.PaneStateExited {
			_ = c.cfg.Manager.DeletePane(ProjectID, p.ID)
		}
	}
}

// Ensure returns the orchestrator pane, starting it if needed with no app
// extras. See EnsureWith.
func (c *Controller) Ensure(cols, rows int) (*pty.Pane, error) {
	return c.EnsureWith(cols, rows, nil)
}

// EnsureWith returns the orchestrator pane, starting it if needed:
// resuming the stored conversation when there is one, else a fresh one.
// appExtras are the flags the app launches regular Claude panes with;
// they are used when the settings say so. A pane already running is
// returned as it is. Concurrent calls share one start.
func (c *Controller) EnsureWith(cols, rows int, appExtras []string) (*pty.Pane, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	if p, ok := c.Pane(); ok {
		return p, nil
	}
	c.removeDead()
	useUserFlags, err := c.starts.admit(time.Now())
	if err != nil {
		return nil, err
	}
	if err := writeFiles(c.folder, c.cfg.DaemonURL, c.cfg.HookCommand); err != nil {
		return nil, fmt.Errorf("orchestrator: write files: %w", err)
	}
	opts, user := c.launchOptions(appExtras, useUserFlags)
	if sid := c.lastSession(); sid != "" {
		resume := opts
		resume.ResumeSessionID = sid
		if p, err := c.cfg.Manager.CreatePaneWith(ProjectID, proto.PaneKindClaude, cols, rows, resume); err == nil {
			c.starts.watch(p, user)
			return p, nil
		}
		// The stored conversation cannot be resumed (transcript gone,
		// index stale). Start a new one rather than leave the user with
		// no orchestrator.
	}
	p, err := c.cfg.Manager.CreatePaneWith(ProjectID, proto.PaneKindClaude, cols, rows, opts)
	if err != nil {
		return nil, fmt.Errorf("orchestrator: start pane: %w", err)
	}
	c.starts.watch(p, user)
	return p, nil
}

// Restart closes the orchestrator pane and keeps its conversation, so the
// next Ensure resumes it with the current settings.
func (c *Controller) Restart() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	c.starts.clear()
	return c.closePanes()
}

func (c *Controller) closePanes() error {
	for _, p := range c.cfg.Manager.PanesInProject(ProjectID) {
		if err := c.cfg.Manager.DeletePane(ProjectID, p.ID); err != nil {
			return fmt.Errorf("orchestrator: close pane: %w", err)
		}
		p.WaitForExit(3 * time.Second)
	}
	return nil
}

// Reset ends the current conversation: the pane is closed and the stored
// sessions are forgotten, so the next Ensure starts fresh. Transcripts on
// disk are left alone.
func (c *Controller) Reset() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.peers.Broadcast()
	c.starts.clear()
	if err := c.closePanes(); err != nil {
		return err
	}
	store := c.cfg.Manager.Sessions()
	if store == nil {
		return nil
	}
	return store.RemoveAll(ProjectID)
}

func localLister(cfg Config) *chats.Lister {
	l := chats.NewManagerLister(cfg.Manager, cfg.Machine)
	l.Summaries = cfg.Summaries
	return l
}
