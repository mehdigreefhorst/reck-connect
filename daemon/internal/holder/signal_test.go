package holder

import (
	"bytes"
	"errors"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// stuckInput attaches to a child that never reads its input and queues more
// input than the pty takes, so the holder's pty writer blocks.
func stuckInput(t *testing.T, path string) *client.Conn {
	t.Helper()
	c := dial(t, path)
	if snap := attach(t, c); !bytes.Contains(snap, []byte("up")) {
		readOutputUntil(t, c, "up")
	}
	chunk := bytes.Repeat([]byte("x"), 32<<10)
	for i := 0; i < 8; i++ { // more than the pty takes
		if err := c.Input(chunk); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

const stuckChild = "stty raw -echo; echo up; sleep 30"

// exitWithin reports whether an exit frame arrives within d.
func exitWithin(t *testing.T, c *client.Conn, d time.Duration) (proto.ExitStatus, bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for {
		_ = c.SetReadDeadline(deadline)
		f, err := c.Next()
		var ne net.Error
		if errors.As(err, &ne) && ne.Timeout() {
			return proto.ExitStatus{}, false
		}
		if err != nil {
			t.Fatalf("reading: %v", err)
		}
		if f.Kind == proto.KindExit {
			var st proto.ExitStatus
			if err := proto.DecodeJSON(f.Payload, &st); err != nil {
				t.Fatal(err)
			}
			return st, true
		}
	}
}

func withStuckSignalDelay(d time.Duration) opt {
	return func(c *Config) { c.stuckSignalDelay = d }
}

// A signal sent after input is applied after that input, not before it:
// while the writer is stuck on that input (for less than the stuck-signal
// delay), the signal waits.
func TestHolder_signalIsOrderedAfterQueuedInput(t *testing.T) {
	_, path := startHolder(t, []string{"sh", "-c", stuckChild}, withStuckSignalDelay(time.Hour))
	c := stuckInput(t, path)
	_ = c.Signal(syscall.SIGHUP)
	if st, ok := exitWithin(t, c, 500*time.Millisecond); ok {
		t.Fatalf("signal overtook input that was queued before it (exit %+v)", st)
	}
}

// A signal stuck behind input the child never reads is delivered anyway
// once the writer has been stuck for the stuck-signal delay.
func TestHolder_signalBehindStuckInputIsDeliveredAfterDelay(t *testing.T) {
	_, path := startHolder(t, []string{"sh", "-c", stuckChild}, withStuckSignalDelay(200*time.Millisecond))
	c := stuckInput(t, path)
	_ = c.Signal(syscall.SIGHUP)
	st, ok := exitWithin(t, c, 5*time.Second)
	if !ok {
		t.Fatal("signal behind stuck input was never delivered")
	}
	if st.Signal != int(syscall.SIGHUP) {
		t.Fatalf("exit = %+v, want signal %d", st, syscall.SIGHUP)
	}
}

// SIGTERM and SIGKILL end the child at once, whatever input is queued.
func TestHolder_termAndKillSkipTheInputQueue(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		t.Run(sig.String(), func(t *testing.T) {
			_, path := startHolder(t, []string{"sh", "-c", stuckChild}, withStuckSignalDelay(time.Hour))
			c := stuckInput(t, path)
			_ = c.Signal(sig)
			st, ok := exitWithin(t, c, 5*time.Second)
			if !ok {
				t.Fatalf("%v waited behind stuck input", sig)
			}
			if st.Signal != int(sig) {
				t.Fatalf("exit = %+v, want signal %d", st, sig)
			}
		})
	}
}
