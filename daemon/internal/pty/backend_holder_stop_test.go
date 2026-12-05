package pty

import (
	"errors"
	"io"
	"testing"
)

// An exit that arrived before the state reply is not lost when the holder
// stops (another client's stop, or our own Kill) before that reply: the
// pane ends with the child's own code and a clean EOF.
func TestHolderBackend_exitHeldBeforeStateSurvivesStopping(t *testing.T) {
	b, _, _ := startFakeBackend(t, func(h *fakeHolder) {
		h.exitWith(3)
		h.stopBeforeState = true
	})
	if err := finalErr(t, b); !errors.Is(err, io.EOF) {
		t.Fatalf("stream ended with %v, want EOF", err)
	}
	if code := waitCode(t, b); code != 3 {
		t.Fatalf("code = %d, want 3 (the held exit)", code)
	}
}

// A Kill that lands while the connection is down (the holder stops and
// goes away before a reattach) ends the pane cleanly: the stop was ours,
// so viewers see an EOF, not "pane holder: holder gone".
func TestHolderBackend_killWhileReattachingEndsCleanly(t *testing.T) {
	fastReattachPolicy(t, 8)
	b, h, _ := startFakeBackend(t, nil)
	h.mu.Lock()
	h.stopped = true // the stop below ends it: no more dials
	h.mu.Unlock()
	stop, err := b.prepareStop(true)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	h.crashConn() // gone without a detached frame reaching us
	if err := finalErr(t, b); !errors.Is(err, io.EOF) {
		t.Fatalf("stream ended with %v, want EOF after a deliberate stop", err)
	}
}
