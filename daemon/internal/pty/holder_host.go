package pty

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
)

// holderConn is the part of a holder connection (*client.Conn) the holder
// backend uses. Tests substitute an in-memory holder.
type holderConn interface {
	Hello() proto.Hello
	Attach() error
	Input(p []byte) error
	Resize(cols, rows int) error
	Signal(sig syscall.Signal) error
	SetMeta(meta []byte) error
	RequestState() error
	Stop(grace time.Duration) error
	Next() (proto.Frame, error)
	Close() error
}

// holderHost starts holders and connects to them.
type holderHost interface {
	// Start starts a holder that runs req.Argv and returns as soon as the
	// holder process exists; the socket may not be listening yet.
	Start(req holderStartRequest) (holderProcess, error)
	// Dial connects to the holder at socket and reads its hello.
	Dial(socket string) (holderConn, error)
}

// holderStartRequest is what a pane would have spawned itself.
type holderStartRequest struct {
	PaneID     string
	Argv       []string
	Env        []string // the child's env; the holder passes its own env on
	Dir        string
	Cols, Rows int
}

// holderProcess is a started holder.
type holderProcess struct {
	Socket string
	// Pid is the process that was started, 0 if unknown. systemd-run
	// --scope execs in place, so it is the holder's pid in every case; the
	// start checks it against the pid in the holder's hello.
	Pid int
	// Gone is closed when the holder process has exited; nil when this
	// daemon is not its parent (started through the launcher, or found by
	// a later daemon). The holder's hello pid stands in for it then.
	Gone <-chan struct{}

	// unit is the systemd scope the holder runs in; "" when none.
	unit string
	// startTimeout bounds the wait for the socket; 0: holderStartTimeout.
	startTimeout time.Duration

	// The start window of a holder started through the launcher (see
	// holder_launch.go); all nil otherwise.
	//
	// early is closed when the started process exited before release;
	// earlyWhy says how (exit code, what it printed).
	early    <-chan struct{}
	earlyWhy func() string
	// release ends the start window: called once the start has succeeded
	// or failed.
	release func()
}

// exitedEarly is closed when the started process exits during the start.
func (p holderProcess) exitedEarly() <-chan struct{} {
	if p.early != nil {
		return p.early
	}
	return p.Gone
}

func (p holderProcess) earlyDetail() string {
	if p.earlyWhy == nil {
		return ""
	}
	return " (" + p.earlyWhy() + ")"
}

func (p holderProcess) releaseStart() {
	if p.release != nil {
		p.release()
	}
}

// execHolderHost starts reck-pane-holder processes (Linux only).
//
// With a systemd scope (phase 3) the holder runs as
// `systemd-run --user --scope --unit=<prefix><id>.scope -- reck-pane-holder ...`,
// started through reck-pane-launcher when one runs (as every chat is), else
// as the daemon's child; either way it ends up outside the daemon's cgroup.
// Without one (no systemd-run, no user bus) it is started as the daemon's
// direct child and dies with the daemon's cgroup, as in phase 2.
type execHolderHost struct {
	goos  string
	bin   string
	dir   string        // socket dir; empty: the holder default
	scope *systemdScope // nil: no scope, direct child
	// launch starts through reck-pane-launcher; nil: the pane launcher set
	// with SetPaneLauncher, if any. Only used with a scope.
	launch holderLauncher
}

// holderDialTimeout bounds one dial (connect plus hello).
var holderDialTimeout = 2 * time.Second

// holderScopedStartTimeout bounds the wait for a holder started in a scope:
// systemd-run makes a round trip to the user manager first, which can be
// slow on a busy machine.
var holderScopedStartTimeout = 10 * time.Second

func (h *execHolderHost) Start(req holderStartRequest) (holderProcess, error) {
	// Defence in depth: EnablePaneHolders already refuses darwin. On the Mac
	// the daemon must never become the responsible process of a holder.
	// Checked on the running OS too, so the refusal can't depend on how
	// the host was configured.
	if h.goos == "darwin" || runtime.GOOS == "darwin" {
		return holderProcess{}, ErrPaneHolderRefusedOnDarwin
	}
	dir, sock, err := h.paths(req.PaneID)
	if err != nil {
		return holderProcess{}, err
	}
	// The holder opens its --log before it creates the dir.
	if err := holder.EnsureDir(dir); err != nil {
		return holderProcess{}, err
	}
	argv := holderArgv(h.bin, dir, req)
	if h.scope == nil {
		return startHolderChild(argv, req, sock)
	}
	h.scope.clearStale(req.PaneID, sock)
	return h.startScoped(argv, req, sock)
}

// startScoped starts argv in the pane's scope, through the launcher if
// there is one.
func (h *execHolderHost) startScoped(argv []string, req holderStartRequest, sock string) (holderProcess, error) {
	unit := h.scope.unit(req.PaneID)
	argv = h.scope.wrap(req.PaneID, argv)
	l := h.launch
	if l == nil && paneLauncher != nil {
		l = paneLauncherHolders{paneLauncher}
	}
	var (
		proc holderProcess
		err  error
	)
	if l == nil {
		proc, err = startHolderChild(argv, req, sock)
	} else {
		var lh *launchedHolder
		lh, err = l.launchHolder(launcher.SpawnRequest{
			Argv: argv,
			Env:  req.Env,
			Dir:  "/", // the child gets --cwd; the holder keeps no project dir busy
			Cols: req.Cols,
			Rows: req.Rows,
		})
		if err != nil {
			return holderProcess{}, fmt.Errorf("start pane holder through the launcher: %w", err)
		}
		proc = watchLaunch(sock, lh)
	}
	if err != nil {
		return holderProcess{}, err
	}
	proc.unit, proc.startTimeout = unit, holderScopedStartTimeout
	return proc, nil
}

