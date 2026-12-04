package orchestrator

import (
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

var (
	selfChat  = chats.MakeID("station", ProjectID, "", "s-self")
	otherOrch = chats.MakeID("station", ProjectID, "", "s-other")
)

func inboxEnv(t *testing.T) (*toolEnv, *inbox.Store) {
	t.Helper()
	e := newToolEnv(t)
	st, err := inbox.Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	e.tools.Inbox = st
	e.tools.Self = func() string { return selfChat }
	return e, st
}

func must(t *testing.T) func(string, error) string {
	return func(out string, err error) string {
		t.Helper()
		if err != nil {
			t.Fatalf("tool failed: %v", err)
		}
		return out
	}
}

func TestInboxTools_CreateListPause(t *testing.T) {
	e, st := inboxEnv(t)
	must(t)(e.tools.CreateInbox(ctx, "git-hub"))
	if _, err := e.tools.CreateInbox(ctx, "Git Hub"); err == nil {
		t.Error("a bad name is refused")
	}
	out := must(t)(e.tools.ListInboxes(ctx))
	if !strings.Contains(out, "git-hub") || !strings.Contains(out, "0 subscribers") {
		t.Errorf("list:\n%s", out)
	}
	must(t)(e.tools.PauseInbox(ctx, "git-hub", true))
	if !st.Inbox("git-hub").Paused {
		t.Error("paused")
	}
	if out := must(t)(e.tools.ListInboxes(ctx)); !strings.Contains(out, "paused") {
		t.Errorf("list shows paused:\n%s", out)
	}
}

func TestInboxTools_SubscribeWhoMay(t *testing.T) {
	e, st := inboxEnv(t)
	_ = st.CreateInbox("git-hub")
	web := e.station.chats[0].ID
	must(t)(e.tools.SubscribeChat(ctx, "git-hub", web))
	must(t)(e.tools.SubscribeChat(ctx, "git-hub", "me"))
	if got := st.Inbox("git-hub").Subscribers; len(got) != 2 || got[0] != web || got[1] != selfChat {
		t.Fatalf("subscribers %v", got)
	}
	for name, id := range map[string]string{
		"another orchestrator": otherOrch,
		"a chat on the Mac":    e.local.chats[0].ID,
		"an unknown chat":      chats.MakeID("station", "web", "", "s-nope"),
		"not a chat id":        "hello",
	} {
		if _, err := e.tools.SubscribeChat(ctx, "git-hub", id); err == nil {
			t.Errorf("%s may not be subscribed", name)
		}
	}
	if _, err := e.tools.SubscribeChat(ctx, "nope", web); err == nil {
		t.Error("unknown inbox")
	}
	out := must(t)(e.tools.ListInboxes(ctx))
	if !strings.Contains(out, "2 subscribers") || !strings.Contains(out, "you (this orchestrator)") || !strings.Contains(out, "escape-fix") {
		t.Errorf("list:\n%s", out)
	}
	must(t)(e.tools.UnsubscribeChat(ctx, "git-hub", "me"))
	if got := st.Inbox("git-hub").Subscribers; len(got) != 1 {
		t.Errorf("after unsubscribe %v", got)
	}
}

func TestInboxTools_ProjectScopeApplies(t *testing.T) {
	e, st := inboxEnv(t)
	_ = st.CreateInbox("git-hub")
	p := DefaultPermissions()
	p.Projects = proto.OrchestratorProjectScope{Mode: ScopeList, List: []proto.OrchestratorProject{{Machine: MachineStation, ProjectID: "api"}}}
	e.tools.Perms = func() Permissions { return p }
	if _, err := e.tools.SubscribeChat(ctx, "git-hub", e.station.chats[0].ID); err == nil {
		t.Error("a chat in a project this orchestrator may not use")
	}
	if _, err := e.tools.SetInboxPermission(ctx, e.station.chats[0].ID, "act"); err == nil {
		t.Error("permission for a chat outside the allowed projects")
	}
	must(t)(e.tools.SubscribeChat(ctx, "git-hub", e.station.chats[2].ID)) // api
}

func TestInboxTools_ActionsGateThem(t *testing.T) {
	e, st := inboxEnv(t)
	_ = st.CreateInbox("git-hub")
	p := DefaultPermissions()
	p.Actions.Send = false
	e.tools.Perms = func() Permissions { return p }
	must(t)(e.tools.ListInboxes(ctx))
	if _, err := e.tools.CreateInbox(ctx, "other"); err == nil {
		t.Error("changes need send")
	}
	if _, _, err := e.tools.AddSender(ctx, "hub", []string{"git-hub"}, "", nil); err == nil {
		t.Error("keys need send")
	}
	p.Actions.Read = false
	if _, err := e.tools.ListInboxes(ctx); err == nil {
		t.Error("listing needs read")
	}
	if !(Permissions{Actions: proto.OrchestratorActions{Read: true}}).AllowsTool("inbox_log") ||
		(Permissions{Actions: proto.OrchestratorActions{Read: true}}).AllowsTool("add_sender") {
		t.Error("tool to action map")
	}
}

func TestInboxTools_Senders(t *testing.T) {
	e, st := inboxEnv(t)
	_ = st.CreateInbox("git-hub")
	out, key, err := e.tools.AddSender(ctx, "CyborgStudio hub", []string{"git-hub"}, "", nil)
	if err != nil || !strings.HasPrefix(key, "rk_") || !strings.Contains(out, key) || !strings.Contains(out, "docs/reference/inbox.md") {
		t.Fatalf("add_sender: %v %q\n%s", err, key, out)
	}
	if _, err := st.Post("git-hub", key, proto.InboxPostRequest{From: "hub", Title: "t"}); err != nil {
		t.Fatalf("the key posts: %v", err)
	}
	list := must(t)(e.tools.ListInboxes(ctx))
	if strings.Contains(list, key) || !strings.Contains(list, "CyborgStudio hub") {
		t.Errorf("senders listed, keys never:\n%s", list)
	}
	if _, _, err := e.tools.AddSender(ctx, "x", nil, "", []string{otherOrch}); err == nil {
		t.Error("a key for another orchestrator's personal inbox")
	}
	if _, _, err := e.tools.AddSender(ctx, "x", nil, "sometimes", nil); err == nil {
		t.Error("personal is '', 'all' or 'listed'")
	}
	_, k2, err := e.tools.AddSender(ctx, "to me", nil, "", []string{"me"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Post(inbox.Personal(selfChat), k2, proto.InboxPostRequest{From: "x", Title: "t"}); err != nil {
		t.Errorf("a key for its own personal inbox: %v", err)
	}
	id := st.Senders()[0].ID
	must(t)(e.tools.RevokeSender(ctx, id))
	if _, err := st.Post("git-hub", key, proto.InboxPostRequest{From: "hub", Title: "u"}); err == nil {
		t.Error("revoked key still posts")
	}
}

func TestInboxTools_PermissionAndLog(t *testing.T) {
	e, st := inboxEnv(t)
	_ = st.CreateInbox("git-hub")
	web := e.station.chats[0].ID
	must(t)(e.tools.SetInboxPermission(ctx, web, "act"))
	if st.Permission(web) != inbox.PermissionAct {
		t.Error("act")
	}
	if _, err := e.tools.SetInboxPermission(ctx, web, "always"); err == nil {
		t.Error("bad mode")
	}
	if _, err := e.tools.SetInboxPermission(ctx, otherOrch, "act"); err == nil {
		t.Error("another orchestrator's setting")
	}
	_ = st.Subscribe("git-hub", web)
	_, key, _ := e.tools.AddSender(ctx, "hub", []string{"git-hub"}, "", nil)
	_, _ = st.Post("git-hub", key, proto.InboxPostRequest{From: "hub", Title: "first"})
	second, _ := st.Post("git-hub", key, proto.InboxPostRequest{From: "hub", Title: "second"})
	_ = st.MarkRead(web, []inbox.Message{{ID: second.ID, Inbox: "git-hub"}})
	out := must(t)(e.tools.InboxLog(ctx, "git-hub", 10))
	if i, j := strings.Index(out, "hub: second"), strings.Index(out, "hub: first"); i < 0 || j < 0 || i > j {
		t.Errorf("newest first:\n%s", out)
	}
	if !strings.Contains(out, "escape-fix: read up to "+second.ID) {
		t.Errorf("per-subscriber state:\n%s", out)
	}
	_, _ = st.PostInternal(inbox.Personal(selfChat), inbox.Message{From: "web / fix", Title: "finished: ok"})
	if out := must(t)(e.tools.InboxLog(ctx, "me", 10)); !strings.Contains(out, "finished: ok") {
		t.Errorf("its own personal inbox:\n%s", out)
	}
	if _, err := e.tools.InboxLog(ctx, otherOrch, 10); err == nil {
		t.Error("another orchestrator's personal inbox")
	}
}

func TestInboxTools_NoStore(t *testing.T) {
	e := newToolEnv(t)
	if _, err := e.tools.ListInboxes(ctx); err == nil || !strings.Contains(err.Error(), "not available") {
		t.Errorf("no store: %v", err)
	}
}
