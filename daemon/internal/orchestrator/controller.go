// Package orchestrator owns the orchestrator chats: Claude panes in a
// hidden project that share one folder, one role and one set of tools,
// each with its own name, conversation and credential. Every daemon has a
// controller; the first orchestrator starts when a satellite opens the
// Orchestrate view against that daemon, and from then on the daemon keeps
// every orchestrator running (see Run).
package orchestrator

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/settingsdb"
	"github.com/rudie-verweij/reck-connect/proto"
)

// ProjectID is the hidden project the orchestrator panes live in.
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
	// DB, when set (the station), keeps the list of orchestrators and
	// their placed chats in reck.db; the files are imported once.
	DB *db.DB
	// Summaries, when set, gives the tools each chat's stored summaries.
	Summaries chats.SummarySource
	// ReportInbox, when set, takes each report for an orchestrator, by
	// that orchestrator's chat id: the inbox delivers it. Nil, or an
	// error, falls back to typing it in with the Reporter.
	ReportInbox func(orchestratorChatID string, rep proto.ChatReport) error
	// Inbox is the daemon's inbox store, for the orchestrators' inbox
	// tools; nil leaves them answering that there are no inboxes.
	Inbox *inbox.Store
}

// Controller starts, finds and resets the orchestrator panes and keeps
// the list of orchestrators.
type Controller struct {
	cfg    Config
	folder string // the panes' working folder
	state  string // credentials, the list and the views; see state.go
	peers  *Peers
	local  Backend
	front  frontState // see front.go
	mcp    http.Handler
	mu     sync.Mutex // serialises starts, restarts, resets, create and remove

	// store keeps the list and the placed chats: files, or reck.db.
	store stateStore
	// saveList writes the list of orchestrators; tests make it fail.
	saveList func(folder string, entries []entry) error

	regMu   sync.RWMutex
	entries []entry // the list, in order; the first orchestrator first
	// listHeld: the list file could not be read; the daemon does not
	// overwrite it on its own until the user saves a change.
	listHeld bool
	insts    map[string]*instance

	settingsMu sync.Mutex
	settings   Settings
	// settingsBlob is where the settings are kept (settings_store.go).
	settingsBlob settingsdb.Blob

	timingMu                   sync.Mutex
	earlyExit, backoffBase     time.Duration
	reportBatch, reportRecheck time.Duration
}

// New registers the hidden project and loads the orchestrators and their
// credentials. It starts no process.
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
	settingsBlob := pickSettingsBlob(cfg, folder)
	settings, err := LoadSettingsFrom(settingsBlob, folder)
	if err != nil {
		// A damaged settings file must not cost the user their
		// orchestrator; the defaults apply until settings are saved.
		slog.Warn("orchestrator: settings unreadable, using defaults", "err", err)
	}
	if err := cfg.Manager.EnsureHiddenProject(ProjectID, "Orchestrator", folder, settings.EffectivePrompt()); err != nil {
		return nil, err
	}
	state, err := prepareState(cfg.Root, folder)
	if err != nil {
		return nil, err
	}
	store := pickStateStore(cfg, state)
	entries, err := store.loadList()
	if err != nil {
		// The first orchestrator still runs, allowed nothing until its
		// permissions are saved; the file is left as it is.
		slog.Warn("orchestrator: list unreadable, starting the first only, with nothing allowed", "err", err)
	}
	c := &Controller{cfg: cfg, folder: folder, state: state, settings: settings, settingsBlob: settingsBlob, insts: map[string]*instance{},
		earlyExit: defaultEarlyExit, backoffBase: defaultBackoffBase, store: store,
		saveList: func(_ string, entries []entry) error { return store.saveList(entries) }}
	c.listHeld = err != nil
	c.peers = NewPeers(c.Snapshot)
	c.local = NewLocalBackend(cfg.Manager, localLister(cfg))
	for _, e := range entries {
		inst, err := c.newInstance(e.ID)
		if err != nil {
			if e.ID == FirstID {
				return nil, err
			}
			slog.Warn("orchestrator: skipped", "id", e.ID, "err", err)
			continue
		}
		c.insts[e.ID] = inst
		c.entries = append(c.entries, e)
	}
	c.mcp = newBearerMCPHandler(c.toolsForBearer)
	// Chats reattached after a restart get their token back (holder meta
	// names it by digest only).
	cfg.Manager.SetHolderEnvResolver(c.resolveHolderEnv)
	// Reports from the other machine arrive through its satellite.
	c.peers.OnReports(func(_ string, reports []proto.ChatReport) {
		for _, r := range reports {
			c.Report(r)
		}
	})
	if cfg.Inbox != nil {
		cfg.Inbox.SetStandIns(c.InboxStandIns)
	}
	return c, nil
}

