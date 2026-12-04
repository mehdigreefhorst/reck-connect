package pty

import (
	"fmt"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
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
	// Pid is the holder process, 0 if unknown.
	Pid int
	// Gone is closed when the holder process has exited; nil when this
	// daemon is not its parent.
	Gone <-chan struct{}
}

// execHolderHost runs the reck-pane-holder binary as a child of the daemon.
// Phase 3 replaces this with a start through reck-pane-launcher inside a
// systemd scope; until then a holder still dies with the daemon's cgroup.
type execHolderHost struct {
	goos string
	bin  string
	dir  string // socket dir; empty: the holder default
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
	argv := holderArgv(h.bin, dir, req)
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
	argv := []string{bin, "--id", req.PaneID, "--dir", dir}
	if req.Dir != "" {
		argv = append(argv, "--cwd", req.Dir)
	}
	argv = append(argv,
		"--cols", strconv.Itoa(req.Cols),
		"--rows", strconv.Itoa(req.Rows),
		"--")
	return append(argv, req.Argv...)
}

// clientConn adapts *client.Conn to holderConn.
type clientConn struct{ *client.Conn }

func (c clientConn) Hello() proto.Hello { return c.Conn.Hello }
