// Package pty manages the per-pane PTY lifecycle and byte streaming.
package pty

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
	"github.com/rudie-verweij/reck-connect/daemon/internal/macclipboard"
	"github.com/rudie-verweij/reck-connect/proto"
)

// PaneLauncher is the subset of *launcher.Launcher the pane spawn path uses.
// Defined as an interface so tests can stub it without dragging in the cgo
// helper-process spawn machinery. Production wiring happens in
// cmd/reck-stationd/main.go via SetPaneLauncher.
type PaneLauncher interface {
	SpawnPane(req launcher.SpawnRequest) (*launcher.PaneHandle, error)
}

var paneLauncher PaneLauncher

// ErrPaneNotStarted is returned by pane methods that need a live PTY
// (Write, Resize) when called against a pane that has been constructed
// and registered in Manager.byID but whose child has not been started
// yet. Agent hooks can fire the instant the child execs, so the pane is
// published before Start; see New for why.
var ErrPaneNotStarted = errors.New("pane not started")

// SetPaneLauncher swaps in a PaneLauncher so future Spawn calls route the
// child fork+exec through the reck-pane-launcher helper. Pre-issue-#225
// behaviour (direct exec.Command + pty.StartWithSize from inside the daemon
// process) is restored by passing nil. Tests do not call this and so always
// use the direct path.
func SetPaneLauncher(l PaneLauncher) { paneLauncher = l }

// osc777Re matches Claude Code's "needs approval" notification.
// We deliberately anchor only on the 777;notify;Claude Code; prefix so the
// regex survives Anthropic tweaking the user-visible message.
var osc777Re = regexp.MustCompile(`\x1b\]777;notify;Claude Code;[^\x07]*\x07`)

// Pane is one live PTY session.
type Pane struct {
	// awakeMu orders the writes of the session's Awake flag: the
	// "asleep" write after a hibernation and the "awake" write of a wake.
	awakeMu sync.Mutex

	ID        string
	ProjectID string
	Kind      proto.PaneKind
	Cwd       string
	Cmd       *exec.Cmd
	Tty       *os.File // master side of the PTY
	CreatedAt time.Time
	// Claude-only: the UUID we passed to claude via --session-id (fresh)
	// or --resume (resumed), and the human-readable label passed via
	// --name. Empty for shell panes. Wired into the session index so a
	// daemon restart / pane close doesn't sever the user from the
	// conversation on disk.
	//
	// These start as the launch values and follow in-pane session switches
	// (`/resume`, `/clear`; see session_switch.go). After the pane is
	// published, read them through CurrentSession and write them through
	// setSession — both guarded by sessMu.
	SessionID   string
	SessionName string
	sessMu      sync.RWMutex
	// Shell-only: the stable slot id this pane belongs to (an earlier release
	// Scope B). Generated once on fresh create, preserved across respawn
	// under the same SlotID via RestoreSlotID. Empty for Claude panes.
	SlotID string

	mu       sync.Mutex
	state    proto.PaneState
	exitCode *int
	cols     int
	rows     int

	// subscribers: WS connections receiving output
	subs      map[int]*Subscriber
	nextSubID int

	// ring buffer of recent output for replay-on-connect
	replay *replayBuffer

	// stoplight state, updated by stoplight pkg via SetStoplight.
	// This is the *raw* (agent-/byte-flow-driven) value. The
	// effective stoplight surfaced to Info / Subscribe / subscriber
	// fan-out is computed via `effectiveStoplightLocked` which ORs
	// in the `cwdAvailable` signal the mount probe drives. Keeping
	// raw + cwd-overlay as separate fields means the stoplight
	// runner can keep computing the underlying agent state every
	// tick without the probe's "red because cwd gone" ever being
	// clobbered — when cwd recovers, the raw value is still there
	// to fall back on.
	stoplight proto.Stoplight
	// cwdAvailable is false iff the mount probe's most recent
	// os.Stat of `Cwd` failed. Default true. When false, the
	// effective stoplight is forced to red regardless of the agent
	// layer. Phase 10a (hybrid mode plan rev 3.1): closes the
	// silent-mount-loss observability gap.
	cwdAvailable      bool
	lastOutputAt      time.Time
	awaitingApproval  bool
	onStoplightChange func(proto.Stoplight)

	// agent-hook-driven state (for PaneKindClaude and future hooked agents).
	// Updated via RecordEvent when a lifecycle hook forwards an event.
	agentState proto.AgentState
	// stateAtMs is when the newest event that set agentState happened
	// (unix ms; 0 none). A replayed event older than it is stale.
	stateAtMs int64
	// agentReady: the current process has reported session_start. See
	// ReadyForInput.
	agentReady bool
	eventLog   *events.Log

	// onExit callbacks fire exactly once when the child exits. Wired by
	// the session index to Touch last_active_at on unexpected death.
	onExit []func(paneID string)

	// cleanupFuncs fire exactly once when the pane is torn down —
	// whichever comes first: the child exits (waitLoop), or DeletePane
	// kills + unregisters it. Used by features that stash per-pane
	// state outside the pane struct (e.g. the image-paste upload
	// tmpdir at `$TMPDIR/reck-pane-<id>/`) and need a hook to remove
	// it when the pane goes away. Callbacks run in registration order,
	// errors are swallowed — cleanup is best-effort.
	//
	// Not merged with onExit because these run on both orderly close
	// and kill paths; onExit is scoped to "child actually exited" for
	// the session index's last_active_at logic.
	cleanupFuncs []func()
	cleanupDone  bool

	// uploadsCtx is cancelled by runCleanup before cleanup callbacks
	// fire. Upload handlers chain this with r.Context() so an in-flight
	// io.Copy aborts on pane-kill — otherwise the tmpdir rm-rf cleanup
	// would race against bytes still being written into the dir.
	// http.Request.Context only fires on client-disconnect or server
	// shutdown, not on pane-local teardown, so the pane owns its own.
	uploadsCtx    context.Context
	uploadsCancel context.CancelFunc

	// exited is closed by waitLoop once Cmd.Wait returns and the pane's
	// exit-code/state fields are populated. Used by WaitForExit to let
	// callers (notably RemoveProject during teardown) block on child
	// reaping with a bounded timeout before deleting the project dir.
	// Not nil once Spawn returns.
	exited chan struct{}

	// HookSecret is the per-pane 32-byte HMAC secret (hex-encoded)
	// the lifecycle-hook shim uses to sign agent-event POSTs. Audit
	// fix F4 : replaces the old "any loopback caller can post
	// to /panes/:id/agent-event" exemption with a per-pane HMAC. The
	// secret is generated on Spawn and injected into the child via
	// RECK_HOOK_SECRET so only the pane's own children can sign
	// events for it. Never logged. Never echoed back over any HTTP
	// or WS surface — it leaves the daemon exactly once, into the
	// pane child's environment.
	HookSecret string

	// launcherHandle is non-nil when the pane was spawned via the
	// reck-pane-launcher helper (production path post issue #225).
	// Holds the per-pane control conn + ExitCh so the wait/kill paths
	// can coordinate with the helper. Nil for direct-spawn panes (tests
	// and the legacy path).
	launcherHandle *launcher.PaneHandle

	// backend is the running child's process and terminal (backend.go):
	// the daemon-held pty (direct or launcher) or a pane holder. Set by
	// Start, cleared on hibernation; nil before the first Start.
	backend paneBackend

	// Hibernation (see hibernate.go). hibernating is set by Hibernate
	// while the child is being stopped, so finalizeExit parks the pane
	// in PaneStateHibernated instead of tearing it down. readDone is
	// closed when the current child's readLoop returns. lastInputAt and
	// startedAt feed the idle policy; launchEnv is the extraEnv the pane
	// was last started with, reused when it is woken.
	hibernating bool
	// quietSleep: the next sleep is a holder upgrade (woken at once), so
	// it leaves no "Sleeping…" line in the output (holder_upgrade.go).
	quietSleep bool
	// upgradeWake: the wake under way is a holder upgrade's or a model
	// change's; if it fails the chat is kept asleep, not ended
	// (holder_upgrade.go), with this as the reason. "" for other wakes.
	upgradeWake proto.SleepReason
	// firstPromptAt is this run's first prompt (UserPromptSubmit), zero
	// before one; it ends the holder upgrade's helper window.
	firstPromptAt time.Time
	readDone      chan struct{}
	lastInputAt   time.Time
	// unsubmitted: text typed since the last submit; see UnsubmittedInputAt.
	unsubmitted   bool
	inPaste       bool
	unsubmittedAt time.Time
	// draftAt: when the unsent message was last typed at; zero: none. See
	// hasDraft.
	draftAt time.Time
	// turn: who submitted the last prompt; see turn_origin.go.
	turn      turnOriginState
	typed     []typedSend // Reck's sends, for its prompt hooks (typed.go); guarded by mu
	startedAt time.Time
	launchEnv []string
	// earlyRetry is the one-shot resume fallback (resume_fallback.go).
	earlyRetry *earlyExitRetry
	fellBack   bool // the latest resume used it
	// modelFallback, during a model change, is how the chat started before
	// it (chat_model.go): what to fall back to instead of the launch flags.
	modelFallback []string
	// retrying is set while finalizeExit hands the pane to a fallback
	// start; retryCancelled records a Kill that landed meanwhile.
	retrying       bool
	retryCancelled bool
	// retryHook, test-only, is called at stages of a fallback retry.
	retryHook func(stage string)

	// wake holds input queued while a hibernated pane is being woken.
	// Owned by the Manager (manager_hibernate.go), guarded by mu.
	wake wakeState
	// inputMu serialises writers that paste and submit (see InputLock).
	inputMu sync.Mutex

	// Open prompts and the open question (question.go), under mu.
	prompts         []openPrompt
	askPre          map[string]string
	questionTouched bool
	lastUserKey     time.Time
	outcome         *QuestionOutcome
	// metaMu serialises holder meta pushes (pushHolderMeta).
	metaMu sync.Mutex
	// metaTooLargeWarned: the meta-too-large warning was logged (once per
	// pane).
	metaTooLargeWarned atomic.Bool
	// lastEventMs is when the newest hook event applied to the pane
	// happened (unix ms), carried in the holder meta (holder_spool.go).
	lastEventMs atomic.Int64
	// metaPushPending: a debounced meta push for a newer last-event time
	// is scheduled; spoolDraining: a drain after a live event runs.
	metaPushPending atomic.Bool
	spoolDraining   atomic.Bool

	// scroll keeps the pane's output on disk for a pane that resumes this
	// one (scrollback.go); nil when the manager keeps none. Set before the
	// pane starts, never changed after.
	scroll *paneScrollback
	// continueOffered: the pane resumed a chat that was cut off mid-turn
	// and offers a one-click Continue (continue.go). Under mu.
	continueOffered bool
	// userTypedAt: when the user last typed into the pane (IsUserInput),
	// so a failed Continue is not offered again after it. Under mu.
	userTypedAt time.Time
}

