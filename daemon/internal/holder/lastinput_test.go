package holder

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

// Input a client sends right before it disconnects must still reach the
// child, even when the holder's next write to that client fails first
// (EPIPE): a failed write must not discard frames waiting to be read.
func TestHolder_inputSentJustBeforeDisconnectIsApplied(t *testing.T) {
	script := `while :; do echo t; sleep 0.002; done & read line; echo "GOT:$line"; sleep 30`
	for i := 0; i < 15; i++ {
		_, path := startHolder(t, []string{"sh", "-c", script})
		c := dial(t, path)
		attach(t, c)
		time.Sleep(20 * time.Millisecond) // output is flowing to us
		want := fmt.Sprintf("hello%d", i)
		if err := c.Input([]byte(want + "\n")); err != nil {
			t.Fatal(err)
		}
		c.Close()
		waitDetached(t, path)

		deadline := time.Now().Add(5 * time.Second)
		for {
			probe := dial(t, path)
			snap := attach(t, probe)
			probe.Close()
			if bytes.Contains(snap, []byte("GOT:"+want)) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("round %d: input sent before disconnect was lost", i)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
}
