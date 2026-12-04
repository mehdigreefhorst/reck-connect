package delivery

import (
	"context"
	"testing"
	"time"
)

func TestHub_WaitingPollTakesTheNotice(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	h := NewHub(func() time.Time { return now })
	if h.Connected("p1") {
		t.Fatal("no poll yet: not connected")
	}
	got := make(chan []Notice)
	go func() { got <- h.Wait(context.Background(), "p1", time.Second) }()
	deadline := time.Now().Add(time.Second)
	for !h.Connected("p1") && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !h.Connected("p1") {
		t.Fatal("a waiting poll is connected")
	}
	if err := h.Notify("p1", Notice{Content: "3 new"}); err != nil {
		t.Fatal(err)
	}
	if ns := <-got; len(ns) != 1 || ns[0].Content != "3 new" {
		t.Fatalf("the poll gets the notice: %+v", ns)
	}
	// Between polls it stays connected for a moment, and a notice waits.
	if !h.Connected("p1") {
		t.Error("just polled: still connected")
	}
	_ = h.Notify("p1", Notice{Content: "1 new"})
	if ns := h.Wait(context.Background(), "p1", time.Second); len(ns) != 1 || ns[0].Content != "1 new" {
		t.Errorf("a queued notice is taken by the next poll: %+v", ns)
	}
	now = now.Add(LiveFor + time.Second)
	if h.Connected("p1") {
		t.Error("no poll for a while: not connected")
	}
	if err := h.Notify("p2", Notice{}); err == nil {
		t.Error("notifying a pane with no channel is an error")
	}
}

func TestHub_PollTimesOutEmpty(t *testing.T) {
	h := NewHub(time.Now)
	if ns := h.Wait(context.Background(), "p1", 10*time.Millisecond); len(ns) != 0 {
		t.Fatalf("nothing came: %+v", ns)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ns := h.Wait(ctx, "p1", time.Second); len(ns) != 0 {
		t.Fatalf("a cancelled poll returns empty: %+v", ns)
	}
}
