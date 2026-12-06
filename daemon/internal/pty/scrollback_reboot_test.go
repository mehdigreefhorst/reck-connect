package pty

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	rproto "github.com/rudie-verweij/reck-connect/proto"
)

// A station reboot: the chat ran on a holder, the daemon detached at
// shutdown, and after the reboot the holder is gone. The boot's restore
// resumes the chat by itself in a new pane, which shows the old output,
// then the "resumed after a reboot" line, and offers Continue because the
// chat was cut off mid-turn. Nothing is typed into it.
func TestReboot_holderGone_bootResumesWithScrollbackAndContinue(t *testing.T) {
	restoreHolderHost(t)
	host := newFakeHolderHost(t)
	setPaneHolderHost(host)
	env := newReattachEnv(t, `exec cat`)
	dir := filepath.Join(env.dir, "scrollback")

	m1 := env.manager()
	m1.scrollback = newScrollbackStore(dir)
	p1, err := m1.CreatePane("p1", rproto.PaneKindClaude, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := p1.CurrentSession()
	// With a clipboard write and a cursor query, which must not act again.
	host.holder(t, p1.ID).emit("said-before-the-reboot\r\n\x1b]52;c;aGk=\x07\x1b[6n")
	waitFor(t, 5*time.Second, "old output", func() bool {
		return strings.Contains(string(p1.ReplayTail(1<<16)), "said-before-the-reboot")
	})
	p1.RecordEvent(events.Event{Kind: events.KindUserPrompt, At: time.Now()})
	shutdownAndWait(t, m1)

	// The reboot: the holder is gone, and the machine booted after the
	// output was saved.
	h := host.holder(t, p1.ID)
	h.mu.Lock()
	h.stopped = true
	h.mu.Unlock()
	oldBoot := systemBootTime
	booted := time.Now().Add(time.Second)
	systemBootTime = func() (time.Time, bool) { return booted, true }
	t.Cleanup(func() { systemBootTime = oldBoot })

	m2 := env.manager()
	m2.scrollback = newScrollbackStore(dir)
	m2.memInfo = func() (uint64, uint64, error) { return 16 << 30, 12 << 30, nil }
	m2.ReattachHolders()
	writeFakeTranscript(t, env.dir, sid)
	if r := m2.RestoreOrphans(80, 24); r.Restored != 1 {
		t.Fatalf("RestoreOrphans = %+v, want the chat resumed by the boot", r)
	}
	np := paneForSession(m2, sid)
	if np == nil || np.ID == p1.ID {
		t.Fatalf("resumed pane = %v, want a new pane", np)
	}
	t.Cleanup(func() { killAndSettle(t, np) })
	got := string(np.ReplayTail(1 << 17))
	old := strings.Index(got, "said-before-the-reboot")
	sep := strings.Index(got, "— resumed after a reboot at ")
	if old < 0 || sep < old {
		t.Fatalf("replay (old=%d sep=%d): %q", old, sep, got)
	}
	if strings.Contains(got[:sep], "\x1b]52;") || strings.Contains(got[:sep], "\x1b[6n") {
		t.Fatalf("the replay kept a clipboard write or a query: %q", got[:sep])
	}
	if !np.ContinueOffered() {
		t.Fatal("a chat cut off mid-turn by a reboot should offer Continue")
	}
	if strings.Contains(got, ContinuePrompt) {
		t.Fatal("the continue prompt was typed without a click")
	}
}
