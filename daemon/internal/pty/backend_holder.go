package pty

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// holderInputChunk bounds one input frame. The holder queues up to 1 MiB of
// input; a paste larger than one chunk goes out as several frames.
const holderInputChunk = 64 << 10

var (
	// holderStartTimeout bounds the wait for a new holder's socket.
	holderStartTimeout = 5 * time.Second
	// holderReattachTimeout bounds the retries after a dropped connection
	// when the holder may still be there.
	holderReattachTimeout = 3 * time.Second
	// holderConnWait is how long input waits for a reattach in progress.
	holderConnWait = 2 * time.Second
	// holderStopSafety is how long a stopped holder may take to go away
	// before the backend kills it and reports the child lost.
	holderStopSafety = 10 * time.Second
	// A connection that ends without delivering new output and within
	// holderStableConn of its attach was fruitless. Fruitless connections
	// in a row are reattached after an exponential backoff
	// (holderReattachBackoffMin doubling up to holderReattachBackoffMax),
	// and after holderReattachLimit of them the pane is given up: a holder
	// that fails every attach (undecodable frames, closing at once, slow
	// every time) must not drive a tight dial/attach/replay loop.
	holderStableConn         = 2 * time.Second
	holderReattachBackoffMin = 50 * time.Millisecond
	holderReattachBackoffMax = time.Second
	holderReattachLimit      = 8
	// killHolderProc ends a holder process the backend cannot drive;
	// replaceable in tests.
	killHolderProc = killHolderProcess
)

var errHolderDetached = errors.New("pane holder not attached")

// errHolderDetaching refuses a reattach after the daemon let the holder go.
var errHolderDetaching = errors.New("pane holder: detaching")

// holderDetacher is a connection that can say goodbye before closing
// (*client.Conn can). Closing without it also only detaches.
type holderDetacher interface{ Detach() error }

// Reasons finish is given for a holder that stopped or went away; after a
// stop of ours either is a clean end.
const (
	finishHolderStopped = "holder stopped"
	finishHolderGone    = "holder gone"
	finishStopTimedOut  = "stop timed out"
)

// holderBackend runs a pane's child under a reck-pane-holder: the holder
// owns the pty and the child, and this backend is its attached client.
//
// Output arrives as replay and output frames and is handed to the pane's
// read loop through a pipe, so the replay buffer and viewers work as with a
// daemon-held pty. A connection that ends without the holder stopping
// (detached{slow}, a broken socket) is reattached at once; the replay that
// follows is trimmed to the bytes not yet delivered, using the holder's
// byte counter, so nothing shows twice. Wait returns once the holder has
// reported the exit and gone away, so a wake can reuse the pane id (and
// with it the socket path) right after.
type holderBackend struct {
	paneID    string
	host      holderHost
	proc      holderProcess
	holderPid int // from the first hello; a reattach must find the same one
	childPid  int
	// version is the holder build from its hello (for /health).
	version string

	pr *io.PipeReader
	pw *io.PipeWriter

	finished   chan struct{}
	finishOnce sync.Once

	mu         sync.Mutex
	conn       holderConn
	connUp     chan struct{} // closed while conn is set
	cols, rows int           // last size asked for
	seen       uint64        // holder output bytes delivered to the reader
	exit       *proto.ExitStatus
	code       int
	stopping   bool // a stop was sent (by Kill/hibernate, or to collect an exit)
	final      bool // the stop is a close or delete, not a sleep
	meta       []byte
	metaDirty  bool // meta changed while no connection was up
	// metaPending is the meta waiting for the background sender (latest
	// wins); metaIdle is closed when that sender, if one runs, is done.
	metaPending []byte
	metaIdle    chan struct{}
	// detaching is set when the daemon lets the holder go on without it
	// (shutdown): a closed connection is then not reattached.
	detaching bool

	// adopted: a holder this daemon did not start, taken back after a
	// restart. Its process is known only by the pid in its hello, through
	// ref (nil where no safe handle exists).
	adopted bool
	ref     *holderRef
}

