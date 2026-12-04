package holder

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// Defaults and limits.
const (
	DefaultRingSize   = 256 << 10
	MaxRingSize       = proto.MaxPayload
	DefaultStopGrace  = 2 * time.Second
	MaxStopGrace      = 30 * time.Second
	DefaultExitLinger = 24 * time.Hour
	maxMetaLen        = 64 << 10
	maxQueuedInput    = 1 << 20 // input bytes waiting for the pty
)

// Capabilities announced in hello.
var capabilities = []string{"replay", "resize", "signal", "set-meta", "state"}

// Config describes one holder.
type Config struct {
	SocketPath string
	Argv       []string // child command; Argv[0] is looked up in PATH
	Env        []string // child env; nil means the holder's own env
	Dir        string   // child cwd; empty means the holder's cwd
	Cols, Rows int
	RingSize   int           // output kept while detached; default 256 KiB
	StopGrace  time.Duration // SIGTERM → SIGKILL delay for stop; default 2 s
	ExitLinger time.Duration // keep the exit status this long; default 24 h
	Version    string        // holder build version, reported in hello
	Logger     *log.Logger   // default: discard

	allowedUID   int           // peer uid to accept; 0 means os.Getuid() (tests override)
	pendingLimit int           // output bytes a client may lag; 0 means RingSize + 1 MiB
	killWait     time.Duration // how long stop waits for the child after SIGKILL
	childHook    func(*child)  // tests: replace the child's wait/reap seams
}

// Holder is a running holder. Create it with Start.
type Holder struct {
	cfg     Config
	log     *log.Logger
	ln      *net.UnixListener
	sockFI  os.FileInfo // the socket we bound, to unlink only our own
	child   *child
	input   chan inputItem // input and signals, applied in order
	inputN  atomic.Int64
	started time.Time

	mu       sync.Mutex
	ring     *ring
	attached *conn
	conns    map[*conn]struct{}
	cols     int
	rows     int
	meta     []byte
	exit     *proto.ExitStatus

	exited   chan struct{} // closed once the child is reaped and exit recorded
	stopOnce sync.Once
	done     chan struct{} // closed when the holder has fully shut down
}

// Start binds the socket, starts the child on a new pty and begins serving.
// The socket's directory must already exist (see EnsureDir).
func Start(cfg Config) (*Holder, error) {
	if len(cfg.Argv) == 0 {
		return nil, errors.New("holder: empty argv")
	}
	cfg = withDefaults(cfg)
	ln, err := Listen(cfg.SocketPath)
	if err != nil {
		return nil, err
	}
	ln.SetUnlinkOnClose(false)
	sockFI, err := os.Lstat(cfg.SocketPath)
	if err != nil {
		ln.Close()
		return nil, err
	}
	ch, err := startChild(cfg)
	if err != nil {
		ln.Close()
		_ = os.Remove(cfg.SocketPath)
		return nil, err
	}
	if cfg.childHook != nil {
		cfg.childHook(ch)
	}
	h := &Holder{
		cfg: cfg, log: cfg.Logger, ln: ln, sockFI: sockFI, child: ch, started: time.Now(),
		input: make(chan inputItem, 256),
		ring:  newRing(cfg.RingSize), conns: map[*conn]struct{}{},
		cols: cfg.Cols, rows: cfg.Rows,
		exited: make(chan struct{}), done: make(chan struct{}),
	}
	readDone := make(chan struct{})
	go h.readLoop(readDone)
	go h.waitLoop(readDone)
	go h.acceptLoop()
	go h.inputLoop()
	h.log.Printf("started pid=%d child=%d socket=%s", os.Getpid(), ch.pid, cfg.SocketPath)
	return h, nil
}

func withDefaults(cfg Config) Config {
	if cfg.Cols <= 0 {
		cfg.Cols = 80
	}
	if cfg.Rows <= 0 {
		cfg.Rows = 24
	}
	if cfg.RingSize <= 0 {
		cfg.RingSize = DefaultRingSize
	}
	cfg.RingSize = min(cfg.RingSize, MaxRingSize)
	if cfg.StopGrace <= 0 {
		cfg.StopGrace = DefaultStopGrace
	}
	if cfg.ExitLinger <= 0 {
		cfg.ExitLinger = DefaultExitLinger
	}
	if cfg.Logger == nil {
		cfg.Logger = log.New(io.Discard, "", 0)
	}
	if cfg.allowedUID == 0 {
		cfg.allowedUID = os.Getuid()
	}
	if cfg.killWait <= 0 {
		cfg.killWait = 5 * time.Second
	}
	if cfg.pendingLimit <= 0 {
		cfg.pendingLimit = cfg.RingSize + 1<<20
	}
	return cfg
}

// Done is closed when the holder has stopped and removed its socket.
func (h *Holder) Done() <-chan struct{} { return h.done }

// Exited is closed once the child has been reaped.
func (h *Holder) Exited() <-chan struct{} { return h.exited }

