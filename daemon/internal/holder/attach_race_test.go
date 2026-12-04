package holder

import (
	"bytes"
	"fmt"
	"strconv"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// collectStream returns replay followed by output until want appears.
func collectStream(t *testing.T, path, want string) []byte {
	t.Helper()
	c := dial(t, path)
	acc := attach(t, c)
	deadline := time.Now().Add(waitLong)
	for !bytes.Contains(acc, []byte(want)) {
		_ = c.SetReadDeadline(deadline)
		f, err := c.Next()
		if err != nil {
			t.Fatalf("waiting for %q: %v; got %d bytes", want, err, len(acc))
		}
		if f.Kind == proto.KindOutput {
			acc = append(acc, f.Payload...)
		}
	}
	c.Close()
	return acc
}

// checkContiguous asserts the L<n> lines in s run without gaps or repeats
// from the first complete line to last.
func checkContiguous(t *testing.T, s []byte, last int) {
	t.Helper()
	lines := bytes.Split(s, []byte("\n"))
	prev := -1
	for i, ln := range lines {
		ln = bytes.TrimRight(ln, "\r")
		if !bytes.HasPrefix(ln, []byte("L")) {
			continue
		}
		n, err := strconv.Atoi(string(ln[1:]))
		if err != nil {
			if i == 0 {
				continue // replay may start mid-line
			}
			t.Fatalf("garbled line %q", ln)
		}
		if prev >= 0 && n != prev+1 {
			t.Fatalf("gap or duplicate: L%d followed by L%d", prev, n)
		}
		prev = n
	}
	if prev != last {
		t.Fatalf("stream ended at L%d, want L%d", prev, last)
	}
}

// Output written before, during and after an attach must reach the client
// exactly once: in the replay or as output, never lost between the two.
func TestHolder_attachDuringOutputLosesNothing(t *testing.T) {
	const n = 4000
	script := fmt.Sprintf(`i=0; while [ $i -lt %d ]; do echo L$i; i=$((i+1)); done; sleep 30`, n)
	_, path := startHolder(t, []string{"sh", "-c", script}, func(c *Config) { c.RingSize = MaxRingSize })
	want := fmt.Sprintf("L%d\r\n", n-1)
	for i := 0; i < 5; i++ {
		got := collectStream(t, path, want)
		if !bytes.HasPrefix(got, []byte("L0\r\n")) {
			t.Fatalf("attach %d: stream does not start at L0: %q", i, got[:min(len(got), 40)])
		}
		checkContiguous(t, got, n-1)
	}
}

// Output the child writes before anyone attaches is in the replay.
func TestHolder_outputBeforeAttachIsInReplay(t *testing.T) {
	h, path := startHolder(t, []string{"sh", "-c", `echo early$((1+1)); sleep 30`})
	deadline := time.Now().Add(waitLong)
	for {
		h.mu.Lock()
		total := h.ring.Total()
		h.mu.Unlock()
		if total > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("child never wrote")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	c := dial(t, path)
	if snap := attach(t, c); !bytes.Contains(snap, []byte("early2")) {
		t.Fatalf("replay = %q, want early2", snap)
	}
}