// Subscriber is a single WS connection listening to this pane.
type Subscriber struct {
	ID     int
	Output chan<- []byte
	Status chan<- proto.Stoplight
	Exit   chan<- int
	Err    chan<- string
}

func newPaneID() string {
	var b [6]byte
	rand.Read(b[:])
	return "p_" + hex.EncodeToString(b[:])
}

// newHookSecret returns a freshly-generated per-pane HMAC secret,
// 32 random bytes hex-encoded (64 chars). Audit fix F4 : the
// shim uses this to sign agent-event POSTs so a non-pane local
// process can't forge stoplight transitions. We pull from
// crypto/rand and surface the read error as a panic — the daemon
// has no meaningful recovery if the kernel CSPRNG is unavailable,
// and continuing with a zero-byte secret would silently degrade
// every spawn to "any local process can sign for this pane".
func newHookSecret() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("pty: rand.Read for hook secret failed: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// envAllowlist is the set of environment variables the daemon will
// forward into pane child processes. Everything else the daemon inherits
// — in particular DAEMON_TOKEN, ANTHROPIC_API_KEY, AWS credentials, and
// anything a launchd plist may have stashed — is dropped at spawn so a
// pane child (Claude, a shell the user is typing into, or an npm script)
// cannot read it.
//
// Added entries should be values the child *needs* to function:
//   - PATH, HOME, USER, SHELL, LANG/LC_*, TZ: baseline for any binary
//   - XDG_*: some CLIs respect these for config/cache paths
//   - LOGNAME: macOS login shells dereference it in rc files
//   - DISPLAY, SSH_*: only present in interactive-ssh contexts; harmless
//   - TMPDIR: macOS-specific, required for some Go/rust tooling
//
// Anything Reck-specific (RECK_PANE_ID, RECK_PROJECT_ID, RECK_DAEMON_URL,
// RECK_HOOK_SECRET) is injected by Start explicitly — do NOT rely on the
// daemon's own env to carry them, because a future daemon refactor may
// set them only on the child via extraEnv.
var envAllowlist = map[string]bool{
	"PATH":            true,
	"HOME":            true,
	"USER":            true,
	"LOGNAME":         true,
	"SHELL":           true,
	"LANG":            true,
	"LC_ALL":          true,
	"LC_CTYPE":        true,
	"TZ":              true,
	"TMPDIR":          true,
	"DISPLAY":         true,
	"XDG_CONFIG_HOME": true,
	"XDG_CACHE_HOME":  true,
	"XDG_DATA_HOME":   true,
	"XDG_STATE_HOME":  true,
	"XDG_RUNTIME_DIR": true,
	"SSH_AUTH_SOCK":   true,
	"SSH_AGENT_PID":   true,
	"COLORTERM":       true,
	// Reck's own injected env. RECK_DAEMON_URL is set by cmd/reck-stationd
	// once the listener binds so pane children + hook shims know where
	// to POST lifecycle events.
	"RECK_DAEMON_URL": true,
}

// envAllowlistPrefixes is a set of env-var prefixes that are also
// forwarded.
//   - LC_*: locale vars are an open-ended family.
//   - CLAUDE_CODE_*: user-intended Claude Code configuration (experimental
//     feature flags, non-secret runtime options). Prefix-allowlisting this
//     family means the daemon doesn't need a code change every time
//     Anthropic ships a new CLAUDE_CODE_* toggle. Auth material uses
//     ANTHROPIC_*, AWS_*, CLAUDE_API_*, etc., which are deliberately NOT
//     in this prefix set and never will be.
var envAllowlistPrefixes = []string{"LC_", "CLAUDE_CODE_"}

// envDenylist names variables that match an allowlisted prefix but are
// auth material and must never reach a pane.
//
// CLAUDE_CODE_OAUTH_TOKEN is the one-year token `claude setup-token`
// mints. It sits under the CLAUDE_CODE_ prefix, so without this entry a
// station operator who exports it (shell profile, `launchctl setenv`,
// the plist) silently hands every pane a credential that outranks the
// stored claude.ai login. Claude Code then runs the pane in "bare"
// credential mode: it never reads or refreshes the keychain login, so
// that login expires unnoticed, and Remote Control — which needs the
// stored login, not the token — fails with "login expired, run /login".
// Observed on a macOS station 2026-09-12/13: every pane answered prompts
// fine while /remote-control kept demanding a fresh login.
var envDenylist = map[string]bool{
	"CLAUDE_CODE_OAUTH_TOKEN": true,
}

// paneBaseEnv returns the daemon's env filtered through envAllowlist.
// Used by Spawn to construct the child environment from a known-safe
// subset rather than inheriting the daemon's own secrets.
func paneBaseEnv() []string {
	out := make([]string, 0, len(envAllowlist))
	for _, kv := range os.Environ() {
		eq := 0
		for i := 0; i < len(kv); i++ {
			if kv[i] == '=' {
				eq = i
				break
			}
		}
		if eq == 0 {
			continue
		}
		k := kv[:eq]
		if envDenylist[k] {
			continue
		}
		if envAllowlist[k] {
			out = append(out, kv)
			continue
		}
		for _, p := range envAllowlistPrefixes {
			if len(k) >= len(p) && k[:len(p)] == p {
				out = append(out, kv)
				break
			}
		}
	}
	return out
}

// New allocates a pane without starting its child. The pane's ID and
// hook secret are generated here so they can be exposed to the child via
// RECK_PANE_ID / RECK_HOOK_SECRET once Start runs — this is what agent
// lifecycle hooks read to correlate their events back to the right pane
// when POSTing to the daemon.
//
// Splitting allocation from exec lets the caller register the pane in
// Manager.byID *before* the child exists. Some agents (Codex) fire their
// first lifecycle hook almost immediately after exec, and a hook that
// arrives before the pane is discoverable is lost — the daemon answers
// 404 and whatever the payload carried (for Codex, the thread UUID) never
// lands. Registering first closes that window.
//
// Every channel, map and buffer is initialized here, so RecordEvent,
// HookSecret, ProjectID and Kind are all usable on the returned pane.
// Callers that need a stable identity in the session index (shell and
// codex panes) should set SlotID before publishing the pane.
//
// IsStarted reports false until Start succeeds.
func New(projectID string, kind proto.PaneKind) *Pane {
	uploadsCtx, uploadsCancel := context.WithCancel(context.Background())
	return &Pane{
		ID:            newPaneID(),
		ProjectID:     projectID,
		Kind:          kind,
		state:         proto.PaneStateRunning,
		subs:          make(map[int]*Subscriber),
		replay:        newReplayBuffer(64 * 1024),
		stoplight:     proto.StoplightGray,
		cwdAvailable:  true,
		lastOutputAt:  time.Now(),
		eventLog:      events.NewLog(256),
		exited:        make(chan struct{}),
		uploadsCtx:    uploadsCtx,
		uploadsCancel: uploadsCancel,
		HookSecret:    newHookSecret(),
	}
}

// Start execs the pane's PTY child, wiring Cmd/Tty (or launcherHandle)
// and starting readLoop + waitLoop. Single-shot: returns an error if the
// pane has already been started. On exec failure the pane's uploadsCtx is
// cancelled, leaving the pane dead — the caller is responsible for
// undoing any byID or session-index registration it did beforehand.
//
// extraEnv is appended (after the allowlisted base env) to the child's
// environment. Use this for per-pane values like RECK_DAEMON_URL. The
// daemon's own environment is NOT inherited wholesale — see paneBaseEnv
// for the allowlist rationale.
//
// Two spawn paths:
//   - launcher mode (production, issue #225 fix): delegate fork+exec
//     to the reck-pane-launcher helper so the child's TCC
//     responsible-process is the helper, not reck-stationd. We
//     receive the pty master fd via SCM_RIGHTS and a pid; the helper
//     owns cmd.Wait and notifies us on exit via PaneHandle.ExitCh.
//   - direct mode (tests + legacy fallback): exec.Command +
//     pty.StartWithSize from inside the daemon process. Identical
//     behaviour to pre-launcher daemons. waitLoop reaps via
//     cmd.Wait. Used whenever SetPaneLauncher hasn't been called.
//
// Both are directBackend (backend.go). With --pane-holder=on (Linux only,
// off by default) the child runs under a reck-pane-holder instead
// (holderBackend); the daemon is then the holder's attached client.
func (p *Pane) Start(spawnCmd []string, cwd string, cols, rows int, extraEnv []string) error {
	p.mu.Lock()
	alreadyStarted := p.Cmd != nil
	p.mu.Unlock()
	if alreadyStarted {
		return errors.New("pane already started")
	}
	// A new process has to report its own session_start.
	p.mu.Lock()
	p.agentReady = false
	p.clearPromptsLocked()
	p.mu.Unlock()

	env := paneBaseEnv()
	env = append(env,
		"TERM=xterm-256color",
		"RECK_PANE_ID="+p.ID,
		"RECK_PROJECT_ID="+p.ProjectID,
		// Audit fix F4 : per-pane HMAC secret the lifecycle-hook
		// shim signs agent-event POSTs with. Replaces the old
		// loopback-exemption that let any local process forge events.
		// See hookauth.go for the verification side.
		"RECK_HOOK_SECRET="+p.HookSecret,
	)
	env = append(env, extraEnv...)

	// Exec into locals first, then publish Cwd/cols/rows/Cmd/Tty/
	// launcherHandle atomically under p.mu. The pane is discoverable via
	// Manager.byID before Start runs, so concurrent readers (mountprobe,
	// stoplight, the liveness ticker) may touch those fields while we
	// are still exec'ing — writing them unlocked would be a data race.
	var (
		cmd            *exec.Cmd
		ttyF           *os.File
		launcherHandle *launcher.PaneHandle
		backend        paneBackend
	)
	if host := holderHostForStart(); host != nil {
		c, hb, err := p.startHolder(host, spawnCmd, env, cwd, cols, rows, extraEnv)
		if err != nil {
			p.uploadsCancel()
			return err
		}
		cmd, backend = c, hb
	} else {
		c, db, err := startDirect(p.ID, spawnCmd, env, cwd, cols, rows)
		if err != nil {
			p.uploadsCancel()
			return err
		}
		cmd, ttyF, launcherHandle, backend = c, db.tty, db.handle, db
	}

	p.mu.Lock()
	p.Cwd = cwd
	p.cols = cols
	p.rows = rows
	p.Cmd = cmd
	p.Tty = ttyF
	p.launcherHandle = launcherHandle
	p.backend = backend
	p.startedAt = time.Now()
	p.firstPromptAt = time.Time{}
	p.launchEnv = append([]string(nil), extraEnv...)
	readDone := make(chan struct{})
	p.readDone = readDone
	p.mu.Unlock()

	go p.readLoop(backend, readDone)
	go p.waitLoop(backend)
	return nil
}

// Spawn allocates a pane and starts it in one call. Production code
// (Manager.CreatePaneWith) uses New + register + Start instead, so an
// agent hook firing immediately after exec finds its pane; Spawn is the
// convenient form for tests and callers with no such requirement.
func Spawn(projectID string, kind proto.PaneKind, spawnCmd []string, cwd string, cols, rows int, extraEnv []string) (*Pane, error) {
	p := New(projectID, kind)
	if err := p.Start(spawnCmd, cwd, cols, rows, extraEnv); err != nil {
		return nil, err
	}
	return p, nil
}

// IsStarted reports whether Start has fired the pane's child. Callers
// that scan Manager.AllPanes (the liveness ticker, the stoplight
// resolver) use it to skip panes that are registered but not yet
// running, whose state would otherwise read as misleading.
func (p *Pane) IsStarted() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Cmd != nil
}

