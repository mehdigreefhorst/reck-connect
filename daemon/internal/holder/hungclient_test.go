package holder

import (
	"testing"
	"time"
)

func connCount(h *Holder) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.conns)
}

// A client that stops reading but never closes is dropped as slow. When the
// holder's write to it then fails (its write deadline passes), the holder
// still lets go of the connection after a short drain, instead of reading
// from a hung peer forever.
func TestHolder_hungClientThatNeverClosesIsReleased(t *testing.T) {
	h, path := startHolder(t, []string{"yes", "0123456789abcdef0123456789abcdef"},
		func(c *Config) { c.pendingLimit = 64 << 10 })
	c := dial(t, path)
	if err := c.Attach(); err != nil {
		t.Fatal(err)
	}
	// Never read, never close: the holder's writes block, it drops us as
	// slow, and its final writes time out (finalWriteTimeout).
	limit := finalWriteTimeout + drainTimeout + 5*time.Second
	deadline := time.Now().Add(limit)
	for connCount(h) != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("holder still holds %d connection(s) to a hung client after %v", connCount(h), limit)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