// startHolderBackend starts a holder for req, attaches, and sends meta right
// after the attach.
func startHolderBackend(host holderHost, req holderStartRequest, meta []byte) (*holderBackend, error) {
	proc, err := host.Start(req)
	if err != nil {
		return nil, err
	}
	// Ends the launcher start window once the holder is up (or the start
	// failed); see holder_launch.go.
	defer func() { proc.releaseStart() }()
	c, err := dialNewHolder(host, proc)
	for attempt := 1; err != nil && errors.Is(err, errHolderExitedEarly) && attempt <= holderStartRetries; attempt++ {
		r, ok := host.(holderRetrier)
		if !ok {
			break
		}
		failed := proc
		failed.releaseStart()
		next, rerr := r.retryStart(req, failed, attempt, err)
		if rerr != nil {
			if !errors.Is(rerr, errNoHolderRetry) {
				err = fmt.Errorf("%w; retry: %v", err, rerr)
			}
			break
		}
		proc = next
		c, err = dialNewHolder(host, proc)
	}
	if err != nil {
		killHolderProc(proc)
		return nil, err
	}
	hello := c.Hello()
	if proc.Pid > 0 && hello.Pid != proc.Pid {
		// Someone else serves this socket (a holder of the same pane id
		// that was already there): not ours to use or stop. Ours could not
		// bind and is ending; make sure it does.
		_ = c.Close()
		go killHolderProc(proc)
		return nil, fmt.Errorf("pane holder socket %s is served by pid %d, not the started holder %d", proc.Socket, hello.Pid, proc.Pid)
	}
	if err := hello.Compatible(); err != nil {
		abandonHolder(c, proc)
		return nil, err
	}
	if hello.State == nil || !holderChildGroupSafe(hello.State.ChildPid) {
		abandonHolder(c, proc)
		var pid int
		if hello.State != nil {
			pid = hello.State.ChildPid
		}
		return nil, fmt.Errorf("pane holder %s reported no usable child (pid %d)", proc.Socket, pid)
	}
	b := &holderBackend{
		paneID: req.PaneID, host: host, proc: proc,
		holderPid: hello.Pid, childPid: hello.State.ChildPid, version: hello.HolderVersion,
		finished: make(chan struct{}), connUp: make(chan struct{}),
		cols: req.Cols, rows: req.Rows, meta: meta,
	}
	b.pr, b.pw = io.Pipe()
	if err := b.attach(c, meta); err != nil {
		abandonHolder(c, proc)
		return nil, fmt.Errorf("attach pane holder: %w", err)
	}
	go b.run(c)
	return b, nil
}

// adoptHolderBackend takes over a running holder after a daemon restart:
// c is a connection to it whose hello the caller has checked. Nothing has
// been delivered yet, so the whole ring arrives as the replay. The holder's
// process is the pid from its hello (it is not a child of this daemon).
func adoptHolderBackend(host holderHost, sock string, c holderConn, paneID string, cols, rows int) (*holderBackend, error) {
	hello := c.Hello()
	if err := hello.Compatible(); err != nil {
		return nil, err
	}
	if hello.State == nil || !holderChildGroupSafe(hello.State.ChildPid) {
		var pid int
		if hello.State != nil {
			pid = hello.State.ChildPid
		}
		return nil, fmt.Errorf("pane holder %s reported no usable child (pid %d)", sock, pid)
	}
	proc := holderProcess{Socket: sock, Pid: hello.Pid}
	if n, ok := host.(holderUnitNamer); ok {
		proc.unit = n.unitFor(paneID) // so a close or sleep stops its scope
	}
	b := &holderBackend{
		paneID: paneID, host: host, proc: proc,
		holderPid: hello.Pid, childPid: hello.State.ChildPid, version: hello.HolderVersion,
		finished: make(chan struct{}), connUp: make(chan struct{}),
		cols: cols, rows: rows, adopted: true, ref: openHolderRef(hello.Pid),
	}
	b.pr, b.pw = io.Pipe()
	if err := b.attach(c, nil); err != nil {
		if b.ref != nil {
			b.ref.close()
		}
		return nil, fmt.Errorf("attach pane holder: %w", err)
	}
	go b.run(c)
	return b, nil
}