func (p *Pane) readLoop(tty io.Reader, done chan struct{}) {
	defer close(done)
	buf := make([]byte, 4096)
	for {
		n, err := tty.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			hasOSC777 := osc777Re.Match(chunk)
			p.mu.Lock()
			p.replay.write(chunk)
			p.lastOutputAt = time.Now()
			// OSC 777 → Claude Code is waiting for tool approval. Any other
			// output means Claude resumed (user responded or sequence cleared).
			p.awaitingApproval = hasOSC777
			subs := make([]*Subscriber, 0, len(p.subs))
			for _, s := range p.subs {
				subs = append(subs, s)
			}
			p.mu.Unlock()
			for _, s := range subs {
				select {
				case s.Output <- chunk:
				default:
					// slow subscriber, drop
				}
			}
		}
		if err != nil {
			// Hibernate closes the PTY under this read on purpose; the
			// resulting "file already closed" / EIO is not an error to
			// show the user above the sleeping line.
			p.mu.Lock()
			// A tty the pane no longer owns was closed on purpose (a
			// fallback retry let go of it): not an error either.
			stopping := p.hibernating || p.retrying || p.backend != tty
			p.mu.Unlock()
			if err != io.EOF && !stopping {
				p.notifyErr(err.Error())
			}
			return
		}
	}
}

