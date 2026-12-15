package orchestrator

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
)

// routeEnv (#339): main and one session, both open and visible, an inbox
// "git-hub" with main subscribed, and the tools of both wired to it.
type routeEnv struct {
	*env
	st                 *inbox.Store
	sess               Info
	mainChat, sessChat string
	main, other        *Tools
}

func newRouteEnv(t *testing.T) routeEnv {
	t.Helper()
	e := newEnv(t)
	sess, err := e.ctl.Create("Session 15 Dec")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{FirstID, sess.ID} {
		p, err := e.ctl.EnsureFor(id, 80, 24, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { p.Kill(); p.WaitForExit(2 * time.Second) })
	}
	st, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.ctl.cfg.Inbox = st
	st.SetStandIns(e.ctl.InboxStandIns)
	r := routeEnv{env: e, st: st, sess: sess, mainChat: e.ctl.chatIDFor(FirstID), sessChat: e.ctl.chatIDFor(sess.ID),
		main: toolsOf(t, e.ctl, FirstID), other: toolsOf(t, e.ctl, sess.ID)}
	r.main.Inbox, r.other.Inbox = st, st
	if r.mainChat == "" || r.sessChat == "" {
		t.Fatal("both have a chat")
	}
	if err := st.CreateInboxFor("git-hub", FirstID); err != nil {
		t.Fatal(err)
	}
	if err := st.Subscribe("git-hub", r.mainChat); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r routeEnv) post(t *testing.T) {
	t.Helper()
	if _, err := r.st.PostInternal("git-hub", inbox.Message{From: "forge", Title: "PR merged"}); err != nil {
		t.Fatal(err)
	}
}

// #339: with main visible, a second visible orchestrator does not get
// main's named inboxes.
func TestRoute_VisibleMainKeepsItsInboxes(t *testing.T) {
	r := newRouteEnv(t)
	r.post(t)
	if got := r.st.Pending(r.mainChat); len(got) != 1 {
		t.Fatalf("main gets its own notice, got %v", got)
	}
	if got := r.st.Pending(r.sessChat); len(got) != 0 {
		t.Fatalf("the session is not subscribed, got %v", got)
	}
}

// A hidden main still hands its notices to the visible ones (#283).
func TestRoute_HiddenMainHandsItsInboxesOn(t *testing.T) {
	r := newRouteEnv(t)
	if err := r.ctl.SetHidden(FirstID, true); err != nil {
		t.Fatal(err)
	}
	r.post(t)
	if got := r.st.Pending(r.sessChat); len(got) != 1 {
		t.Fatalf("the visible session stands in, got %v", got)
	}
	if got := r.st.Pending(r.mainChat); len(got) != 0 {
		t.Fatalf("hidden main does not see it too, got %v", got)
	}
}

// Main routes an inbox to one orchestrator by its id, sees it in both
// lists, and can take it back.
func TestRoute_MainSubscribesAnOrchestratorByID(t *testing.T) {
	r := newRouteEnv(t)
	ctx := context.Background()
	if _, err := r.main.SubscribeChat(ctx, "git-hub", r.sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.main.UnsubscribeChat(ctx, "git-hub", "me"); err != nil {
		t.Fatalf("main still reaches its inbox with another orchestrator on it: %v", err)
	}
	r.post(t)
	if got := r.st.Pending(r.sessChat); len(got) != 1 {
		t.Fatalf("the session gets git-hub now, got %v", got)
	}
	if got := r.st.Pending(r.mainChat); len(got) != 0 {
		t.Fatalf("main gave it away, got %v", got)
	}
	inboxes, err := r.main.ListInboxes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(inboxes, "orchestrator Session 15 Dec ("+r.sess.ID+")") {
		t.Fatalf("list_inboxes names the orchestrator:\n%s", inboxes)
	}
	orchs, err := r.main.ListOrchestrators(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(orchs, "Session 15 Dec ("+r.sess.ID+"): open; inboxes: git-hub") {
		t.Fatalf("list_orchestrators shows its inboxes:\n%s", orchs)
	}
	if _, err := r.main.UnsubscribeChat(ctx, "git-hub", r.sess.ID); err != nil {
		t.Fatal(err)
	}
	if subs := r.st.Inbox("git-hub").Subscribers; len(subs) != 0 {
		t.Fatalf("unsubscribed by id, left %v", subs)
	}
}

// list_orchestrators marks what an orchestrator gets in a hidden main's
// place.
func TestRoute_ListMarksStandIns(t *testing.T) {
	r := newRouteEnv(t)
	if err := r.ctl.SetHidden(FirstID, true); err != nil {
		t.Fatal(err)
	}
	orchs, err := r.main.ListOrchestrators(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Orchestrator (main): hidden, you; inboxes: git-hub (to the visible orchestrators while you are hidden)",
		"Session 15 Dec (" + r.sess.ID + "): open; inboxes: git-hub (for main, while it is hidden)",
	} {
		if !strings.Contains(orchs, want) {
			t.Fatalf("list lacks %q:\n%s", want, orchs)
		}
	}
}

// Only main routes inboxes to other orchestrators; a session may use its
// own id as "me".
func TestRoute_OnlyMainSubscribesOtherOrchestrators(t *testing.T) {
	r := newRouteEnv(t)
	ctx := context.Background()
	if err := r.st.CreateInboxFor("mine", r.sess.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.other.SubscribeChat(ctx, "mine", FirstID); err == nil || !strings.Contains(err.Error(), "only the main orchestrator") {
		t.Fatalf("a session may not subscribe main: %v", err)
	}
	if _, err := r.other.SubscribeChat(ctx, "mine", r.sess.ID); err != nil {
		t.Fatalf("its own id is itself: %v", err)
	}
	if _, err := r.main.SubscribeChat(ctx, "git-hub", "o-nonexistent"); err == nil {
		t.Fatal("an unknown id is refused")
	}
	// A permission is still never set on another orchestrator.
	if _, err := r.main.SetInboxPermission(ctx, r.sess.ID, string(inbox.PermissionAct)); err == nil {
		t.Fatal("permissions take chat ids, not orchestrator ids")
	}
}

// Review: main's reach covers the inboxes it owns, not an ownerless one
// another orchestrator is subscribed to (it would claim it from that one).
func TestRoute_MainDoesNotClaimAnOwnerlessInboxOfAnother(t *testing.T) {
	r := newRouteEnv(t)
	if err := r.st.CreateInbox("legacy"); err != nil {
		t.Fatal(err)
	}
	if err := r.st.Subscribe("legacy", r.sessChat); err != nil {
		t.Fatal(err)
	}
	if _, err := r.main.SubscribeChat(context.Background(), "legacy", "me"); err == nil {
		t.Fatal("main must not claim an ownerless inbox another orchestrator is on")
	}
	if owner := r.st.Inbox("legacy").Owner; owner != "" {
		t.Fatalf("left unclaimed, owner %q", owner)
	}
}