// toolsForBearer is the tools of the orchestrator whose token the
// Authorization header carries, nil when it is none of theirs or that
// orchestrator is closed. Every token is compared, in constant time.
func (c *Controller) toolsForBearer(authorization string) http.Handler {
	c.regMu.RLock()
	defer c.regMu.RUnlock()
	var found *instance
	for _, inst := range c.insts {
		if inst.token != "" && subtle.ConstantTimeCompare([]byte(authorization), []byte("Bearer "+inst.token)) == 1 {
			found = inst
		}
	}
	if found == nil {
		return nil
	}
	for _, e := range c.entries {
		if e.ID == found.id && e.Closed {
			return nil
		}
	}
	return found.handler
}

// Report hands a chat's report to the orchestrator that started the
// turn. It is delivered in a batch, when that orchestrator's pane can
// take it. A report for an orchestrator on another machine, or one that
// no longer exists, is dropped: no other may read it.
func (c *Controller) Report(rep proto.ChatReport) {
	if rep.Outcome == requestOutcome {
		// A request relayed from the other machine: a request's rules. One
		// for the other machine's orchestrator is not ours.
		if _, ok := c.recipient(rep); !ok {
			slog.Info("orchestrator: a relayed request is for no orchestrator here (another machine's, or closed); dropped",
				"chat", rep.ChatID, "orchestrator", rep.Orchestrator)
			return
		}
		if _, err := c.Request(rep); err != nil {
			slog.Info("orchestrator: a relayed request was not delivered", "err", err, "chat", rep.ChatID)
		}
		return
	}
	id, ok := c.recipient(rep)
	if !ok {
		slog.Debug("orchestrator: report not for an orchestrator here, dropped",
			"orchestrator", rep.Orchestrator, "machine", rep.OrchestratorMachine)
		return
	}
	inst, ok := c.instance(id)
	if !ok {
		slog.Debug("orchestrator: report for an unknown orchestrator dropped", "orchestrator", id)
		return
	}
	if !c.keepReport(id, rep) {
		slog.Debug("orchestrator: report not allowed for this orchestrator, dropped", "orchestrator", id)
		return
	}
	if c.cfg.ReportInbox != nil {
		chatID := c.chatIDFor(id)
		if chatID == "" {
			return // it never ran: nobody is there to read it
		}
		err := c.cfg.ReportInbox(chatID, rep)
		if err == nil {
			return
		}
		slog.Warn("orchestrator: report into the inbox failed; typing it in", "err", err, "orchestrator", id)
	}
	inst.reporter.Add(rep)
}

// recipient is the id of this daemon's orchestrator a report is for.
// A report names the machine of the orchestrator that started the turn;
// only that machine's daemon delivers it. A report with no machine comes
// from a daemon older than that: it is the first orchestrator's only when
// the first was the last to send into that chat over the bridge (such a
// daemon reports every turn as the first's, whoever sent it). One for a
// closed orchestrator here is nobody's.
func (c *Controller) recipient(rep proto.ChatReport) (string, bool) {
	switch rep.OrchestratorMachine {
	case c.cfg.Machine:
		// A chat no orchestrator is attached to works on its own: its
		// reports and requests go to nobody (#363 round 2), not the first.
		if rep.Orchestrator == "" {
			return "", false
		}
		// A closed orchestrator's chats report to nobody until they are
		// attached again (#363, which replaced #283's fall back to the
		// first). A deleted one's are dropped too.
		if c.closed(rep.Orchestrator) {
			return "", false
		}
		return rep.Orchestrator, true
	case "":
		if sender, ok := c.peers.lastSender(rep.ChatID); ok && (sender == "" || sender == FirstID) {
			return FirstID, true
		}
	}
	return "", false
}

// SetReportTiming changes how long reports are batched and how often held
// ones are retried, for every orchestrator.
func (c *Controller) SetReportTiming(batch, recheck time.Duration) {
	c.timingMu.Lock()
	c.reportBatch, c.reportRecheck = batch, recheck
	c.timingMu.Unlock()
	for _, inst := range c.instances() {
		inst.reporter.SetTiming(batch, recheck)
	}
}

// MCPHandler serves the tools to the orchestrator panes. The token a
// request carries says which orchestrator is calling; it checks them
// itself.
func (c *Controller) MCPHandler() http.Handler { return c.mcp }