func (p *Pane) waitLoop(b paneBackend) {
	p.finalizeExit(b.Wait())
}

// finalizeExit applies the exit-state update + subscriber/onExit
// fanout + cleanup. Reached from waitLoop on direct-spawn child exit;
// sidecar-spawn path retired in phase 2.
func (p *Pane) finalizeExit(code int) {
	p.mu.Lock()
	if r := p.takeEarlyExitRetryLocked(code); r != nil {
		// Let go of the dead child under the same lock, so a Kill or a
		// sleep arriving now sees no process to stop (and the retry
		// sees the Kill) instead of acting on a reaped pid.
		// (A holder-backed child has no Tty: its Wait returned after the
		// holder went away and the read loop's pipe closed.)
		old := retiredChild{tty: p.Tty, readDone: p.readDone}
		p.Cmd, p.Tty, p.launcherHandle, p.backend = nil, nil, nil, nil
		p.retrying, p.retryCancelled = true, false
		p.mu.Unlock()
		if p.retryAfterEarlyExit(r, code, old) {
			return
		}
		p.mu.Lock()
	}
	if p.hibernating {
		p.mu.Unlock()
		p.finalizeHibernate()
		return
	}
	p.state = proto.PaneStateExited
	p.exitCode = &code
	subs := make([]*Subscriber, 0, len(p.subs))
	for _, s := range p.subs {
		subs = append(subs, s)
	}
	exitCbs := make([]func(string), len(p.onExit))
	copy(exitCbs, p.onExit)
	p.onExit = nil
	exited := p.exited
	p.mu.Unlock()
	// Signal WaitForExit waiters before firing subscriber/exit callbacks
	// so any caller blocked on WaitForExit sees the final state as soon
	// as Cmd.Wait returns — ordering doesn't matter for correctness here
	// (state is already flushed under the lock) but closing early cuts
	// the latency of a RemoveProject teardown.
	close(exited)
	for _, s := range subs {
		select {
		case s.Exit <- code:
		default:
		}
	}
	for _, cb := range exitCbs {
		cb(p.ID)
	}
	p.runCleanup()
}

