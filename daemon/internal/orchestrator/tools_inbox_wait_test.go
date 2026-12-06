package orchestrator

import (
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
)

func TestSetInboxWait(t *testing.T) {
	e, st := inboxEnv(t)
	must(t)(e.tools.CreateInbox(ctx, "git-hub"))
	_ = st.CreateInbox("unowned")

	out := must(t)(e.tools.SetInboxWait(ctx, "git-hub", 1))
	if w := st.Inbox("git-hub").Wait; w == nil || *w != 1 || !strings.Contains(out, "1 s") {
		t.Fatalf("set: %v %q", w, out)
	}
	if out := must(t)(e.tools.ListInboxes(ctx)); !strings.Contains(out, "wait 1 s") {
		t.Errorf("list shows the wait:\n%s", out)
	}
	must(t)(e.tools.SetInboxWait(ctx, "git-hub", 0))
	if st.Inbox("git-hub").Wait != nil {
		t.Error("0 goes back to the default")
	}
	for _, bad := range []int{-1, 301} {
		if _, err := e.tools.SetInboxWait(ctx, "git-hub", bad); err == nil {
			t.Errorf("%d must be refused", bad)
		}
	}
	// An unowned inbox is the user's: refused, and not claimed (review M1).
	if _, err := e.tools.SetInboxWait(ctx, "unowned", 5); err == nil || st.Inbox("unowned").Wait != nil {
		t.Error("an unowned inbox's wait is the user's")
	}
	if st.Inbox("unowned").Owner != "" {
		t.Error("setting a wait must not claim the inbox")
	}
	_ = st.CreateInboxFor("theirs", "b")
	if _, err := e.tools.SetInboxWait(ctx, "theirs", 5); err == nil {
		t.Error("another orchestrator's inbox")
	}
}

func TestSetInboxWait_Senders(t *testing.T) {
	e, st := inboxEnv(t)
	must(t)(e.tools.CreateInbox(ctx, "git-hub"))
	_, mine, err := st.AddSenderFor("a", "forge", []string{"git-hub"})
	if err != nil {
		t.Fatal(err)
	}
	must(t)(e.tools.SetInboxWait(ctx, mine.ID, 2))
	if w := senderWait(st, mine.ID); w == nil || *w != 2 {
		t.Fatalf("own key: %v", w)
	}
	// The user's own key, and any key for every chat's own inbox: refused (review H3).
	_, users, _ := st.AddSender("direct", []string{inbox.PersonalAny})
	_, any, _ := st.AddSenderFor("a", "any", []string{inbox.PersonalAny})
	for _, id := range []string{users.ID, any.ID, "snd-nope"} {
		if _, err := e.tools.SetInboxWait(ctx, id, 1); err == nil {
			t.Errorf("%s must be refused", id)
		}
		if w := senderWait(st, id); w != nil {
			t.Errorf("%s changed: %v", id, *w)
		}
	}
}

func senderWait(st *inbox.Store, id string) *int {
	for _, s := range st.Senders() {
		if s.ID == id {
			return s.Wait
		}
	}
	return nil
}
