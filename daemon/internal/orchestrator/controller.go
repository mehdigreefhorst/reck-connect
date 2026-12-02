// Package orchestrator owns the orchestrator chat: one Claude pane in a
// hidden project, with its own folder, its own credential and a fixed
// role. Every daemon has a controller; the pane starts only when a
// satellite opens the Orchestrate view against that daemon.
package orchestrator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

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
}

// Controller starts, finds and resets the orchestrator pane.
type Controller struct {
	cfg    Config
	folder string
	token  string
	mu     sync.Mutex // serialises Ensure and Reset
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
	if err := cfg.Manager.EnsureHiddenProject(ProjectID, "Orchestrator", folder, rolePrompt); err != nil {
		return nil, err
	}
	return &Controller{cfg: cfg, folder: folder, token: token}, nil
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

func (c *Controller) launchOptions() pty.CreatePaneOptions {
	return pty.CreatePaneOptions{
		ExtraArgs: []string{"--dangerously-skip-permissions", "--mcp-config", filepath.Join(c.folder, "mcp.json")},
		ExtraEnv:  []string{TokenEnv + "=" + c.token},
	}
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

// Ensure returns the orchestrator pane, starting it if needed: resuming
// the stored conversation when there is one, else a fresh one. Concurrent
// calls share one start.
func (c *Controller) Ensure(cols, rows int) (*pty.Pane, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok := c.Pane(); ok {
		return p, nil
	}
	c.removeDead()
	if err := writeFiles(c.folder, c.cfg.DaemonURL, c.cfg.HookCommand); err != nil {
		return nil, fmt.Errorf("orchestrator: write files: %w", err)
	}
	opts := c.launchOptions()
	if sid := c.lastSession(); sid != "" {
		resume := opts
		resume.ResumeSessionID = sid
		if p, err := c.cfg.Manager.CreatePaneWith(ProjectID, proto.PaneKindClaude, cols, rows, resume); err == nil {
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
	return p, nil
}

// Reset ends the current conversation: the pane is closed and the stored
// sessions are forgotten, so the next Ensure starts fresh. Transcripts on
// disk are left alone.
func (c *Controller) Reset() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range c.cfg.Manager.PanesInProject(ProjectID) {
		if err := c.cfg.Manager.DeletePane(ProjectID, p.ID); err != nil {
			return fmt.Errorf("orchestrator: close pane: %w", err)
		}
		p.WaitForExit(3 * time.Second)
	}
	store := c.cfg.Manager.Sessions()
	if store == nil {
		return nil
	}
	return store.RemoveAll(ProjectID)
}
