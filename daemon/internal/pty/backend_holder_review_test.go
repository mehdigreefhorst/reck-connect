package pty

import (
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// Review fixes for PR #251 in the holder backend: reattach loops, orphaned
// holders on a failed start, unsafe child pids, abnormal-end errors.

func fastReattachPolicy(t *testing.T, limit int) {
	t.Helper()
	oldMin, oldMax, oldLimit := holderReattachBackoffMin, holderReattachBackoffMax, holderReattachLimit
	holderReattachBackoffMin, holderReattachBackoffMax, holderReattachLimit = 20*time.Millisecond, 200*time.Millisecond, limit
	t.Cleanup(func() {
		holderReattachBackoffMin, holderReattachBackoffMax, holderReattachLimit = oldMin, oldMax, oldLimit
	})
}

// finalErr is the error the backend's output stream ended with.
func finalErr(t *testing.T, b paneBackend) error {
	t.Helper()
	ch := make(chan error, 1)
	go func() {
		p := make([]byte, 4096)
		for {
			if _, err := b.Read(p); err != nil {
				ch <- err
				return
			}
		}
	}()
	select {
	case err := <-ch:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("output stream never ended")
		return nil
	}
}

// M1: a holder whose state frame can't be decoded fails every attach at
// once. The backend backs off and gives up instead of spinning.
func TestHolderBackend_reattachLoopGivesUp_badState(t *testing.T) {
	fastReattachPolicy(t, 4)
	b, h, _ := startFakeBackend(t, nil)
	h.mu.Lock()
	h.badState = true
	h.mu.Unlock()
	start := time.Now()
	h.crashConn()
	if code := waitCode(t, b); code != -1 {
		t.Fatalf("code = %d, want -1", code)
	}
	// 4 reattaches with backoff 20, 40, 80, 160 ms (capped at 200).
	if el := time.Since(start); el < 250*time.Millisecond {
		t.Fatalf("gave up after %v: no backoff between reattaches", el)
	}
	if n := h.count("attach"); n > 1+4+1 {
		t.Fatalf("attaches = %d, want at most %d", n, 1+4+1)
	}
}

// M1: a holder that drops us as slow on every attach, with nothing new to
// deliver, is a loop too.
func TestHolderBackend_reattachLoopGivesUp_slowEveryTime(t *testing.T) {
	fastReattachPolicy(t, 3)
	b, h, _ := startFakeBackend(t, nil)
	h.mu.Lock()
	h.slowOnAttach = true
	h.mu.Unlock()
	h.dropSlow()
	if code := waitCode(t, b); code != -1 {
		t.Fatalf("code = %d, want -1", code)
	}
	if n := h.count("attach"); n > 1+3+1 {
		t.Fatalf("attaches = %d, want at most %d", n, 1+3+1)
	}
}

// M1: reattaches that each deliver new output are progress, not a loop,
// however many there are.
func TestHolderBackend_productiveReattachesAreNotALoop(t *testing.T) {
	fastReattachPolicy(t, 2)
	b, h, _ := startFakeBackend(t, nil)
	out := drain(b)
	for i := 0; i < 6; i++ {
		h.dropSlow()
		h.emit("x")
		waitFor(t, 3*time.Second, "reattach", func() bool {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.attached != nil
		})
		out.waitFor(t, strings.Repeat("x", i+1))
	}
	select {
	case <-b.finished:
		t.Fatal("backend gave up on productive reattaches")
	default:
	}
}

// M2: when the stop sent on a failed start fails, the holder process is
// killed, so it can't keep the pane id's socket.
func TestHolderBackend_failedStartKillsHolderWhenStopFails(t *testing.T) {
	var mu sync.Mutex
	var killed []holderProcess
	old := killHolderProc
	killHolderProc = func(p holderProcess) {
		mu.Lock()
		killed = append(killed, p)
		mu.Unlock()
	}
	t.Cleanup(func() { killHolderProc = old })

	host := newFakeHolderHost(t)
	host.onStart = func(h *fakeHolder) { h.stopErr = errors.New("broken pipe") }
	inc := &incompatibleHost{fakeHolderHost: host}
	if _, err := startHolderBackend(inc, holderStartRequest{PaneID: "p_inc", Argv: []string{"sh"}}, nil); err == nil {
		t.Fatal("start succeeded with an incompatible holder")
	}
	waitFor(t, 3*time.Second, "holder killed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(killed) == 1 && killed[0].Socket == "/fake/p_inc.sock"
	})
}

// M2: a stop that works is enough; the process is not killed as well.
func TestHolderBackend_failedStartStopsWithoutKill(t *testing.T) {
	called := false
	old := killHolderProc
	killHolderProc = func(holderProcess) { called = true }
	t.Cleanup(func() { killHolderProc = old })
	host := newFakeHolderHost(t)
	inc := &incompatibleHost{fakeHolderHost: host}
	if _, err := startHolderBackend(inc, holderStartRequest{PaneID: "p_inc2", Argv: []string{"sh"}}, nil); err == nil {
		t.Fatal("start succeeded")
	}
	time.Sleep(50 * time.Millisecond)
	if called {
		t.Fatal("killed the holder although its stop went through")
	}
}

// L1: a hello naming a child pid we must never signal as a group is
// rejected at start.
func TestHolderBackend_rejectsUnsafeChildPid(t *testing.T) {
	for _, pid := range []int{1, syscall.Getpgrp(), os.Getpid()} {
		host := newFakeHolderHost(t)
		host.onStart = func(h *fakeHolder) { h.childPid = pid }
		_, err := startHolderBackend(host, holderStartRequest{PaneID: "p_bad", Argv: []string{"sh"}}, nil)
		if err == nil {
			t.Fatalf("child pid %d accepted", pid)
		}
		if _, _, _, stops, _, _, _ := host.holder(t, "p_bad").snapshot(); stops != 1 {
			t.Fatalf("child pid %d: holder not stopped (stops = %d)", pid, stops)
		}
	}
}

func TestHolderChildGroupSafe(t *testing.T) {
	for _, pid := range []int{-3, 0, 1, syscall.Getpgrp(), os.Getpid()} {
		if holderChildGroupSafe(pid) {
			t.Errorf("pid %d reported safe to signal as a group", pid)
		}
	}
	if !holderChildGroupSafe(999999) {
		t.Error("an ordinary pid reported unsafe")
	}
}

// L3: a pane whose holder vanished ends its output with an error, not a
// clean EOF; a normal exit still ends with EOF.
func TestHolderBackend_abnormalEndIsAnError(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	h.mu.Lock()
	h.stopped = true
	h.mu.Unlock()
	h.crashConn()
	err := finalErr(t, b)
	if err == nil || errors.Is(err, io.EOF) || !strings.Contains(err.Error(), "holder") {
		t.Fatalf("stream ended with %v, want a holder error", err)
	}
}

func TestHolderBackend_normalExitIsEOF(t *testing.T) {
	b, h, _ := startFakeBackend(t, nil)
	h.exitWith(0)
	if err := finalErr(t, b); !errors.Is(err, io.EOF) {
		t.Fatalf("stream ended with %v, want EOF", err)
	}
}