// Tools are the first orchestrator's abilities, wired to this daemon.
func (c *Controller) Tools() *Tools { return c.ToolsFor(FirstID) }

// ToolsFor are the abilities of orchestrator id, which act as it; nil
// for an unknown id.
func (c *Controller) ToolsFor(id string) *Tools {
	if inst, ok := c.instance(id); ok {
		return inst.tools
	}
	return nil
}

// remoteBackends lists the other machines reachable through a connected
// satellite, and those seen earlier that are not connected now.
func (c *Controller) remoteBackends() (live []Backend, missing []string) {
	connected := c.peers.Machines()
	for _, m := range connected {
		if m != c.cfg.Machine {
			live = append(live, NewPeerBackend(c.peers, m, c.cfg.Machine))
		}
	}
	for _, m := range c.peers.Known() {
		if m != c.cfg.Machine && !contains(connected, m) {
			missing = append(missing, m)
		}
	}
	return live, missing
}

// View is what the first orchestrator has placed in the Orchestrate view.
func (c *Controller) View() *View { return c.ViewFor(FirstID) }

// ViewFor is what orchestrator id has placed in its Orchestrate view; nil
// for an unknown id.
func (c *Controller) ViewFor(id string) *View {
	if inst, ok := c.instance(id); ok {
		return inst.view
	}
	return nil
}

// Peers are the satellites connected to the orchestrator channel.
func (c *Controller) Peers() *Peers { return c.peers }

// Snapshot is the current view message for satellites: every
// orchestrator's pane and view, and the first one's at the top level
// (what a satellite from before there could be more than one reads).
func (c *Controller) Snapshot() proto.OrchViewMessage {
	m := proto.OrchViewMessage{Type: "view", Machine: c.cfg.Machine, Stoplight: proto.StoplightGray, Placed: []string{}}
	for _, info := range c.List() {
		inst, ok := c.instance(info.ID)
		if !ok {
			continue
		}
		v := proto.OrchViewEntry{ID: info.ID, Name: info.Name, First: info.First, Closed: info.Closed, Hidden: info.Hidden, PaneID: info.PaneID,
			Stoplight: info.Stoplight, Placed: inst.view.Placed(), Show: inst.view.LastShow(),
			OwnChatsOnly: c.permsFor(info.ID).OwnChatsOnly(info.First)}
		m.Orchestrators = append(m.Orchestrators, v)
		if info.First {
			m.PaneID, m.Stoplight, m.Placed, m.Show = v.PaneID, v.Stoplight, v.Placed, v.Show
		}
	}
	return m
}

// stoplightRefresh is how often connected satellites are checked against
// the pane's stoplight, which has no change notification of its own.
const stoplightRefresh = time.Second

// Run keeps connected satellites current and every orchestrator running
// until ctx ends: it starts them at once and again whenever a process is
// gone (see Autostart; each one's start guard limits how often).
func (c *Controller) Run(ctx context.Context) {
	// Take back the chats that kept running in pane holders through a
	// restart before the first autostart, so an orchestrator whose holder
	// survived is not started a second time (resumed) next to it. A no-op
	// with the switch off, and once per daemon run (main calls it too).
	c.cfg.Manager.ReattachHolders()
	tick := time.NewTicker(stoplightRefresh)
	defer tick.Stop()
	lastErr := map[string]string{}
	keepRunning := func() {
		errs := c.autostartAll()
		for _, info := range c.List() {
			msg := ""
			if err := errs[info.ID]; err != nil && !errors.Is(err, ErrStartBackoff) {
				msg = err.Error()
			}
			if msg != "" && msg != lastErr[info.ID] {
				slog.Warn("orchestrator: start", "orchestrator", info.ID, "err", msg)
			}
			lastErr[info.ID] = msg
		}
		c.syncSessions()
	}
	keepRunning()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			keepRunning()
			if c.peers.Count() > 0 {
				c.peers.Broadcast()
			}
		}
	}
}

// Folder is the orchestrator's working directory.
func (c *Controller) Folder() string { return c.folder }

// Token is the credential the first orchestrator's pane presents to its
// tools.
func (c *Controller) Token() string { return c.TokenFor(FirstID) }

// TokenFor is orchestrator id's credential, "" for an unknown id.
func (c *Controller) TokenFor(id string) string {
	if inst, ok := c.instance(id); ok {
		return inst.token
	}
	return ""
}

// Pane returns the first orchestrator's pane if one exists and has not
// exited.
func (c *Controller) Pane() (*pty.Pane, bool) { return c.PaneFor(FirstID) }

