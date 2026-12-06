package pty

import (
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// fakeHolder simulates one reck-pane-holder in memory: a ring of output, an
// exit status, one attached connection. It answers the frames the holder
// backend sends the way the real holder does (see
// docs/reference/pane-holder-protocol.md), so the backend can be tested on
// any OS without a pty or a process.
type fakeHolder struct {
	t   *testing.T
	pid int

	mu       sync.Mutex
	ring     []byte
	ringMax  int
	total    uint64
	exit     *proto.ExitStatus
	attached *fakeHolderConn
	conns    []*fakeHolderConn
	meta     []byte
	cols     int
	rows     int
	inputs   []byte
	signals  []syscall.Signal
	stops    int
	stopped  bool
	calls    []string // client→holder frame names, all conns, in order
	// stopExit is the status a stop produces while the child still runs.
	stopExit proto.ExitStatus

	// Misbehaviour, for the backend's defences.
	badState     bool  // answer state? with an undecodable payload
	slowOnAttach bool  // drop every client as slow right after its replay
	childPid     int   // hello/state child_pid; 0 means pid+1
	stopErr      error // Stop fails (a broken connection)
	// stopBeforeState: a stop from another client lands between attach and
	// the state reply, so detached{stopping} arrives instead of the state.
	stopBeforeState bool
	// helloMajor, when set, is the protocol major the hello claims.
	helloMajor int
	// metaGate, when set, holds every set-meta until it is closed (a
	// holder that stopped reading).
	metaGate chan struct{}
	// dialDelay is how long each dial takes; dialBlocked makes dials fail
	// as a holder that doesn't answer would (not as an absent one).
	dialDelay   time.Duration
	dialBlocked bool
	// startedMs is the state's started_unix_ms (when the holder started).
	startedMs int64
	// version is the holder build its hello reports; "" is "fake".
	version string
}

// fakeHolderPid is above every OS's pid limit, so a backend that signals a
// fake holder's pid (forceKill, killHolderProcess) can never reach a real
// process.
const fakeHolderPid = 1<<30 + 4242

func newFakeHolder(t *testing.T) *fakeHolder {
	return &fakeHolder{t: t, pid: fakeHolderPid, ringMax: 1 << 20, cols: 80, rows: 24, startedMs: time.Now().UnixMilli(),
		stopExit: proto.ExitStatus{Code: -1, Signal: int(syscall.SIGTERM)}}
}

// emit is the child writing to its pty.
func (h *fakeHolder) emit(s string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ring = append(h.ring, s...)
	if len(h.ring) > h.ringMax {
		h.ring = h.ring[len(h.ring)-h.ringMax:]
	}
	h.total += uint64(len(s))
	if a := h.attached; a != nil {
		a.push(proto.KindOutput, []byte(s))
	}
}

// exitWith is the child exiting on its own.
func (h *fakeHolder) exitWith(code int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.exitLocked(proto.ExitStatus{Code: code})
}

func (h *fakeHolder) exitLocked(st proto.ExitStatus) {
	if h.exit != nil {
		return
	}
	h.exit = &st
	if a := h.attached; a != nil {
		a.pushJSON(proto.KindExit, st)
	}
}

// dropSlow is the holder dropping a client that fell behind.
func (h *fakeHolder) dropSlow() { h.detachAttached(proto.DetachSlow) }

// replace is another client attaching in our place.
func (h *fakeHolder) replace() { h.detachAttached(proto.DetachReplaced) }

func (h *fakeHolder) detachAttached(reason string) {
	h.mu.Lock()
	a := h.attached
	h.attached = nil
	h.mu.Unlock()
	if a != nil {
		a.pushJSON(proto.KindDetached, proto.Detached{Reason: reason})
		a.hangUp()
	}
}

// crashConn closes the attached connection without a detached frame, as a
// broken socket would.
func (h *fakeHolder) crashConn() {
	h.mu.Lock()
	a := h.attached
	h.attached = nil
	h.mu.Unlock()
	if a != nil {
		a.hangUp()
	}
}

func (h *fakeHolder) stateLocked() proto.State {
	child := h.childPid
	if child == 0 {
		child = h.pid + 1
	}
	st := proto.State{ChildPid: child, Running: h.exit == nil, Exit: h.exit,
		Cols: h.cols, Rows: h.rows, Attached: h.attached != nil, Meta: h.meta,
		BufferedBytes: len(h.ring), TotalBytes: h.total, StartedUnixMs: h.startedMs}
	return st
}

func (h *fakeHolder) count(name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, c := range h.calls {
		if c == name {
			n++
		}
	}
	return n
}

func (h *fakeHolder) record(name string) {
	h.calls = append(h.calls, name)
}

func (h *fakeHolder) snapshot() (calls []string, inputs string, meta []byte, stops int, signals []syscall.Signal, cols, rows int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.calls...), string(h.inputs), append([]byte(nil), h.meta...),
		h.stops, append([]syscall.Signal(nil), h.signals...), h.cols, h.rows
}