// WaitForExit blocks until the pane's child process exits, or until the
// timeout elapses. Returns true iff the child exited. Safe to call from
// any goroutine; safe to call multiple times (the signal channel is
// closed, not drained).
//
// Use case: RemoveProject kills panes then waits here before rm-rf'ing
// the project cwd, so the child doesn't race with the directory delete
// holding open fds under it.
//
// A zero/negative timeout blocks indefinitely. A zero timeout should be
// avoided in teardown paths — callers always want an upper bound.
//
// For multi-pane teardowns that need a SHARED deadline across panes,
// prefer WaitForExitCtx — one ctx.WithTimeout outside the loop races
// every pane against the same clock instead of multiplying N × timeout.
func (p *Pane) WaitForExit(timeout time.Duration) bool {
	p.mu.Lock()
	ch := p.exited
	p.mu.Unlock()
	if ch == nil {
		// Pane was never fully constructed (only possible in tests that
		// bypass Spawn). Treat as already-exited so callers don't hang.
		return true
	}
	if timeout <= 0 {
		<-ch
		return true
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-ch:
		return true
	case <-timer.C:
		return false
	}
}

// WaitForExitCtx is the ctx-aware form of WaitForExit: returns true iff
// the child exited before ctx cancellation / deadline. Built so
// RemoveProject can tear down N panes in parallel under a single
// shared deadline — O(N × 5s) serialized waits would blow past
// launchd's 20s SIGKILL deadline at 4+ hung panes.
//
// Usage pattern:
//
//	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
//	defer cancel()
//	var wg sync.WaitGroup
//	for _, pane := range panes {
//	    wg.Add(1)
//	    go func(p *Pane) { defer wg.Done(); exited := p.WaitForExitCtx(ctx); ... }(pane)
//	}
//	wg.Wait()
func (p *Pane) WaitForExitCtx(ctx context.Context) bool {
	p.mu.Lock()
	ch := p.exited
	p.mu.Unlock()
	if ch == nil {
		return true
	}
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		// If the child happens to have exited just as ctx cancelled,
		// prefer the "exited" truth to avoid spurious timeout reports.
		select {
		case <-ch:
			return true
		default:
			return false
		}
	}
}

// OnExit registers a callback fired once when the pane's child exits.
// Safe to call any number of times — callbacks run in registration order.
//
// Race-fix (an audit finding): a fast-exiting child (e.g. /bin/false)
// can finalize before CreatePaneWith has finished wiring its OnExit
// callbacks — Spawn returns the moment pty.StartWithSize hands back the
// master fd, but the wait goroutine is already running by then. If the
// child exits between Spawn returning and OnExit being called, the
// callback would have been silently lost: finalizeExit copies and
// clears p.onExit under the lock, so a later append would never fire.
//
// Behaviour: if the pane has already exited (state == Exited and
// exitCode is populated), invoke cb synchronously with the pane ID
// before returning. Newly-registered callbacks against a still-running
// pane queue normally and run from finalizeExit. The pane's mutex
// serialises with finalizeExit so we can't observe a half-finalized
// state where exit was decided but callbacks haven't drained yet.
func (p *Pane) OnExit(cb func(paneID string)) {
	if cb == nil {
		return
	}
	p.mu.Lock()
	if p.state == proto.PaneStateExited {
		// Already exited — finalizeExit has already drained any
		// previously-registered callbacks. Run this one synchronously
		// (outside the lock) so caller semantics are identical to a
		// callback that registered just before exit.
		p.mu.Unlock()
		cb(p.ID)
		return
	}
	p.onExit = append(p.onExit, cb)
	p.mu.Unlock()
}

// AddCleanup registers a callback fired exactly once when this pane is
// torn down, on whichever path gets there first: the child exits on its
// own (waitLoop → runCleanup) or DeletePane/RemoveProject explicitly
// kills it (Kill → runCleanup). Safe to call concurrently; safe to call
// multiple times; the callback runs in registration order. If the pane
// has already torn down, the callback runs synchronously before return
// so callers never leak state by racing against a just-exited pane.
//
// Used by features that park per-pane state outside the pane struct
// (e.g. the image-paste upload tmpdir) and need a hook to remove it
// without threading pane-exit wiring through every feature.
func (p *Pane) AddCleanup(cb func()) {
	if cb == nil {
		return
	}
	p.mu.Lock()
	if p.cleanupDone {
		p.mu.Unlock()
		cb()
		return
	}
	p.cleanupFuncs = append(p.cleanupFuncs, cb)
	p.mu.Unlock()
}

// runCleanup fires all registered cleanup callbacks exactly once.
// Idempotent: second+ calls are no-ops. Callers hold no locks.
//
// uploadsCtx cancellation fires before the cleanup callbacks so any
// in-flight upload io.Copy aborts before the tmpdir rm-rf callback
// runs; otherwise the rm-rf would race bytes still being written into
// the dir (POSIX lets writes continue on an unlinked fd, but the
// bytes go nowhere).
func (p *Pane) runCleanup() {
	p.mu.Lock()
	if p.cleanupDone {
		p.mu.Unlock()
		return
	}
	p.cleanupDone = true
	cbs := make([]func(), len(p.cleanupFuncs))
	copy(cbs, p.cleanupFuncs)
	p.cleanupFuncs = nil
	cancel := p.uploadsCancel
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	for _, cb := range cbs {
		func() {
			defer func() { _ = recover() }()
			cb()
		}()
	}
}

