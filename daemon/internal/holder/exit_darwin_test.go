//go:build darwin

package holder

import (
	"os/exec"
	"testing"
	"time"
)

// If the NOTE_EXIT event is missed (registration raced with the exit), the
// wait must still return by polling the zombie's status.
func TestWaitExitKqueue_missedEventStillReturns(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 0.2; exit 6")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Wait() }()
	done := make(chan struct{})
	go func() {
		defer close(done)
		st, err := waitExitKqueue(cmd.Process.Pid, false) // never registers
		if err != nil || st.Code != 6 {
			t.Errorf("status = %+v, %v; want code 6", st, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("wait hung after a missed exit event")
	}
}