// dial opens a new connection, as client.Dial does, hello included.
func (h *fakeHolder) dial() (holderConn, error) {
	h.mu.Lock()
	delay := h.dialDelay
	h.mu.Unlock()
	time.Sleep(delay)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dialBlocked {
		return nil, errors.New("fake holder: dial timed out")
	}
	if h.stopped {
		return nil, &net.OpError{Op: "dial", Net: "unix", Err: syscall.ECONNREFUSED}
	}
	st := h.stateLocked()
	major := proto.Major
	if h.helloMajor != 0 {
		major = h.helloMajor
	}
	c := &fakeHolderConn{h: h, frames: make(chan proto.Frame, 1024), closed: make(chan struct{}),
		hello: proto.Hello{ProtoMajor: major, ProtoMinor: proto.Minor, HolderVersion: h.helloVersion(), Pid: h.pid, State: &st}}
	h.conns = append(h.conns, c)
	return c, nil
}

func (h *fakeHolder) helloVersion() string {
	if h.version == "" {
		return "fake"
	}
	return h.version
}

type fakeHolderConn struct {
	h      *fakeHolder
	hello  proto.Hello
	frames chan proto.Frame
	closed chan struct{}
	once   sync.Once

	pmu    sync.Mutex
	isHung bool
}

func (c *fakeHolderConn) push(kind proto.Kind, payload []byte) {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	if c.isHung {
		return // the holder has closed its end
	}
	select {
	case c.frames <- proto.Frame{Kind: kind, Payload: append([]byte(nil), payload...)}:
	case <-c.closed:
	}
}

func (c *fakeHolderConn) pushJSON(kind proto.Kind, v any) {
	b, _ := proto.EncodeJSON(v)
	c.push(kind, b)
}

// hangUp is the holder closing its end: queued frames still arrive, then EOF.
func (c *fakeHolderConn) hangUp() {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	if !c.isHung {
		c.isHung = true
		close(c.frames)
	}
}

func (c *fakeHolderConn) Hello() proto.Hello { return c.hello }

func (c *fakeHolderConn) attachedLocked() bool { return c.h.attached == c }

func (c *fakeHolderConn) Attach() error {
	h := c.h
	h.mu.Lock()
	defer h.mu.Unlock()
	h.record("attach")
	if old := h.attached; old != nil && old != c {
		old.pushJSON(proto.KindDetached, proto.Detached{Reason: proto.DetachReplaced})
		old.hangUp()
	}
	h.attached = c
	c.push(proto.KindReplay, h.ring)
	if h.exit != nil {
		c.pushJSON(proto.KindExit, *h.exit)
	}
	if h.slowOnAttach {
		h.attached = nil
		c.pushJSON(proto.KindDetached, proto.Detached{Reason: proto.DetachSlow})
		c.hangUp()
	}
	return nil
}

func (c *fakeHolderConn) Input(p []byte) error {
	h := c.h
	h.mu.Lock()
	defer h.mu.Unlock()
	h.record("input")
	if !c.attachedLocked() {
		c.pushJSON(proto.KindError, proto.Error{Message: "not attached"})
		return nil
	}
	h.inputs = append(h.inputs, p...)
	return nil
}

func (c *fakeHolderConn) Resize(cols, rows int) error {
	h := c.h
	h.mu.Lock()
	defer h.mu.Unlock()
	h.record("resize")
	if c.attachedLocked() {
		h.cols, h.rows = cols, rows
	}
	return nil
}

func (c *fakeHolderConn) Signal(sig syscall.Signal) error {
	h := c.h
	h.mu.Lock()
	defer h.mu.Unlock()
	h.record("signal")
	if c.attachedLocked() {
		h.signals = append(h.signals, sig)
	}
	return nil
}

