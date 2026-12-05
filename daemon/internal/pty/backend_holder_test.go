package pty

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// outputSink drains a backend's output the way Pane.readLoop does.
type outputSink struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	done chan struct{}
}

func drain(b paneBackend) *outputSink {
	s := &outputSink{done: make(chan struct{})}
	go func() {
		defer close(s.done)
		p := make([]byte, 4096)
		for {
			n, err := b.Read(p)
			s.mu.Lock()
			s.buf.Write(p[:n])
			s.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	return s
}

func (s *outputSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *outputSink) waitFor(t *testing.T, want string) {
	t.Helper()
	waitFor(t, 3*time.Second, "output "+jsonQuote(want)+" (have "+jsonQuote(s.String())+")", func() bool {
		return strings.Contains(s.String(), want)
	})
}

func jsonQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

func startFakeBackend(t *testing.T, onStart func(*fakeHolder)) (*holderBackend, *fakeHolder, *fakeHolderHost) {
	t.Helper()
	host := newFakeHolderHost(t)
	host.onStart = onStart
	b, err := startHolderBackend(host, holderStartRequest{PaneID: "p_fake", Argv: []string{"claude"}, Cols: 80, Rows: 24}, []byte(`{"v":1}`))
	if err != nil {
		t.Fatalf("startHolderBackend: %v", err)
	}
	t.Cleanup(func() {
		if stop, err := b.prepareStop(false); err == nil {
			stop()
		}
	})
	return b, host.holder(t, "p_fake"), host
}

func waitCode(t *testing.T, b paneBackend) int {
	t.Helper()
	ch := make(chan int, 1)
	go func() { ch <- b.Wait() }()
	select {
	case c := <-ch:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("Wait did not return")
		return 0
	}
}

// The first attach is followed at once by set-meta, before anything else is
// sent, so a daemon that dies right after starting a pane still leaves the
// holder knowing whose pane it is.
func TestHolderBackend_firstAttachSendsMetaFirst(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	calls, _, meta, _, _, _, _ := h.snapshot()
	if len(calls) < 3 || calls[0] != "attach" || calls[1] != "state?" || calls[2] != "set-meta" {
		t.Fatalf("calls = %v, want attach, state?, set-meta first", calls)
	}
	if string(meta) != `{"v":1}` {
		t.Fatalf("meta = %q", meta)
	}
	if b.Pid() != h.pid+1 {
		t.Fatalf("Pid = %d, want the child pid %d", b.Pid(), h.pid+1)
	}
}

// Output written before the first attach (in the ring) and after it both
// reach the reader, once each.
func TestHolderBackend_streamsReplayThenOutput(t *testing.T) {
	b, h, _ := startFakeBackend(t, func(h *fakeHolder) { h.emit("early|") })
	out := drain(b)
	h.emit("late|")
	out.waitFor(t, "early|late|")
	if got := out.String(); got != "early|late|" {
		t.Fatalf("output = %q", got)
	}
}

func TestHolderBackend_inputResizeSignal(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	if n, err := b.Write([]byte("hello\r")); err != nil || n != 6 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if err := b.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	if err := b.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	_, in, _, _, sigs, cols, rows := h.snapshot()
	if in != "hello\r" || cols != 120 || rows != 40 || len(sigs) != 1 || sigs[0] != syscall.SIGINT {
		t.Fatalf("holder saw input %q, size %dx%d, signals %v", in, cols, rows, sigs)
	}
}

// Large input is split into frames the holder accepts.
func TestHolderBackend_largeInputIsChunked(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	big := bytes.Repeat([]byte("x"), 3*holderInputChunk+5)
	if n, err := b.Write(big); err != nil || n != len(big) {
		t.Fatalf("Write = %d, %v", n, err)
	}
	calls, in, _, _, _, _, _ := h.snapshot()
	inputs := 0
	for _, c := range calls {
		if c == "input" {
			inputs++
		}
	}
	if in != string(big) || inputs != 4 {
		t.Fatalf("got %d bytes in %d frames, want %d in 4", len(in), inputs, len(big))
	}
}

// The child exiting on its own: Wait returns its code, the daemon collects
// the status by stopping the holder, and the output stream ends.
func TestHolderBackend_childExitIsCollected(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	out := drain(b)
	h.emit("bye")
	h.exitWith(3)
	if code := waitCode(t, b); code != 3 {
		t.Fatalf("code = %d, want 3", code)
	}
	if _, _, _, stops, _, _, _ := h.snapshot(); stops != 1 {
		t.Fatalf("stops = %d, want 1 (collect the exit)", stops)
	}
	select {
	case <-out.done:
	case <-time.After(2 * time.Second):
		t.Fatal("output stream did not end after exit")
	}
	if out.String() != "bye" {
		t.Fatalf("output = %q", out.String())
	}
}

// A killed child reports -1, like exec.ExitError.ExitCode for a signal.
func TestHolderBackend_signalledExitIsMinusOne(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	h.mu.Lock()
	h.exitLocked(proto.ExitStatus{Code: -1, Signal: int(syscall.SIGKILL)})
	h.mu.Unlock()
	if code := waitCode(t, b); code != -1 {
		t.Fatalf("code = %d, want -1", code)
	}
}

// Kill and hibernate go through the holder's stop, never a local kill.
func TestHolderBackend_stopGoesThroughHolder(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	stop, err := b.prepareStop(true)
	if err != nil {
		t.Fatalf("prepareStop: %v", err)
	}
	stop()
	if code := waitCode(t, b); code != -1 {
		t.Fatalf("code = %d, want -1 (stopped by SIGTERM)", code)
	}
	if _, _, _, stops, _, _, _ := h.snapshot(); stops < 1 {
		t.Fatal("holder never got a stop")
	}
}

// detached{slow} means "reattach now": the pane keeps running, output that
// arrived while detached is delivered exactly once, and input works again.
func TestHolderBackend_slowDetachReattachesWithoutDuplicates(t *testing.T) {
	b, h, host := startFakeBackend(t, nil)
	out := drain(b)
	h.emit("one|")
	out.waitFor(t, "one|")
	h.dropSlow()
	h.emit("two|") // while detached: ring only
	waitFor(t, 3*time.Second, "reattach", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attached != nil
	})
	h.emit("three|")
	out.waitFor(t, "three|")
	if got := out.String(); got != "one|two|three|" {
		t.Fatalf("output = %q, want each chunk once", got)
	}
	if _, err := b.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if _, in, _, _, _, _, _ := h.snapshot(); in != "x" {
		t.Fatalf("input after reattach = %q", in)
	}
	if len(host.startRequests()) != 1 {
		t.Fatal("a reattach must not start a new holder")
	}
	select {
	case <-b.finished:
		t.Fatal("backend finished after a slow detach")
	default:
	}
}

// When more was written during the gap than the ring keeps, the reader gets
// everything the ring still has and nothing twice.
func TestHolderBackend_reattachAfterRingWrapped(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	h.ringMax = 4
	out := drain(b)
	h.emit("ab")
	out.waitFor(t, "ab")
	h.dropSlow()
	h.emit("cdefgh") // ring keeps "efgh"
	waitFor(t, 3*time.Second, "reattach", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attached != nil
	})
	h.emit("i")
	out.waitFor(t, "i")
	if got := out.String(); got != "abefghi" {
		t.Fatalf("output = %q, want abefghi", got)
	}
}