// UploadsCtx returns a context that is cancelled when the pane is
// torn down (via Kill or waitLoop). Upload handlers should chain this
// with their r.Context() so either client-disconnect or pane-kill
// aborts an in-flight io.Copy. Panes constructed outside Spawn (test
// harnesses that bypass exec) return context.Background() — callers
// must tolerate a never-cancelling ctx in that case.
func (p *Pane) UploadsCtx() context.Context {
	p.mu.Lock()
	ctx := p.uploadsCtx
	p.mu.Unlock()
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

// Write forwards bytes to the PTY master (stdin of the child).
//
// Returns ErrPaneNotStarted when the pane is registered but Start has not
// wired the PTY yet. No client learns a pane's ID until CreatePane
// returns — after Start — so in practice this is unreachable; the guard
// keeps it an explicit error rather than a nil dereference if a future
// caller reaches a pane earlier. Tty is read under the lock because Start
// publishes it there.
func (p *Pane) Write(data []byte) error {
	p.mu.Lock()
	tty := p.backend
	hibernated := p.state == proto.PaneStateHibernated
	if !hibernated && tty != nil {
		p.lastInputAt = time.Now()
		p.noteInputLocked(data, p.lastInputAt)
		p.noteUserKeyLocked(data)
	}
	p.mu.Unlock()
	if hibernated {
		return ErrPaneHibernated
	}
	if tty == nil {
		return ErrPaneNotStarted
	}
	p.dropContinueOnInput(data)
	_, err := tty.Write(data)
	return err
}

// Resize propagates a new terminal size.
//
// No-ops when cols/rows match the pane's last-applied size. Without this
// guard, every pane switch + refit() shipped a redundant pty.Setsize, which
// fires SIGWINCH in the child on every switch — spurious, and a suspected
// (though unconfirmed) contributor to the intermittent xterm scroll-wedge
// tracked in an earlier release. Fresh panes initialise cols/rows at Spawn time, so the
// first post-spawn call with matching dims correctly no-ops rather than
// re-issuing the initial size.
func (p *Pane) Resize(cols, rows int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == proto.PaneStateHibernated {
		// No child to signal: remember the size so Restart spawns at it.
		p.cols = cols
		p.rows = rows
		return nil
	}
	if p.backend == nil {
		// Registered but not started yet. As with Write, the satellite
		// has no pane ID to resize until CreatePane returns, so this
		// should be unreachable; an explicit error makes it loud if a
		// future caller hits it.
		return ErrPaneNotStarted
	}
	if cols == p.cols && rows == p.rows {
		return nil
	}
	if err := p.backend.Resize(cols, rows); err != nil {
		return err
	}
	p.cols = cols
	p.rows = rows
	return nil
}

// Kill terminates the child process. Safe on partially-constructed
// panes (nil Cmd or Tty) so RemoveProject teardown tests can exercise
// the ordering/timeout logic without spawning real child processes.
//
// an audit finding: direct-spawn panes get a SIGTERM to the
// child's entire process group, then SIGKILL after a 2s grace if the
// group hasn't fully reaped. Without this, sub-shells / piped tools /
// claude's tool-call grandchildren would be reparented to init and
// leak. The PTY library (creack/pty) sets Setsid+Setctty on Spawn so
// the child is already its own session leader / process-group leader
// with the PTY as controlling terminal — see pty.StartWithSize. We
// just have to address the kill at the group instead of the leader.
//
// Note: Cmd.Wait (in waitLoop) only reaps the group LEADER. Any
// grandchildren survive only as long as they're alive; SIGKILL to
// the pgroup ensures they die, and the kernel reparents the zombies
// to init which reaps them. The daemon doesn't try to wait on
// grandchildren — that's by design and not a leak.
//
// The stop itself belongs to the pane's backend (backend.go): the
// process-group kill above for a daemon-held pty, the holder's stop frame
// for a holder-backed pane.
func (p *Pane) Kill() {
	p.mu.Lock()
	// A kill always wins over a hibernation in flight: the pane must end
	// up exited, with subscribers told, not parked.
	p.hibernating = false
	p.earlyRetry = nil // a deliberate kill is never retried
	if p.retrying {
		p.retryCancelled = true
	}
	dormant := p.state == proto.PaneStateHibernated
	p.mu.Unlock()
	if dormant {
		p.finishDormant(0, "")
		return
	}
	// The backend decides how: the daemon-held pty resolves the process
	// group synchronously, SIGTERMs it (SIGKILL after 2s) and closes the
	// master (directBackend.prepareStop); a holder is sent its stop frame.
	// Safe on partially-constructed panes: no backend, nothing to stop.
	p.mu.Lock()
	b := p.backend
	p.mu.Unlock()
	if b != nil {
		if stop, err := b.prepareStop(false); err == nil {
			stop()
		}
	}
	// Cleanup also runs from waitLoop once the child reaps, but
	// DeletePane / RemoveProject call Kill synchronously and don't
	// wait — firing here keeps cleanup timely and is idempotent via
	// cleanupDone.
	p.runCleanup()
}

// killGroupAsync sends SIGTERM to the child's process group, polls for
// group emptiness up to 2s, then SIGKILLs the group if anything is still
// alive. Must be invoked in its own goroutine — the caller (Kill) is on
// the DeletePane/RemoveProject hot path and can't block on a 2s grace.
//
// pgid must be captured synchronously by the caller (Pane.Kill resolves
// it via Getpgid before launching this goroutine and before closing the
// PTY master). Resolving lazily here would race against the leader being
// reaped (PTY-close SIGHUP in direct mode, helper cmd.Wait in launcher
// mode), with the failure mode of single-pid SIGKILL on a possibly-
// recycled pid while the original pgroup's descendants leak — see
// codex review of #243.
//
// Why poll the group instead of waiting on p.exited (the issue #243
// bug itself): a Unix process group can outlive its leader. p.exited
// closes when waitLoop observes Cmd.Wait return, which fires on LEADER
// reap only. A leader that exits cleanly on SIGTERM while a descendant
// traps it (e.g. an MCP server with its own signal handler) would close
// p.exited within milliseconds and skip SIGKILL escalation — leaving
// the descendant reparented to launchd, holding cwd / RAM / mounts,
// with the pane already marked Exited. Polling kill(-pgid, 0) checks
// group emptiness directly: ESRCH means the group has no remaining
// members, anything else means descendants survive and the grace clock
// keeps running.
//
// Safety guards (mirror reapOrphanIfAlive in launcher/spawn.go — same
// rationale, since both paths call kill(-pgid, …)):
//   - pid/pgid <= 0:           invalid input (silent skip)
//   - pgid == 1:               launchd's group, never ours
//   - pgid == daemon-pgrp:     would SIGKILL reck-stationd itself
//   - pgid != pid:             Setsid invariant violation — either
//     future spawn variant forgot Setsid, or
//     the pid was recycled / moved pgroups
//     between Spawn and Kill (the snapshot
//     window is tiny but non-zero). Skip
//     rather than nuke a stranger's pgroup.
func killGroupAsync(paneID string, pid, pgid int) {
	if pid <= 0 || pgid <= 0 {
		return
	}
	daemonPgrp := syscall.Getpgrp()
	if pgid == 1 || pgid == daemonPgrp {
		slog.Warn("kill-group: refusing — unsafe pgid target",
			"pane_id", paneID, "pid", pid, "pgid", pgid, "daemon_pgrp", daemonPgrp)
		return
	}
	if pgid != pid {
		slog.Warn("kill-group: pgid does not match leader pid — Setsid invariant violated, skipping kill",
			"pane_id", paneID, "pid", pid, "pgid", pgid)
		return
	}
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	// Group-emptiness poll. kill(-pgid, 0) returns ESRCH iff the group
	// has no remaining members (signal 0 only does permission + existence
	// checks, no signal is delivered).
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(-pgid, 0); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	// SIGKILL is uncatchable; surviving descendants must die. The kernel
	// reparents zombies to launchd which reaps them.
	_ = syscall.Kill(-pgid, syscall.SIGKILL)
}

// effectiveStoplightLocked returns the stoplight value surfaced to
// the outside world (HTTP `Info`, WS `Subscribe` replay, WS status
// channel fan-out). Caller must hold p.mu.
//
// Phase 10a: when `cwdAvailable` is false (mount probe saw os.Stat
// fail on `Cwd`), the effective value is always `red`. Keeping this
// split from the raw `stoplight` means the stoplight runner and
// agent hooks can keep writing their value on every tick — the
// probe's signal still wins until cwd recovers.
func (p *Pane) effectiveStoplightLocked() proto.Stoplight {
	if !p.cwdAvailable {
		return proto.StoplightRed
	}
	return p.stoplight
}

// Subscribe registers a WS subscriber. Returns the subscriber ID + replay buffer.
func (p *Pane) Subscribe(output chan []byte, status chan proto.Stoplight, exit chan int, errCh chan string) (int, []byte, int, int, proto.Stoplight) {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := p.nextSubID
	p.nextSubID++
	p.subs[id] = &Subscriber{ID: id, Output: output, Status: status, Exit: exit, Err: errCh}
	return id, p.replay.snapshot(), p.cols, p.rows, p.effectiveStoplightLocked()
}

// Unsubscribe removes a subscriber.
func (p *Pane) Unsubscribe(id int) {
	p.mu.Lock()
	delete(p.subs, id)
	p.mu.Unlock()
}

// Info returns a snapshot for HTTP responses.
func (p *Pane) Info() proto.Pane {
	sessID, sessName := p.CurrentSession()
	p.mu.Lock()
	defer p.mu.Unlock()
	out := proto.Pane{
		ID:          p.ID,
		Kind:        p.Kind,
		State:       p.state,
		Stoplight:   p.effectiveStoplightLocked(),
		SessionID:   sessID,
		SessionName: sessName,
		SlotID:      p.SlotID,
		Capabilities: proto.PaneCapabilities{
			// phase 2: clipboard-image gated on (a) the pane being
			// Claude (writing 0x16 to a shell would do something
			// unrelated) and (b) the daemon having a working clipboard
			// backend. macclipboard.Available() is true on darwin
			// always, and on linux when xclip is on PATH and $DISPLAY
			// is set (the install script provisions Xvfb on TTY-only
			// stations to satisfy that). Other platforms fall back to
			// the /uploads path-typing route.
			ClipboardImage: p.Kind == proto.PaneKindClaude && macclipboard.Available(),
		},
		ContinueOffered: p.continueOffered,
	}
	if p.Cmd != nil && p.Cmd.Process != nil {
		pid := p.Cmd.Process.Pid
		out.Pid = &pid
	}
	if p.exitCode != nil {
		out.ExitCode = p.exitCode
	}
	return out
}

// SetStoplight is called by the stoplight package.
//
// Phase 10a: fires subscribers on changes to the EFFECTIVE
// stoplight, not the raw agent-driven value. If `cwdAvailable` is
// false, a stoplight runner writing `green` here will store `green`
// in the raw field but the subscribers keep seeing `red` (because
// that's the effective value both before and after this write). This
// is the contract codex round-4 asked for: mount-loss red is not
// clobbered by every 1 Hz tick of the stoplight runner.
func (p *Pane) SetStoplight(s proto.Stoplight) {
	p.mu.Lock()
	prev := p.effectiveStoplightLocked()
	p.stoplight = s
	next := p.effectiveStoplightLocked()
	subs := make([]*Subscriber, 0, len(p.subs))
	for _, sub := range p.subs {
		subs = append(subs, sub)
	}
	cb := p.onStoplightChange
	p.mu.Unlock()
	if prev == next {
		return
	}
	for _, sub := range subs {
		select {
		case sub.Status <- next:
		default:
		}
	}
	if cb != nil {
		cb(next)
	}
}

// SetCwdAvailable flips the mount-probe's cwd-reachability signal for
// this pane. Falsy → effective stoplight forces red regardless of
// agent state; truthy → effective stoplight falls back to the raw
// stoplight the runner / hooks have accumulated. Fires subscribers +
// OnStoplightChange iff the effective stoplight actually transitions.
// Phase 10a (hybrid mode plan rev 3.1).
func (p *Pane) SetCwdAvailable(available bool) {
	p.mu.Lock()
	prev := p.effectiveStoplightLocked()
	p.cwdAvailable = available
	next := p.effectiveStoplightLocked()
	subs := make([]*Subscriber, 0, len(p.subs))
	for _, sub := range p.subs {
		subs = append(subs, sub)
	}
	cb := p.onStoplightChange
	p.mu.Unlock()
	if prev == next {
		return
	}
	for _, sub := range subs {
		select {
		case sub.Status <- next:
		default:
		}
	}
	if cb != nil {
		cb(next)
	}
}

// CwdAvailable reports whether the mount probe believes `Cwd` is
// currently reachable. Exposed for tests + probe recovery logic.
func (p *Pane) CwdAvailable() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cwdAvailable
}