// holderRetrier is a host that can start a holder another way after the
// process it started exited before listening (execHolderHost: a scope
// that could not be created).
type holderRetrier interface {
	retryStart(req holderStartRequest, failed holderProcess, attempt int, cause error) (holderProcess, error)
}

// holderUnitNamer is a host that knows the scope a pane's holder runs in.
type holderUnitNamer interface {
	unitFor(paneID string) string
}

// holderEnder is a host that cleans up after a holder that ended (its
// systemd scope, its log); see execHolderHost.holderEnded.
type holderEnder interface {
	holderEnded(proc holderProcess, paneID string, final bool)
}

// holderStartRetries bounds the other ways retryStart may try.
const holderStartRetries = 2

var errHolderExitedEarly = errors.New("pane holder exited before listening")

// dialNewHolder waits for a just-started holder to listen. A process that
// exits first (a holder that failed, or a scope systemd-run could not
// create) ends the wait at once.
func dialNewHolder(host holderHost, proc holderProcess) (holderConn, error) {
	timeout := holderStartTimeout
	if proc.startTimeout > 0 {
		timeout = proc.startTimeout
	}
	deadline := time.Now().Add(timeout)
	early := proc.exitedEarly()
	for {
		c, err := host.Dial(proc.Socket)
		if err == nil {
			return c, nil
		}
		select {
		case <-early:
			return nil, fmt.Errorf("%w on %s%s", errHolderExitedEarly, proc.Socket, proc.earlyDetail())
		default:
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("pane holder not reachable at %s: %w", proc.Socket, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// abandonHolder ends a holder that a start cannot use. Stop is valid for
// every holder version; if it can't be sent (the connection is already
// broken), the process is killed instead, so it doesn't keep running with
// the pane id's socket and make the next start or wake fail.
func abandonHolder(c holderConn, proc holderProcess) {
	if err := c.Stop(0); err != nil {
		go killHolderProc(proc)
	}
	_ = c.Close()
}

// holderChildGroupSafe reports whether pid may be signalled as a process
// group: not init's, not the daemon's own group, not the daemon. The same
// guards as killGroupAsync, for a pid that came from a holder's hello.
func holderChildGroupSafe(pid int) bool {
	return pid > 1 && pid != syscall.Getpgrp() && pid != os.Getpid()
}

// killHolderProcess ends a holder this daemon started but cannot drive.
// SIGTERM acts like a stop frame. A holder the daemon is not the parent of
// (started through the launcher) is polled by pid until it is gone.
func killHolderProcess(proc holderProcess) {
	if proc.Pid <= 0 {
		return
	}
	if proc.Gone != nil {
		_ = syscall.Kill(proc.Pid, syscall.SIGTERM)
		select {
		case <-proc.Gone:
		case <-time.After(holderStopSafety):
			_ = syscall.Kill(proc.Pid, syscall.SIGKILL)
		}
		return
	}
	if !holderProcAlive(proc.Pid, proc.unit) {
		return
	}
	_ = syscall.Kill(proc.Pid, syscall.SIGTERM)
	deadline := time.Now().Add(holderStopSafety)
	for holderProcAlive(proc.Pid, proc.unit) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(proc.Pid, syscall.SIGKILL)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// holderProcAlive reports whether pid still looks like a holder we may
// signal: the same guards as for a child's group, and still the leader of
// its own process group, as every holder is (it runs setsid, or the
// launcher started it as a session leader). A pid that was recycled into
// some other process is almost never a group leader with that number. On
// Linux, a holder in a scope must also still be in that scope's cgroup,
// which a recycled pid is not.
func holderProcAlive(pid int, unit string) bool {
	if !holderChildGroupSafe(pid) {
		return false
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil || pgid != pid {
		return false
	}
	return unit == "" || inScope(pid, unit)
}

// inScope reports whether pid's cgroup is the scope unit (Linux; true
// elsewhere, where there are no scopes).
func inScope(pid int, unit string) bool {
	if runtime.GOOS != "linux" {
		return true
	}
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasSuffix(line, "/"+unit) {
			return true
		}
	}
	return false
}

// attach makes c the attached client and asks for the state that marks the
// end of the replay (see serve). Meta, if given, goes right after.
func (b *holderBackend) attach(c holderConn, meta []byte) error {
	if err := c.Attach(); err != nil {
		return err
	}
	if err := c.RequestState(); err != nil {
		return err
	}
	if meta != nil {
		if err := c.SetMeta(meta); err != nil {
			return err
		}
	}
	b.mu.Lock()
	if b.detaching {
		b.mu.Unlock()
		sayGoodbye(c)
		return errHolderDetaching
	}
	b.conn = c
	close(b.connUp)
	b.mu.Unlock()
	return nil
}

// sayGoodbye detaches c and closes it.
func sayGoodbye(c holderConn) {
	if d, ok := c.(holderDetacher); ok {
		_ = d.Detach()
		return
	}
	_ = c.Close()
}

func (b *holderBackend) isDetaching() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.detaching
}

// holderMetaWriteTimeout bounds a set-meta or detach write to a holder.
// A holder that stopped reading is then let go (its connection closed), so
// it can block neither a hook nor shutdown. Nanoseconds; atomic for tests.
var holderMetaWriteTimeoutNs atomic.Int64

func init() { holderMetaWriteTimeoutNs.Store(int64(2 * time.Second)) }

func holderMetaWriteTimeout() time.Duration { return time.Duration(holderMetaWriteTimeoutNs.Load()) }

// boundedSend runs send on c and closes c if it does not return within
// holderMetaWriteTimeout, which ends a write stuck on a full socket.
func boundedSend(c holderConn, send func() error) error {
	done := make(chan error, 1)
	go func() { done <- send() }()
	timer := time.NewTimer(holderMetaWriteTimeout())
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		_ = c.Close()
		return errors.New("pane holder: write timed out")
	}
}

// detach lets the holder, the child and its jobs go on without this daemon
// (shutdown; phase 4 of docs/plans/chats-survive-daemon-restart.md). meta,
// the pane's final snapshot, goes out first, then a detach frame; nothing
// is stopped (stopping stays unset, so the scope is left alone), and the
// connection is not reattached. Wait does not return afterwards: the pane
// stays as it is until the daemon exits. The output side ends with EOF, so
// the pane's read loop stops quietly.
func (b *holderBackend) detach(meta []byte) {
	if b.markDetaching(meta) {
		b.finishDetach()
	}
}

// markDetaching records the final meta and stops every other meta write;
// false if the backend was already detaching.
func (b *holderBackend) markDetaching(meta []byte) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.detaching {
		return false
	}
	b.detaching = true
	b.metaPending = nil
	if meta != nil {
		b.meta = append([]byte(nil), meta...)
		b.metaDirty = true
	}
	return true
}

// finishDetach sends the final meta and the detach frame, each write
// bounded. With no connection up (a reconnect in progress) the meta stays
// stored: the reconnect sends it first, then detaches, and so does a dial
// made here.
func (b *holderBackend) finishDetach() {
	b.mu.Lock()
	c, idle := b.conn, b.metaIdle
	b.mu.Unlock()
	if idle != nil {
		select {
		case <-idle:
		case <-time.After(holderMetaWriteTimeout()):
		}
	}
	sent := false
	if c != nil {
		b.mu.Lock()
		meta, dirty := b.meta, b.metaDirty
		b.metaDirty = false
		b.mu.Unlock()
		err := boundedSend(c, func() error {
			if dirty && meta != nil {
				if err := c.SetMeta(meta); err != nil {
					return err
				}
			}
			if d, ok := c.(holderDetacher); ok {
				return d.Detach()
			}
			return c.Close()
		})
		sent = err == nil
		if !sent && dirty {
			b.mu.Lock()
			b.metaDirty = true
			b.mu.Unlock()
		}
	}
	if !sent {
		b.flushDetached()
	}
	_ = b.pw.Close()
}

// flushDetached dials the holder once more to hand it the stored final
// meta (attach sends it, then says goodbye because we are detaching).
func (b *holderBackend) flushDetached() {
	b.mu.Lock()
	dirty := b.metaDirty
	b.mu.Unlock()
	if !dirty {
		return
	}
	deadline := time.Now().Add(holderMetaWriteTimeout())
	for {
		c, err := b.host.Dial(b.proc.Socket)
		if err == nil {
			if c.Hello().Pid != b.holderPid {
				_ = c.Close()
				return
			}
			b.mu.Lock()
			meta, dirty := b.meta, b.metaDirty
			b.metaDirty = false
			b.mu.Unlock()
			if !dirty {
				_ = c.Close()
				return // a reconnect delivered it meanwhile
			}
			_ = boundedSend(c, func() error { return b.attach(c, meta) })
			return
		}
		if holderAbsent(err) || time.Now().After(deadline) {
			slog.Warn("pane holder: final meta not delivered at shutdown", "pane_id", b.paneID, "err", err)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (b *holderBackend) dropConn(c holderConn) {
	_ = c.Close()
	b.mu.Lock()
	if b.conn == c {
		b.conn = nil
		b.connUp = make(chan struct{})
	}
	b.mu.Unlock()
}

// run serves connections until the holder is gone.
func (b *holderBackend) run(c holderConn) {
	fruitless := 0
	for {
		before, began := b.seenBytes(), time.Now()
		reason, err := b.serve(c)
		b.dropConn(c)
		switch reason {
		case proto.DetachStopping:
			b.finish(finishHolderStopped)
			return
		case proto.DetachReplaced:
			// Another client owns the holder now; it is not ours to stop.
			slog.Warn("pane holder: another client attached, giving the pane up", "pane_id", b.paneID)
			b.finish("replaced")
			return
		}
		if b.isDetaching() {
			// We let it go on purpose (shutdown): no reattach.
			return
		}
		if b.seenBytes() > before || time.Since(began) >= holderStableConn {
			fruitless = 0
		} else {
			fruitless++
		}
		if fruitless > holderReattachLimit {
			slog.Warn("pane holder: every reattach fails at once, giving the pane up",
				"pane_id", b.paneID, "attempts", fruitless, "reason", reason, "err", err)
			b.finish("reattach loop")
			return
		}
		if fruitless <= 1 && reason != proto.DetachSlow {
			slog.Warn("pane holder: connection lost, reattaching", "pane_id", b.paneID, "err", err)
		}
		if fruitless > 0 && !b.backoff(fruitless) {
			return
		}
		next, rerr := b.reattach()
		if b.isDetaching() {
			return
		}
		if rerr != nil {
			slog.Warn("pane holder: gone", "pane_id", b.paneID, "err", rerr)
			b.finish(finishHolderGone)
			return
		}
		c = next
	}
}

// backoff waits before the n-th fruitless reattach in a row. It reports
// false if the backend finished meanwhile (a stop timed out).
func (b *holderBackend) backoff(n int) bool {
	d := holderReattachBackoffMin
	for i := 1; i < n && d < holderReattachBackoffMax; i++ {
		d *= 2
	}
	d = min(d, holderReattachBackoffMax)
	select {
	case <-time.After(d):
		return true
	case <-b.finished:
		return false
	}
}

func (b *holderBackend) seenBytes() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seen
}

// reattach dials the same holder again and attaches.
func (b *holderBackend) reattach() (holderConn, error) {
	deadline := time.Now().Add(holderReattachTimeout)
	for {
		c, err := b.host.Dial(b.proc.Socket)
		if err == nil {
			if pid := c.Hello().Pid; pid != b.holderPid {
				_ = c.Close()
				return nil, fmt.Errorf("socket now served by pid %d, not holder %d", pid, b.holderPid)
			}
			b.mu.Lock()
			var meta []byte
			if b.metaDirty {
				meta, b.metaDirty = b.meta, false
			}
			b.mu.Unlock()
			if err := b.attach(c, meta); err != nil {
				_ = c.Close()
				return nil, err
			}
			return c, nil
		}
		if holderAbsent(err) || time.Now().After(deadline) {
			return nil, err
		}
		select {
		case <-b.proc.Gone:
			return nil, err
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// holderAbsent reports a dial error that means nothing listens there.
func holderAbsent(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ENOENT) || errors.Is(err, os.ErrNotExist)
}

// serve reads one connection's frames until it ends. It returns the
// detached reason, or "" with the error for a connection that just broke.
//
// After attach the holder sends one replay (its ring), then output frames,
// and answers the state request in order with them. Every output frame after
// the replay is new; the replay's end sits at the state's total_bytes minus
// the output bytes that arrived before the state. Output and an exit that
// arrive before the state are held until the replay has been trimmed. An
// exit still held when the connection ends (detached{stopping} came before
// the state) is recorded, so the child's status is not lost.
func (b *holderBackend) serve(c holderConn) (string, error) {
	var (
		replay      []byte
		gotReplay   bool
		live        bool
		held        [][]byte
		heldN       uint64
		pendingExit *proto.ExitStatus
	)
	defer func() {
		if pendingExit != nil {
			b.recordExit(*pendingExit)
		}
	}()
	for {
		f, err := c.Next()
		if err != nil {
			return "", err
		}
		switch f.Kind {
		case proto.KindReplay:
			replay, gotReplay = f.Payload, true
		case proto.KindOutput:
			if live {
				b.deliver(f.Payload)
			} else {
				held = append(held, f.Payload)
				heldN += uint64(len(f.Payload))
			}
		case proto.KindState:
			if live || !gotReplay {
				continue
			}
			var st proto.State
			if err := proto.DecodeJSON(f.Payload, &st); err != nil {
				return "", fmt.Errorf("decode state: %w", err)
			}
			b.catchUp(c, replay, st, heldN)
			for _, p := range held {
				b.deliver(p)
			}
			held, replay, live = nil, nil, true
			if pendingExit != nil {
				b.exited(c, *pendingExit)
				pendingExit = nil
			}
		case proto.KindExit:
			var st proto.ExitStatus
			if err := proto.DecodeJSON(f.Payload, &st); err != nil {
				return "", fmt.Errorf("decode exit: %w", err)
			}
			if live {
				b.exited(c, st)
			} else {
				pendingExit = &st
			}
		case proto.KindDetached:
			var d proto.Detached
			_ = proto.DecodeJSON(f.Payload, &d)
			return d.Reason, nil
		case proto.KindError:
			var e proto.Error
			_ = proto.DecodeJSON(f.Payload, &e)
			slog.Warn("pane holder: request rejected", "pane_id", b.paneID, "kind", e.Kind, "msg", e.Message)
		}
	}
}

// catchUp delivers the part of the replay not delivered before, and puts
// back a size that was changed while no connection was up.
func (b *holderBackend) catchUp(c holderConn, replay []byte, st proto.State, heldN uint64) {
	end := st.TotalBytes - min(heldN, st.TotalBytes) // holder total at the replay's end
	b.mu.Lock()
	seen, cols, rows := b.seen, b.cols, b.rows
	b.mu.Unlock()
	if end > seen {
		n := end - seen
		if n > uint64(len(replay)) {
			// An adopted holder's first replay starts wherever its ring
			// does: older output was never ours to lose.
			if seen > 0 || !b.adopted {
				slog.Warn("pane holder: output lost while detached", "pane_id", b.paneID, "bytes", n-uint64(len(replay)))
			}
			n = uint64(len(replay))
		}
		b.write(replay[uint64(len(replay))-n:])
		b.mu.Lock()
		b.seen = end
		b.mu.Unlock()
	}
	if cols > 0 && rows > 0 && (st.Cols != cols || st.Rows != rows) {
		_ = c.Resize(cols, rows)
	}
}

func (b *holderBackend) deliver(p []byte) {
	b.write(p)
	b.mu.Lock()
	b.seen += uint64(len(p))
	b.mu.Unlock()
}

// write hands output to the pane's read loop. It blocks until read, which
// is what makes a slow reader show up as detached{slow} at the holder.
func (b *holderBackend) write(p []byte) {
	if len(p) > 0 {
		_, _ = b.pw.Write(p)
	}
}

// exited records the child's exit status and collects it: the holder is
// told to stop, which ends what is left of the child's session and makes
// the holder go away.
func (b *holderBackend) exited(c holderConn, st proto.ExitStatus) {
	b.recordExit(st)
	b.stop(c)
}

// recordExit keeps the first exit status the holder reports.
func (b *holderBackend) recordExit(st proto.ExitStatus) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.exit == nil {
		b.exit = &st
		b.code = st.Code
		if st.Signal != 0 {
			b.code = -1
		}
	}
}

// stop sends the holder its stop frame once, on c or on a fresh connection.
func (b *holderBackend) stop(c holderConn) {
	b.mu.Lock()
	if b.stopping {
		b.mu.Unlock()
		return
	}
	b.stopping = true
	if c == nil {
		c = b.conn
	}
	b.mu.Unlock()
	go b.stopSafety()
	if c != nil && c.Stop(0) == nil {
		return
	}
	// No usable connection (reattach in progress): stop is valid on any
	// connection, attached or not.
	go func() {
		fc, err := b.host.Dial(b.proc.Socket)
		if err != nil {
			return // gone already, or the safety timer will see to it
		}
		_ = fc.Stop(0)
		_ = fc.Close()
	}()
}

// stopSafety kills a holder that did not go away after its stop.
func (b *holderBackend) stopSafety() {
	select {
	case <-b.finished:
	case <-time.After(holderStopSafety):
		slog.Warn("pane holder: did not stop in time, killing it", "pane_id", b.paneID)
		b.forceKill()
		b.finish(finishStopTimedOut)
	}
}

// finish ends the backend. Without an exit status from the holder the
// child's fate is unknown: the output stream then ends with an error (shown
// to viewers) instead of a clean EOF, unless we had asked the holder to stop
// and it then stopped or went away, which is the end we asked for.
func (b *holderBackend) finish(why string) {
	b.finishOnce.Do(func() {
		b.mu.Lock()
		unknown := b.exit == nil
		if unknown {
			b.code = -1
		}
		asked := b.stopping && (why == finishHolderStopped || why == finishHolderGone)
		ended := b.stopping && (asked || why == finishStopTimedOut)
		final := b.final
		b.mu.Unlock()
		slog.Debug("pane holder: done", "pane_id", b.paneID, "why", why)
		if b.ref != nil {
			b.ref.close()
		}
		// Cleanup (the scope, the log) before Wait returns, so a wake that
		// reuses the pane id and unit name can't race it. Not after a
		// replace or a give-up: the holder may still run.
		if e, ok := b.host.(holderEnder); ok && ended {
			e.holderEnded(b.proc, b.paneID, final)
		}
		if unknown && !asked {
			_ = b.pw.CloseWithError(fmt.Errorf("pane holder: %s", why))
		} else {
			_ = b.pw.Close()
		}
		close(b.finished)
	})
}

func (b *holderBackend) Read(p []byte) (int, error) { return b.pr.Read(p) }

func (b *holderBackend) Pid() int { return b.childPid }

// Wait returns the child's exit code once the holder has gone away.
func (b *holderBackend) Wait() int {
	<-b.finished
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.code
}

// waitConn returns the attached connection, waiting up to holderConnWait
// for a reattach in progress.
func (b *holderBackend) waitConn() holderConn {
	timer := time.NewTimer(holderConnWait)
	defer timer.Stop()
	for {
		b.mu.Lock()
		c, up := b.conn, b.connUp
		b.mu.Unlock()
		if c != nil {
			return c
		}
		select {
		case <-up:
		case <-b.finished:
			return nil
		case <-timer.C:
			return nil
		}
	}
}

func (b *holderBackend) Write(p []byte) (int, error) {
	select {
	case <-b.finished:
		return 0, io.ErrClosedPipe
	default:
	}
	c := b.waitConn()
	if c == nil {
		return 0, errHolderDetached
	}
	for off := 0; off < len(p); off += holderInputChunk {
		end := min(off+holderInputChunk, len(p))
		if err := c.Input(p[off:end]); err != nil {
			return off, err
		}
	}
	return len(p), nil
}

// Resize records the size and sends it; a size set while reattaching is
// sent once attached again.
func (b *holderBackend) Resize(cols, rows int) error {
	b.mu.Lock()
	b.cols, b.rows = cols, rows
	c := b.conn
	b.mu.Unlock()
	if c == nil {
		return nil
	}
	return c.Resize(cols, rows)
}

// Signal sends sig to the child's process group, in order after earlier
// input (SIGTERM and SIGKILL at once; see the holder protocol doc).
func (b *holderBackend) Signal(sig syscall.Signal) error {
	c := b.waitConn()
	if c == nil {
		return errHolderDetached
	}
	return c.Signal(sig)
}

// SetMeta replaces the opaque pane metadata the holder keeps for a later
// reattach (phase 4 pushes it on every session or agent-state change). It
// never blocks: a background sender writes it, the latest meta winning over
// one not yet sent. A meta set while no connection is up is sent first on
// the next attach.
func (b *holderBackend) SetMeta(meta []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.detaching {
		return nil // the detach sends the final meta
	}
	b.meta = append([]byte(nil), meta...)
	if b.conn == nil {
		b.metaDirty = true
		return nil
	}
	b.metaPending = b.meta
	if b.metaIdle == nil {
		idle := make(chan struct{})
		b.metaIdle = idle
		go b.sendMetaLoop(idle)
	}
	return nil
}

// sendMetaLoop writes pending metas until there is none.
func (b *holderBackend) sendMetaLoop(idle chan struct{}) {
	for {
		b.mu.Lock()
		meta, c := b.metaPending, b.conn
		b.metaPending = nil
		if meta == nil || c == nil || b.detaching {
			if meta != nil && c == nil {
				b.metaDirty = true
			}
			b.metaIdle = nil
			b.mu.Unlock()
			close(idle)
			return
		}
		b.mu.Unlock()
		if err := boundedSend(c, func() error { return c.SetMeta(meta) }); err != nil {
			slog.Debug("pane holder: set-meta", "pane_id", b.paneID, "err", err)
			b.mu.Lock()
			if b.metaPending == nil {
				b.metaDirty = true // sent again on the next attach
			}
			b.mu.Unlock()
		}
	}
}

// prepareStop never refuses: the holder stops the child's whole session
// itself (SIGTERM, SIGKILL after its grace, reap).
// strict is how Hibernate asks; Kill (close, delete) does not, which makes
// the end final for holderEnded.
func (b *holderBackend) prepareStop(strict bool) (func(), error) {
	return func() {
		if !strict {
			b.mu.Lock()
			b.final = true
			b.mu.Unlock()
		}
		b.stop(nil)
	}, nil
}

// forceKill is the last resort: SIGKILL the child's group while the holder
// still reserves its pid, then the holder process. An adopted holder (taken
// back after a restart) is reached through its pidfd while it is still
// there. For a holder this daemon is not the parent of (started through
// the launcher), the pid from its hello stands in, checked to still be a
// group leader.
func (b *holderBackend) forceKill() {
	if b.adopted && b.ref != nil {
		if b.ref.signal(0) != nil {
			return // gone
		}
		if holderChildGroupSafe(b.childPid) {
			_ = syscall.Kill(-b.childPid, syscall.SIGKILL)
		}
		_ = b.ref.signal(syscall.SIGKILL)
		return
	}
	pid := b.proc.Pid
	var alive bool
	if b.proc.Gone != nil {
		select {
		case <-b.proc.Gone:
		default:
			alive = true
		}
	} else {
		pid = b.holderPid
		alive = holderProcAlive(pid, b.proc.unit)
	}
	if alive && holderChildGroupSafe(b.childPid) {
		_ = syscall.Kill(-b.childPid, syscall.SIGKILL)
	}
	if alive && pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}