// readLoop copies pty output into the ring and to the attached client. It
// never blocks on a client, so the chat never stalls on a full pty.
func (h *Holder) readLoop(done chan<- struct{}) {
	defer close(done)
	buf := make([]byte, 32<<10)
	for {
		n, err := h.child.master.Read(buf)
		if n > 0 {
			h.mu.Lock()
			h.ring.Write(buf[:n])
			if a := h.attached; a != nil && !a.send(proto.KindOutput, buf[:n]) {
				h.dropSlowLocked(a)
			}
			h.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// dropSlowLocked detaches a client that can't take more frames; it gets
// detached{"slow"} and can reattach for replay (and exit). h.mu must be held.
func (h *Holder) dropSlowLocked(a *conn) {
	if h.attached == a {
		h.attached = nil
	}
	a.closeWith(proto.DetachSlow, false)
}

// waitLoop waits for the child to exit (without reaping it, see
// child.exitStatus), records the status and tells the attached client. The
// holder then lingers until stopped or ExitLinger.
func (h *Holder) waitLoop(readDone <-chan struct{}) {
	st := h.child.exitStatus()
	// Let the last output reach the ring before the exit frame. Background
	// jobs may keep the pty open, so don't wait for EOF forever.
	select {
	case <-readDone:
	case <-time.After(250 * time.Millisecond):
	}
	h.mu.Lock()
	h.exit = &st
	if a := h.attached; a != nil && !a.sendJSON(proto.KindExit, st) {
		h.dropSlowLocked(a)
	}
	h.mu.Unlock()
	close(h.exited)
	h.log.Printf("child exited code=%d signal=%d", st.Code, st.Signal)

	t := time.NewTimer(h.cfg.ExitLinger)
	defer t.Stop()
	select {
	case <-t.C:
		h.log.Printf("exit status not collected within %v, stopping", h.cfg.ExitLinger)
		h.Stop(0)
	case <-h.done:
	}
}

func (h *Holder) acceptLoop() {
	for {
		c, err := h.ln.AcceptUnix()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			h.log.Printf("accept: %v", err)
			time.Sleep(10 * time.Millisecond)
			continue
		}
		go h.serve(c)
	}
}

// stateLocked snapshots the holder state. h.mu must be held.
func (h *Holder) stateLocked() proto.State {
	st := proto.State{
		ChildPid:      h.child.pid,
		Running:       h.exit == nil,
		Cols:          h.cols,
		Rows:          h.rows,
		Attached:      h.attached != nil,
		StartedUnixMs: h.started.UnixMilli(),
		BufferedBytes: h.ring.Len(),
		TotalBytes:    h.ring.Total(),
	}
	if h.exit != nil {
		e := *h.exit
		st.Exit = &e
	}
	if h.meta != nil {
		st.Meta = append([]byte(nil), h.meta...)
	}
	return st
}

func (h *Holder) helloLocked() proto.Hello {
	st := h.stateLocked()
	return proto.Hello{
		ProtoMajor: proto.Major, ProtoMinor: proto.Minor,
		HolderVersion: h.cfg.Version, Capabilities: capabilities,
		Pid: os.Getpid(), State: &st,
	}
}

// Stop ends the child's session: its process group plus any job-control
// groups (SIGTERM, then SIGKILL after grace), reaps the child,
// tells clients, removes the socket and closes Done. Safe to call many times.
func (h *Holder) Stop(grace time.Duration) {
	h.stopOnce.Do(func() { go h.stop(grace) })
}

func (h *Holder) stop(grace time.Duration) {
	if grace <= 0 {
		grace = h.cfg.StopGrace
	}
	grace = min(grace, MaxStopGrace)
	h.log.Printf("stopping (grace %v)", grace)
	h.child.terminate(grace, h.exited)
	// Reap only a child that has exited: a leader stuck in uninterruptible
	// I/O would block Wait forever. Left unreaped, it is reaped by init or
	// launchd once the holder exits.
	select {
	case <-h.exited:
		h.child.reap()
	case <-time.After(h.cfg.killWait):
		h.log.Printf("child %d did not exit after SIGKILL; leaving it unreaped", h.child.pid)
	}
	_ = h.ln.Close()
	h.removeOwnSocket()
	h.mu.Lock()
	h.attached = nil
	conns := make([]*conn, 0, len(h.conns))
	for c := range h.conns {
		conns = append(conns, c)
		c.closeWith(proto.DetachStopping, true)
	}
	h.mu.Unlock()
	for _, c := range conns {
		c.waitFlushed(time.Second)
	}
	_ = h.child.master.Close()
	h.log.Printf("stopped")
	close(h.done)
}

// removeOwnSocket unlinks the socket path only if it is still the socket
// this holder bound (another holder may have replaced a path we lost).
func (h *Holder) removeOwnSocket() {
	fi, err := os.Lstat(h.cfg.SocketPath)
	if err == nil && os.SameFile(fi, h.sockFI) {
		_ = os.Remove(h.cfg.SocketPath)
	}
}

// inputItem is input for the pty or, when sig is set, a signal for the
// child's process group. Both go through one queue so a signal never
// overtakes input sent before it.
type inputItem struct {
	data []byte
	sig  syscall.Signal
}

// inputLoop applies queued input and signals in order, so a child that
// doesn't read its input blocks only this goroutine, never a connection's
// control frames.
func (h *Holder) inputLoop() {
	for {
		select {
		case it := <-h.input:
			if it.sig != 0 {
				if err := h.child.signalGroup(it.sig); err != nil {
					h.log.Printf("signal %v: %v", it.sig, err)
				}
				continue
			}
			h.inputN.Add(-int64(len(it.data)))
			if _, err := h.child.master.Write(it.data); err != nil {
				h.log.Printf("write pty: %v", err)
			}
		case <-h.done:
			return
		}
	}
}

// queueInput hands input or a signal to inputLoop, or fails when too much is
// queued.
func (h *Holder) queueInput(it inputItem) error {
	if h.inputN.Add(int64(len(it.data))) > maxQueuedInput {
		h.inputN.Add(-int64(len(it.data)))
		return errors.New("input queue full")
	}
	select {
	case h.input <- it:
		return nil
	default:
		h.inputN.Add(-int64(len(it.data)))
		return errors.New("input queue full")
	}
}

// errorf formats a protocol error for a client.
func errorf(kind proto.Kind, format string, args ...any) proto.Error {
	return proto.Error{Kind: kind.String(), Message: fmt.Sprintf(format, args...)}
}