// OnStoplightChange registers a callback (used by Manager to update aggregates).
func (p *Pane) OnStoplightChange(cb func(proto.Stoplight)) {
	p.mu.Lock()
	p.onStoplightChange = cb
	p.mu.Unlock()
}

// LastOutputAt returns when the pane last emitted bytes.
func (p *Pane) LastOutputAt() time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastOutputAt
}

// AwaitingApproval returns true if the most recent output chunk contained
// Claude Code's OSC 777 "tool approval" notification and no subsequent
// chunk has cleared it.
func (p *Pane) AwaitingApproval() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.awaitingApproval
}

// ReplayTail returns the most recent bytes for prompt-waiting heuristics.
func (p *Pane) ReplayTail(n int) []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.replay.tail(n)
}

// State returns the current PaneState.
func (p *Pane) State() proto.PaneState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

// ExitCode returns the pane's exit code if the process has exited, or nil
// while it's still running.
func (p *Pane) ExitCode() *int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.exitCode == nil {
		return nil
	}
	c := *p.exitCode
	return &c
}

// AgentState returns the pane's current event-driven agent state. Empty
// string (AgentStateUnknown) before any hook event has arrived.
// HasAgentEvents reports whether any lifecycle-hook event has ever been
// recorded against this pane. Distinguishes "the agent is between turns"
// from "this pane's hooks were never installed, so we have no signal at
// all" — both of which leave AgentState at unknown.
func (p *Pane) HasAgentEvents() bool {
	if p.eventLog == nil {
		return false
	}
	return p.eventLog.Len() > 0
}

func (p *Pane) AgentState() proto.AgentState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.agentState
}

// EventLog returns the pane's append-only event log (thread-safe).
func (p *Pane) EventLog() *events.Log { return p.eventLog }