// A connection that breaks without a detached frame is also reattached.
func TestHolderBackend_brokenConnReattaches(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	out := drain(b)
	h.emit("a|")
	out.waitFor(t, "a|")
	h.crashConn()
	h.emit("b|")
	waitFor(t, 3*time.Second, "reattach", func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.attached != nil
	})
	out.waitFor(t, "b|")
	if got := out.String(); got != "a|b|" {
		t.Fatalf("output = %q", got)
	}
}

// The child exiting while we are detached is reported after the reattach.
func TestHolderBackend_exitWhileDetachedIsDelivered(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	h.dropSlow()
	h.exitWith(7)
	if code := waitCode(t, b); code != 7 {
		t.Fatalf("code = %d, want 7", code)
	}
}

// Size set while reattaching is applied once attached again.
func TestHolderBackend_resizeDuringGapIsReapplied(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	h.mu.Lock()
	h.cols, h.rows = 80, 24
	h.mu.Unlock()
	b.mu.Lock()
	b.cols, b.rows = 132, 50 // as if a Resize landed while no conn was up
	b.mu.Unlock()
	h.dropSlow()
	waitFor(t, 3*time.Second, "size re-applied", func() bool {
		_, _, _, _, _, cols, rows := h.snapshot()
		return cols == 132 && rows == 50
	})
}

// Another client taking the holder over ends this pane's view of it, but the
// holder is not stopped: it is no longer ours to stop.
func TestHolderBackend_replacedEndsWithoutStop(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	h.replace()
	if code := waitCode(t, b); code != -1 {
		t.Fatalf("code = %d, want -1", code)
	}
	if _, _, _, stops, _, _, _ := h.snapshot(); stops != 0 {
		t.Fatalf("stops = %d, want 0", stops)
	}
}

// A holder that vanished (socket gone) ends the pane with -1.
func TestHolderBackend_holderGoneEnds(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	h.mu.Lock()
	h.stopped = true // refuses new dials
	h.mu.Unlock()
	h.crashConn()
	if code := waitCode(t, b); code != -1 {
		t.Fatalf("code = %d, want -1", code)
	}
}

// A holder speaking a major we don't is not driven: start fails and the
// holder is stopped (stop is valid for every version).
func TestHolderBackend_incompatibleHolderIsStopped(t *testing.T) {
	host := newFakeHolderHost(t)
	host.onStart = func(h *fakeHolder) {}
	inc := &incompatibleHost{fakeHolderHost: host}
	_, err := startHolderBackend(inc, holderStartRequest{PaneID: "p_old", Argv: []string{"sh"}}, nil)
	if err == nil || !errors.Is(err, proto.ErrIncompatible) {
		t.Fatalf("err = %v, want ErrIncompatible", err)
	}
	if _, _, _, stops, _, _, _ := host.holder(t, "p_old").snapshot(); stops != 1 {
		t.Fatalf("stops = %d, want 1", stops)
	}
}

type incompatibleHost struct{ *fakeHolderHost }

func (h *incompatibleHost) Dial(sock string) (holderConn, error) {
	c, err := h.fakeHolderHost.Dial(sock)
	if err != nil {
		return nil, err
	}
	fc := c.(*fakeHolderConn)
	fc.hello.ProtoMajor = proto.Major + 5
	return fc, nil
}

// A holder that fails to start is an error from Start, nothing else.
func TestHolderBackend_startError(t *testing.T) {
	host := newFakeHolderHost(t)
	host.startErr = errors.New("boom")
	if _, err := startHolderBackend(host, holderStartRequest{PaneID: "p_x", Argv: []string{"sh"}}, nil); err == nil {
		t.Fatal("want an error")
	}
}

// SetMeta replaces the opaque metadata (phase 4 pushes it on every change).
func TestHolderBackend_setMeta(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	drain(b)
	if err := b.SetMeta([]byte(`{"v":2}`)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "meta sent", func() bool {
		_, _, meta, _, _, _, _ := h.snapshot()
		return string(meta) == `{"v":2}`
	})
}