func (c *fakeHolderConn) SetMeta(meta []byte) error {
	h := c.h
	h.mu.Lock()
	gate := h.metaGate
	h.mu.Unlock()
	if gate != nil {
		select {
		case <-gate:
		case <-c.closed:
			return net.ErrClosed
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.record("set-meta")
	if c.attachedLocked() {
		h.meta = append([]byte(nil), meta...)
	}
	return nil
}

func (c *fakeHolderConn) RequestState() error {
	h := c.h
	h.mu.Lock()
	defer h.mu.Unlock()
	h.record("state?")
	if h.stopBeforeState {
		h.stopped = true
		h.attached = nil
		c.pushJSON(proto.KindDetached, proto.Detached{Reason: proto.DetachStopping})
		c.hangUp()
		return nil
	}
	if h.badState {
		c.push(proto.KindState, []byte("{not json"))
		return nil
	}
	c.pushJSON(proto.KindState, h.stateLocked())
	return nil
}

// Stop ends the child (if running), tells the attached client its exit,
// then sends everyone detached{stopping} and closes, as the holder does.
func (c *fakeHolderConn) Stop(time.Duration) error {
	h := c.h
	h.mu.Lock()
	h.record("stop")
	h.stops++
	if h.stopErr != nil {
		h.mu.Unlock()
		return h.stopErr
	}
	if h.stopped {
		h.mu.Unlock()
		return nil
	}
	h.exitLocked(h.stopExit)
	h.stopped = true
	h.attached = nil
	conns := append([]*fakeHolderConn(nil), h.conns...)
	h.mu.Unlock()
	for _, x := range conns {
		x.pushJSON(proto.KindDetached, proto.Detached{Reason: proto.DetachStopping})
		x.hangUp()
	}
	return nil
}

// Detach is the client leaving: the holder lets it go and keeps running.
func (c *fakeHolderConn) Detach() error {
	h := c.h
	h.mu.Lock()
	h.record("detach")
	if h.attached == c {
		h.attached = nil
	}
	h.mu.Unlock()
	c.hangUp()
	return c.Close()
}

func (c *fakeHolderConn) Next() (proto.Frame, error) {
	select {
	case f, ok := <-c.frames:
		if !ok {
			return proto.Frame{}, io.EOF
		}
		return f, nil
	case <-c.closed:
		return proto.Frame{}, net.ErrClosed
	}
}

func (c *fakeHolderConn) Close() error {
	c.once.Do(func() {
		close(c.closed)
		h := c.h
		h.mu.Lock()
		if h.attached == c {
			h.attached = nil
		}
		h.mu.Unlock()
	})
	return nil
}

// fakeHolderHost hands out fakeHolders, one per Start, and records requests.
type fakeHolderHost struct {
	mu       sync.Mutex
	holders  map[string]*fakeHolder
	starts   []holderStartRequest
	startErr error
	onStart  func(h *fakeHolder) // e.g. emit startup output
	t        *testing.T
	removed  []string // sockets removed as stale
	ended    []string // holderEnded calls: "<pane id> <unit> final=<bool>"
	spool    string   // spool dir; "" has none (see holder_spool_test.go)
	// version is the build of the holders Start makes ("" is "fake");
	// current, when set, is the build buildVersion reports instead
	// (holder_upgrade_test.go).
	version, current string
}

// buildVersion is the build new holders start on (holderBuildReporter).
func (f *fakeHolderHost) buildVersion() (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.current != "":
		return f.current, nil
	case f.version != "":
		return f.version, nil
	}
	return "fake", nil
}

// unitFor names the scope a holder for paneID would run in.
func (f *fakeHolderHost) unitFor(paneID string) string { return "fake-" + paneID + ".scope" }

// holderEnded records the cleanup execHolderHost would do.
func (f *fakeHolderHost) holderEnded(proc holderProcess, paneID string, final bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ended = append(f.ended, fmt.Sprintf("%s %s final=%v", paneID, proc.unit, final))
}

func (f *fakeHolderHost) endedCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.ended...)
}

func newFakeHolderHost(t *testing.T) *fakeHolderHost {
	return &fakeHolderHost{t: t, holders: map[string]*fakeHolder{}}
}

func (f *fakeHolderHost) Start(req holderStartRequest) (holderProcess, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, req)
	if f.startErr != nil {
		return holderProcess{}, f.startErr
	}
	h := newFakeHolder(f.t)
	h.version = f.version
	sock := "/fake/" + req.PaneID + ".sock"
	f.holders[sock] = h
	if f.onStart != nil {
		f.onStart(h)
	}
	return holderProcess{Socket: sock, Pid: h.pid}, nil
}

func (f *fakeHolderHost) Dial(sock string) (holderConn, error) {
	f.mu.Lock()
	h := f.holders[sock]
	f.mu.Unlock()
	if h == nil {
		return nil, errors.New("no such holder: " + sock)
	}
	return h.dial()
}

func (f *fakeHolderHost) holder(t *testing.T, paneID string) *fakeHolder {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	h := f.holders["/fake/"+paneID+".sock"]
	if h == nil {
		t.Fatalf("no holder started for pane %s", paneID)
	}
	return h
}

func (f *fakeHolderHost) startRequests() []holderStartRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]holderStartRequest(nil), f.starts...)
}

// waitFor polls cond until it holds or d passes.
func waitFor(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
