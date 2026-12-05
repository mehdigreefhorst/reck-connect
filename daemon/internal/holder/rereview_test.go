package holder

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// A leader stuck in uninterruptible I/O never exits and can't be reaped.
// Stop must still finish: close the listener, tell clients, close Done.
func TestHolder_stopFinishesWhenChildCannotBeReaped(t *testing.T) {
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	h, path := startHolder(t, []string{"sh"}, func(c *Config) {
		c.killWait = 200 * time.Millisecond
		c.childHook = func(ch *child) {
			ch.waitExit = func(int) (proto.ExitStatus, error) { <-never; return proto.ExitStatus{}, errors.New("unblocked") }
			ch.waitReap = func() error { <-never; return nil }
		}
	})
	c := dial(t, path)
	if err := c.Stop(100 * time.Millisecond); err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("stop hung on a child that can't be reaped")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind: %v", err)
	}
}

// Once reaped, the pid may be reused: no signal may go to it any more.
func TestChild_reapMarksSessionGone(t *testing.T) {
	ch, err := startChild(withDefaults(Config{Argv: []string{"sh", "-c", "exit 0"}}))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.master.Close()
	if _, err := ch.waitExit(ch.pid); err != nil {
		t.Fatal(err)
	}
	ch.reap()
	if !ch.sessionGone.Load() {
		t.Fatal("sessionGone not set after reap")
	}
}

// If the no-reap wait fails, the fallback reaps at once, so the session must
// never be signalled again, whatever is left in it.
func TestChild_fallbackReapMarksSessionGone(t *testing.T) {
	ch, err := startChild(withDefaults(Config{Argv: []string{"sh", "-c", "sleep 0.2"}}))
	if err != nil {
		t.Fatal(err)
	}
	defer ch.master.Close()
	ch.waitExit = func(int) (proto.ExitStatus, error) { return proto.ExitStatus{}, errors.New("no waitid") }
	st := ch.exitStatus()
	if st.Code != 0 {
		t.Fatalf("fallback status = %+v", st)
	}
	if !ch.sessionGone.Load() {
		t.Fatal("sessionGone not set after fallback reap")
	}
}
