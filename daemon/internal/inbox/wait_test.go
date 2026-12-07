package inbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func secs(n int) *int { return &n }

func TestSetWait_Range(t *testing.T) {
	s, _, _, _ := withIssues(t)
	_, snd, err := s.AddSender("forge", []string{"issues"})
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []int{0, -1, 301} {
		if err := s.SetInboxWait("issues", secs(bad)); err == nil {
			t.Errorf("inbox wait %d must be refused", bad)
		}
		if err := s.SetSenderWait(snd.ID, secs(bad)); err == nil {
			t.Errorf("sender wait %d must be refused", bad)
		}
	}
	if err := s.SetInboxWait("nope", secs(5)); err == nil {
		t.Error("an unknown inbox must be refused")
	}
	if err := s.SetSenderWait("snd-nope", secs(5)); err == nil {
		t.Error("an unknown sender must be refused")
	}
	if err := s.SetInboxWait("issues", secs(1)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSenderWait(snd.ID, secs(300)); err != nil {
		t.Fatal(err)
	}
	if w := s.Inbox("issues").Wait; w == nil || *w != 1 {
		t.Fatalf("inbox wait: %v", w)
	}
	if err := s.SetInboxWait("issues", nil); err != nil || s.Inbox("issues").Wait != nil {
		t.Fatalf("nil must clear the wait: %v %v", err, s.Inbox("issues").Wait)
	}
}

func TestSetWait_Persists(t *testing.T) {
	s, _, c, dir := withIssues(t)
	if err := s.SetInboxWait("issues", secs(3)); err != nil {
		t.Fatal(err)
	}
	s.Close()
	s2 := open(t, dir, c)
	if w := s2.Inbox("issues").Wait; w == nil || *w != 3 {
		t.Fatalf("after reopen: %v", w)
	}
}

func TestWaitFor(t *testing.T) {
	s, key, c, _ := withIssues(t)
	if err := s.Subscribe("issues", chatA); err != nil {
		t.Fatal(err)
	}
	direct, dsnd, err := s.AddSender("pages", []string{PersonalAny})
	if err != nil {
		t.Fatal(err)
	}
	t0 := c.now()

	// Nothing pending: no deadline.
	if _, ok := s.GatherDeadline(chatA, 0); ok {
		t.Fatal("no messages, no deadline")
	}

	// A named inbox with no setting: the default.
	if _, err := s.Post("issues", key, msg("one")); err != nil {
		t.Fatal(err)
	}
	if d, ok := s.GatherDeadline(chatA, 0); !ok || !d.Equal(t0.Add(DefaultWait)) {
		t.Fatalf("default: %v %v", d, ok)
	}

	// A message to the chat's own inbox with a 1 s key: the earliest wins.
	if err := s.SetSenderWait(dsnd.ID, secs(1)); err != nil {
		t.Fatal(err)
	}
	c.add(2 * time.Second)
	if _, err := s.Post(Personal(chatA), direct, msg("done")); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GatherDeadline(chatA, 0); !d.Equal(t0.Add(3 * time.Second)) {
		t.Fatalf("sender wait: %v", d)
	}

	// Only messages after `after` count.
	pend := s.Pending(chatA)
	if d, ok := s.GatherDeadline(chatA, seq(pend[len(pend)-1].ID)); ok {
		t.Fatalf("everything noticed: %v", d)
	}

	// The inbox's own wait.
	if err := s.SetInboxWait("issues", secs(1)); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GatherDeadline(chatA, 0); !d.Equal(t0.Add(time.Second)) {
		t.Fatalf("inbox wait: %v", d)
	}
}

func TestWaitFor_ReportsAndRevokedSenders(t *testing.T) {
	s, _, c, _ := withIssues(t)
	t0 := c.now()
	if _, err := s.PostInternal(Personal(orch), Message{From: "web / chat", Title: "finished"}); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GatherDeadline(orch, 0); !d.Equal(t0.Add(ReportWait)) {
		t.Fatalf("report: %v", d)
	}

	direct, dsnd, _ := s.AddSender("pages", []string{PersonalAny})
	_ = s.SetSenderWait(dsnd.ID, secs(1))
	if _, err := s.Post(Personal(chatB), direct, msg("x")); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeSender(dsnd.ID); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GatherDeadline(chatB, 0); !d.Equal(t0.Add(DefaultWait)) {
		t.Fatalf("revoked sender: %v", d)
	}
}

func TestWaitFor_HandEditedStateFallsBack(t *testing.T) {
	t.Setenv("RECK_INBOX_BACKEND", "") // edits state.json by hand
	s, key, c, dir := withIssues(t)
	_ = s.Subscribe("issues", chatA)
	s.Close()
	p := filepath.Join(dir, "state.json")
	raw, _ := os.ReadFile(p)
	raw = []byte(strings.Replace(string(raw), `"issues": {`, `"issues": {"wait": -5,`, 1))
	if err := os.WriteFile(p, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s = open(t, dir, c)
	if w := s.Inbox("issues").Wait; w == nil || *w != -5 {
		t.Fatalf("test setup: the edit did not land: %s", raw)
	}
	if _, err := s.Post("issues", key, msg("one")); err != nil {
		t.Fatal(err)
	}
	if d, _ := s.GatherDeadline(chatA, 0); !d.Equal(c.now().Add(DefaultWait)) {
		t.Fatalf("out of range must mean the default: %v", d)
	}
}