// Settings are the launch settings every orchestrator shares.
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
	if err := c.checkRolePrompt(s.EffectivePrompt()); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSettings, err)
	}
	c.settingsMu.Lock()
	defer c.settingsMu.Unlock()
	s.LastAppExtras = c.settings.normalized().LastAppExtras
	// The prompt is applied first and put back if the save fails, so the
	// stored and the applied settings never differ.
	if err := c.cfg.Manager.EnsureHiddenProject(ProjectID, "Orchestrator", c.folder, s.EffectivePrompt()); err != nil {
		return fmt.Errorf("orchestrator: apply prompt: %w", err)
	}
	if err := SaveSettingsTo(c.settingsBlob, s); err != nil {
		if rerr := c.cfg.Manager.EnsureHiddenProject(ProjectID, "Orchestrator", c.folder, c.settings.EffectivePrompt()); rerr != nil {
			slog.Error("orchestrator: put back prompt after failed save", "err", rerr)
		}
		return fmt.Errorf("orchestrator: save settings: %w", err)
	}
	c.settings = s
	c.clearStartGuards()
	return nil
}

// ErrInvalidSettings marks settings refused by SetSettings.
var ErrInvalidSettings = errors.New("invalid orchestrator settings")

// launchOptions builds the pane's flags and environment. The fixed flags
// and the token come first and always. The user's flags (the app's extras
// for regular Claude panes, or the orchestrator's own, with orchestrator
// id's launch preferences applied) follow when useUserFlags is set,
// limited to the ones the orchestrator takes; each other token is left
// out on its own. Its extra instructions ride along with the shared role
// prompt. It also returns the user flags used.
func (c *Controller) launchOptions(id, token string, appExtras []string, useUserFlags bool) (pty.CreatePaneOptions, []string) {
	perms := c.permsFor(id)
	var user []string
	if useUserFlags {
		s := c.Settings()
		raw := appExtras
		if !s.UsePaneDefaults {
			raw = s.ExtraArgs
		}
		var dropped []string
		user, dropped = userLaunchArgs(applyLaunchPrefs(raw, perms.Launch), c.folder)
		if len(dropped) > 0 {
			slog.Warn("orchestrator: launch flags left out", "orchestrator", id, "flags", dropped)
		}
	}
	name := id
	if e, ok := c.entryOf(id); ok {
		name = e.Name
	}
	// The fixed flags and the token come first and always; DAEMON_TOKEN
	// never reaches the pane (the manager's env allow-list drops it).
	args := []string{"--dangerously-skip-permissions", "--mcp-config", filepath.Join(c.folder, "mcp.json")}
	return pty.CreatePaneOptions{
		ExtraArgs:      append(args, user...),
		ExtraEnv:       []string{TokenEnv + "=" + token},
		GlobalPreamble: ownPreamble(id, name, perms.ExtraInstructions),
		PinnedFlags:    pinnedLaunchFlags(perms.Launch, useUserFlags),
	}, user
}

// pinnedLaunchFlags are the flags a resumed conversation's own model and
// effort must not override (issue #233). Precedence: this orchestrator's
// own launch preference > the conversation's last model/effort > the
// shared launch flags. A start without the user's flags (they made Claude
// exit) pins both, so it runs on Claude's defaults alone.
func pinnedLaunchFlags(l proto.OrchestratorLaunchPrefs, useUserFlags bool) []string {
	if !useUserFlags {
		return []string{"--model", "--effort"}
	}
	var pinned []string
	if l.Model != "" {
		pinned = append(pinned, "--model")
	}
	if l.Effort != "" {
		pinned = append(pinned, "--effort")
	}
	return pinned
}

func localLister(cfg Config) *chats.Lister {
	l := chats.NewManagerLister(cfg.Manager, cfg.Machine)
	l.Summaries = cfg.Summaries
	return l
}

// ChatIDOf is orchestrator id's chat id, "" if it never ran (#339).
func (c *Controller) ChatIDOf(id string) string { return c.chatIDFor(id) }

// chatIDFor is orchestrator id's chat id: its running conversation, else
// its last one; "" if it never ran.
func (c *Controller) chatIDFor(id string) string {
	sid := c.lastSessionFor(id)
	if p, ok := c.PaneFor(id); ok {
		if cur, _ := p.CurrentSession(); cur != "" {
			sid = cur
		}
	}
	if sid == "" {
		return ""
	}
	return chats.MakeID(c.cfg.Machine, ProjectID, "", sid)
}
