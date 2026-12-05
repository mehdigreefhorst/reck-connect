package pty

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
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

func (h *execHolderHost) Start(req holderStartRequest) (holderProcess, error) {
	// Defence in depth: EnablePaneHolders already refuses darwin. On the Mac
	// the daemon must never become the responsible process of a holder.
	// Checked on the running OS too, so the refusal can't depend on how
	// the host was configured.
	if h.goos == "darwin" || runtime.GOOS == "darwin" {
		return holderProcess{}, ErrPaneHolderRefusedOnDarwin
	}
	dir := h.dir
	if dir == "" {
		d, err := holder.DefaultDir()
		if err != nil {
			return holderProcess{}, err
		}
		dir = d
	}
	sock, err := holder.SocketPath(dir, req.PaneID)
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
	argv = h.scope.wrap(req.PaneID, argv)
	l := h.launch
	if l == nil && paneLauncher != nil {
		l = paneLauncherHolders{paneLauncher}
	}
	if l == nil {
		return startHolderChild(argv, req, sock)
	}
	lh, err := l.launchHolder(launcher.SpawnRequest{
		Argv: argv,
		Env:  req.Env,
		Dir:  "/", // the child gets --cwd; the holder keeps no project dir busy
		Cols: req.Cols,
		Rows: req.Rows,
	})
	if err != nil {
		return holderProcess{}, fmt.Errorf("start pane holder through the launcher: %w", err)
	}
	return watchLaunch(sock, lh), nil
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