// errNoHolderRetry: the host has nothing else to try.
var errNoHolderRetry = errors.New("no other way to start the pane holder")

// retryStart starts the holder again after the process it started exited
// before listening (attempt counts from 1). Only a scoped start is
// retried: a unit that still exists under the pane's name is stopped and
// reset and the scoped start tried once more; anything else (scopes
// refused by policy, no delegation, a bus that went away) falls back to a
// plain child, so the chat starts, only without surviving a restart.
func (h *execHolderHost) retryStart(req holderStartRequest, failed holderProcess, attempt int, cause error) (holderProcess, error) {
	if h.scope == nil || failed.unit == "" {
		return holderProcess{}, errNoHolderRetry
	}
	dir, sock, err := h.paths(req.PaneID)
	if err != nil {
		return holderProcess{}, err
	}
	argv := holderArgv(h.bin, dir, req)
	if attempt == 1 && unitAlreadyThere(cause) {
		// Never stop the scope of a holder that answers on the pane's socket
		// (one reattached, or just slow): the same check clearStale makes.
		if holderMayListen(sock) {
			return holderProcess{}, fmt.Errorf("pane holder for %s is still running in %s: %w", req.PaneID, failed.unit, cause)
		}
		slog.Warn("pane-holder: scope unit still there; stopping it and trying again",
			"pane_id", req.PaneID, "unit", failed.unit)
		h.scope.reset(failed.unit)
		return h.startScoped(argv, req, sock)
	}
	slog.Warn("pane-holder: could not start the chat in its own systemd scope; starting it as a daemon child, it will NOT survive a daemon restart",
		"pane_id", req.PaneID, "unit", failed.unit, "err", cause)
	return startHolderChild(argv, req, sock)
}

// paths returns the socket dir and socket of a pane.
// unitFor is the scope a holder for paneID runs in; "" without scopes.
func (h *execHolderHost) unitFor(paneID string) string {
	if h.scope == nil {
		return ""
	}
	return h.scope.unit(paneID)
}

func (h *execHolderHost) paths(paneID string) (dir, sock string, err error) {
	dir = h.dir
	if dir == "" {
		if dir, err = holder.DefaultDir(); err != nil {
			return "", "", err
		}
	}
	sock, err = holder.SocketPath(dir, paneID)
	return dir, sock, err
}

// holderEnded cleans up after a holder that is gone after a stop we asked
// for (close, delete, sleep) or after its chat exited and was collected.
// It runs before the backend's Wait returns, so a wake that reuses the
// pane id never races it. The scope is stopped: a job that left the
// chat's session would otherwise keep it, and its unit name, alive. A
// final end (close or delete, not sleep) also removes the holder's log.
func (h *execHolderHost) holderEnded(proc holderProcess, paneID string, final bool) {
	if proc.unit != "" && h.scope != nil {
		h.scope.stopWithin(proc.unit, holderScopeEndTimeout)
	}
	if final {
		if dir, _, err := h.paths(paneID); err == nil {
			_ = os.Remove(holderLogPath(dir, paneID))
			hookspool.Remove(hookspool.Dir(dir), paneID)
		}
	}
}

// startHolderChild runs argv as the daemon's child.
func startHolderChild(argv []string, req holderStartRequest, sock string) (holderProcess, error) {
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env = req.Env
	if req.Dir != "" {
		// The child gets --cwd; the holder itself keeps no project dir busy.
		cmd.Dir = "/"
	}
	if err := cmd.Start(); err != nil {
		return holderProcess{}, fmt.Errorf("start pane holder: %w", err)
	}
	gone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(gone)
	}()
	return holderProcess{Socket: sock, Pid: cmd.Process.Pid, Gone: gone}, nil
}

func (h *execHolderHost) Dial(socket string) (holderConn, error) {
	c, err := client.Dial(socket, holderDialTimeout)
	if err != nil {
		return nil, err
	}
	return clientConn{c}, nil
}

// holderArgv is the holder command line for req. The child's argv follows
// "--" untouched.
func holderArgv(bin, dir string, req holderStartRequest) []string {
	argv := []string{bin, "--id", req.PaneID, "--dir", dir, "--log", holderLogPath(dir, req.PaneID)}
	if req.Dir != "" {
		argv = append(argv, "--cwd", req.Dir)
	}
	argv = append(argv,
		"--cols", strconv.Itoa(req.Cols),
		"--rows", strconv.Itoa(req.Rows),
		"--")
	return append(argv, req.Argv...)
}

// holderLogPath is a holder's log: next to its socket, in the 0700 dir.
// The holder creates it 0600 and refuses a symlink there.
func holderLogPath(dir, paneID string) string {
	return filepath.Join(dir, paneID+".log")
}

// clientConn adapts *client.Conn to holderConn.
type clientConn struct{ *client.Conn }

func (c clientConn) Hello() proto.Hello { return c.Conn.Hello }