// RecordEvent appends an event to the pane's log and advances its
// agent-state machine. Called by the daemon's HTTP handler when a hook
// shim POSTs a lifecycle event.
//
// State transitions:
//
//	user_prompt / pre_tool / post_tool       → working
//	pre_compact / post_compact               → working (Codex compaction turn)
//	post_tool_failure (is_interrupt)         → unknown (user hit Escape mid-tool)
//	post_tool_failure (other)                → working (Claude will likely retry)
//	user_interrupt                           → unknown (user hit Escape between tools)
//	permission_request / permission_denied   → attention (user must decide)
//	elicitation                              → attention (MCP needs input)
//	stop / stop_failure                      → idle
//	notification                             → log only; no state change
//	session_start / session_end              → log only; no state change
//
// Interrupt → Unknown (gray), NOT Idle (green). Green signals "task
// finished, notice me"; an abandoned turn is neither completed nor
// attention-worthy — grey is the semantic match. Idle stays reserved
// for natural Stop events where Claude returned a final answer.
//
// Claude Code doesn't fire Stop on a user-initiated interrupt. It fires
// PostToolUseFailure with is_interrupt=true only when Escape lands
// during a tool call; interrupts during the thinking/response phase
// produce no hook events at all — the WS handler synthesizes
// KindUserInterrupt when it sees a lone ESC keystroke on a working
// Claude pane.
//
// Notification is intentionally non-transitioning: Claude Code fires it
// both for "permission needed" (which WOULD warrant attention) AND for
// "idle 60+ seconds waiting for input" (which is just informational).
// The benign case is the common one — firing attention every time would
// flip a green pane red right after Stop. Real attention state will need
// a more specific signal (parsed notification payload, OSC 777 subtype,
// or a dedicated permission hook if we wire one in).
func (p *Pane) RecordEvent(e events.Event) {
	if p.eventLog != nil {
		p.eventLog.Append(e)
	}
	p.noteEventTime(e.At)
	if e.Kind == events.KindUserPrompt {
		p.noteFirstPrompt(e.At)
	}
	if e.Kind == events.KindSessionStart {
		p.mu.Lock()
		p.agentReady = true
		p.mu.Unlock()
		// A pane being woken holds queued input until the agent is up.
		p.signalWakeReady()
	}
	var atMs int64
	if !e.At.IsZero() {
		atMs = e.At.UnixMilli()
	}
	// Open prompts follow every event that is not stale, including the
	// ones that leave the agent state alone (session start and end).
	if !(e.Replayed && atMs != 0 && atMs < p.stateChangedAtMs()) {
		p.trackPrompts(e)
	}
	next, ok := agentStateFor(e)
	if !ok {
		return
	}
	// The stale check and the change are one step under p.mu: a replayed
	// event older than the newest event that set the state is applied for
	// its side effects (logged above) but must not move the state back.
	p.mu.Lock()
	if e.Replayed && atMs != 0 && atMs < p.stateAtMs {
		p.mu.Unlock()
		return
	}
	changed := p.agentState != next
	p.agentState = next
	if atMs > p.stateAtMs {
		p.stateAtMs = atMs
	}
	p.mu.Unlock()
	if changed {
		// A holder keeps the state for a daemon that reattaches after a
		// crash (no-op for a pane not on a holder).
		p.pushHolderMeta()
		// So does the disk, for a chat that ends anyway (continue.go).
		p.persistMidTurn()
	}
}

// agentStateFor is the agent state event e moves a pane to; ok is false
// for an event that leaves the state alone.
func agentStateFor(e events.Event) (proto.AgentState, bool) {
	switch e.Kind {
	case events.KindUserPrompt, events.KindPreTool, events.KindPostTool,
		events.KindPreCompact, events.KindPostCompact:
		return proto.AgentStateWorking, true
	case events.KindPostToolFailure:
		if isInterruptPayload(e.Data) {
			return proto.AgentStateUnknown, true
		}
		return proto.AgentStateWorking, true
	case events.KindUserInterrupt:
		return proto.AgentStateUnknown, true
	case events.KindPermissionRequest, events.KindPermissionDenied, events.KindElicitation:
		return proto.AgentStateAttention, true
	case events.KindStop, events.KindStopFailure:
		return proto.AgentStateIdle, true
	}
	return "", false
}

// stateChangedAtMs is when the newest event that set the agent state
// happened (unix ms; 0 none).
func (p *Pane) stateChangedAtMs() int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stateAtMs
}

// isInterruptPayload reports whether a PostToolUseFailure payload carries
// is_interrupt=true. Returns false for missing/invalid JSON — genuine tool
// failures without the flag should keep the pane in "working" so Claude's
// follow-up (retry, error recovery, or final Stop) can drive the next
// transition.
func isInterruptPayload(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	var p struct {
		IsInterrupt bool `json:"is_interrupt"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return false
	}
	return p.IsInterrupt
}

func (p *Pane) notifyErr(msg string) {
	p.mu.Lock()
	subs := make([]*Subscriber, 0, len(p.subs))
	for _, s := range p.subs {
		subs = append(subs, s)
	}
	p.mu.Unlock()
	for _, s := range subs {
		select {
		case s.Err <- msg:
		default:
		}
	}
}

// --- replayBuffer ---

type replayBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
	// sink also gets every write (the pane's scrollback recorder); it
	// must not block. nil = none.
	sink func([]byte)
}

// setSink makes fn receive every later write.
func (r *replayBuffer) setSink(fn func([]byte)) {
	r.mu.Lock()
	r.sink = fn
	r.mu.Unlock()
}

func newReplayBuffer(limit int) *replayBuffer {
	return &replayBuffer{limit: limit, buf: make([]byte, 0, limit)}
}

func (r *replayBuffer) write(p []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.limit {
		r.buf = r.buf[len(r.buf)-r.limit:]
	}
	if r.sink != nil {
		r.sink(p)
	}
}

func (r *replayBuffer) snapshot() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]byte, len(r.buf))
	copy(out, r.buf)
	return out
}

func (r *replayBuffer) tail(n int) []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n >= len(r.buf) {
		out := make([]byte, len(r.buf))
		copy(out, r.buf)
		return out
	}
	out := make([]byte, n)
	copy(out, r.buf[len(r.buf)-n:])
	return out
}

// ReadyForInput reports whether text typed into the pane now would reach
// the agent's prompt: the pane is asleep (input wakes it and is held until
// the agent is up), or its agent has reported session_start since the
// process started and is not waiting on a question or permission prompt.
// It keeps automated input out of start-up screens and dialogs.
func (p *Pane) ReadyForInput() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.state == proto.PaneStateHibernated {
		return true
	}
	return p.state == proto.PaneStateRunning && p.agentReady && p.agentState != proto.AgentStateAttention
}
