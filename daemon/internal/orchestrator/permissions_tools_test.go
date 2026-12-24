package orchestrator

import (
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

// withPerms makes the tools act under p, read anew on every call.
func (e *toolEnv) withPerms(p *Permissions) {
	e.tools.Perms = func() Permissions { return *p }
}

func onlyProjects(refs ...proto.OrchestratorProject) Permissions {
	p := DefaultPermissions()
	p.Projects = proto.OrchestratorProjectScope{Mode: ScopeList, List: refs}
	return p
}

func TestTools_ActionOffIsRefused(t *testing.T) {
	cases := []struct {
		action Action
		call   func(e *toolEnv) error
	}{
		{ActionRead, func(e *toolEnv) error { _, err := e.tools.ListProjects(ctx); return err }},
		{ActionRead, func(e *toolEnv) error { _, err := e.tools.ListChats(ctx, "", nil); return err }},
		{ActionRead, func(e *toolEnv) error { _, err := e.tools.SearchChats(ctx, "x"); return err }},
		{ActionRead, func(e *toolEnv) error { _, err := e.tools.ReadChat(ctx, "station|web|s:s-escape-fix", 5); return err }},
		{ActionSend, func(e *toolEnv) error {
			_, err := e.tools.SendMessage(ctx, "station|web|s:s-escape-fix", "hi")
			return err
		}},
		{ActionSend, func(e *toolEnv) error {
			_, err := e.tools.SetChatModel(ctx, "station|web|s:s-escape-fix", "sonnet", "", false)
			return err
		}},
		{ActionOpen, func(e *toolEnv) error {
			_, err := e.tools.OpenChat(ctx, "", "web", "a-chat", "", proto.ChatStart{})
			return err
		}},
		{ActionOpen, func(e *toolEnv) error { _, err := e.tools.ResumeChat(ctx, "station|web|s:s-old-work"); return err }},
		{ActionOpen, func(e *toolEnv) error { _, err := e.tools.UnarchiveProject(ctx, "", "attic"); return err }},
		{ActionClose, func(e *toolEnv) error { _, err := e.tools.CloseChat(ctx, "station|web|s:s-escape-fix"); return err }},
		{ActionPlace, func(e *toolEnv) error { _, err := e.tools.PlaceChat(ctx, "station|web|s:s-escape-fix"); return err }},
		{ActionPlace, func(e *toolEnv) error { _, err := e.tools.RemoveChat(ctx, "station|web|s:s-escape-fix"); return err }},
		{ActionPlace, func(e *toolEnv) error { _, err := e.tools.ShowChat(ctx, "station|web|s:s-escape-fix"); return err }},
	}
	for i, c := range cases {
		e := newToolEnv(t)
		p := DefaultPermissions()
		switch c.action {
		case ActionRead:
			p.Actions.Read = false
		case ActionSend:
			p.Actions.Send = false
		case ActionOpen:
			p.Actions.Open = false
		case ActionClose:
			p.Actions.Close = false
		case ActionPlace:
			p.Actions.Place = false
		}
		e.withPerms(&p)
		err := c.call(e)
		if err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("case %d (%s): want a refusal, got %v", i, c.action, err)
		}
		if len(e.station.calls) != 0 || len(e.local.calls) != 0 {
			t.Errorf("case %d (%s): a refused call must reach no daemon: %v %v", i, c.action, e.station.calls, e.local.calls)
		}
	}
}

func TestTools_ProjectFilter_ListsAndSearch(t *testing.T) {
	e := newToolEnv(t)
	p := onlyProjects(proto.OrchestratorProject{Machine: MachineStation, ProjectID: "web"}, proto.OrchestratorProject{Machine: MachineMac, ProjectID: "notes"})
	e.withPerms(&p)

	projects, err := e.tools.ListProjects(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(projects, "API") || strings.Contains(projects, "Attic") || !strings.Contains(projects, "Website · on station ·") || !strings.Contains(projects, "notes") {
		t.Fatalf("list_projects must show only allowed projects (web on the station only):\n%s", projects)
	}
	list, _ := e.tools.ListChats(ctx, "", nil)
	if strings.Contains(list, "sleeper") || !strings.Contains(list, "escape-fix") || !strings.Contains(list, "mac-chat") {
		t.Fatalf("list_chats:\n%s", list)
	}
	e.station.hits = []proto.ChatSearchHit{{Chat: e.station.chats[2]}, {Chat: e.station.chats[0]}}
	e.local.hits = []proto.ChatSearchHit{{Chat: e.local.chats[0]}}
	found, _ := e.tools.SearchChats(ctx, "x")
	if strings.Contains(found, "sleeper") || !strings.Contains(found, "escape-fix") || !strings.Contains(found, "mac-chat") {
		t.Fatalf("search_chats:\n%s", found)
	}
}

func TestTools_ProjectFilter_ChatTools(t *testing.T) {
	e := newToolEnv(t)
	// Only the Mac's notes project: every station chat is out of reach,
	// and so is a station project of the same name.
	p := onlyProjects(proto.OrchestratorProject{Machine: MachineMac, ProjectID: "notes"})
	e.withPerms(&p)
	station := "station|api|s:s-sleeper"
	for name, call := range map[string]func() error{
		"read":   func() error { _, err := e.tools.ReadChat(ctx, station, 5); return err },
		"send":   func() error { _, err := e.tools.SendMessage(ctx, station, "hi"); return err },
		"close":  func() error { _, err := e.tools.CloseChat(ctx, station); return err },
		"place":  func() error { _, err := e.tools.PlaceChat(ctx, station); return err },
		"show":   func() error { _, err := e.tools.ShowChat(ctx, station); return err },
		"resume": func() error { _, err := e.tools.ResumeChat(ctx, "station|web|s:s-old-work"); return err },
		"open":   func() error { _, err := e.tools.OpenChat(ctx, "", "web", "a-chat", "", proto.ChatStart{}); return err },
		"open on station": func() error {
			_, err := e.tools.OpenChat(ctx, "station", "notes", "a-chat", "", proto.ChatStart{})
			return err
		},
		"unarchive": func() error { _, err := e.tools.UnarchiveProject(ctx, "", "attic"); return err },
	} {
		if err := call(); err == nil {
			t.Errorf("%s: a chat or project outside the allowed ones must be refused", name)
		}
	}
	if len(e.station.calls) != 0 {
		t.Fatalf("nothing may reach the station: %v", e.station.calls)
	}
	if len(e.view.Placed()) != 0 {
		t.Fatalf("nothing may be placed: %v", e.view.Placed())
	}
	// The allowed project on the peer daemon works.
	mac := e.local.chats[0].ID
	if _, err := e.tools.SendMessage(ctx, mac, "hi"); err != nil {
		t.Fatalf("send to an allowed chat on the peer: %v", err)
	}
	if _, err := e.tools.OpenChat(ctx, "", "notes", "a-chat", "", proto.ChatStart{}); err != nil {
		t.Fatalf("open in an allowed project: %v", err)
	}
}

func TestTools_PermissionsReadOnEveryCall(t *testing.T) {
	e := newToolEnv(t)
	p := DefaultPermissions()
	e.withPerms(&p)
	if _, err := e.tools.ListChats(ctx, "", nil); err != nil {
		t.Fatal(err)
	}
	p.Actions.Read = false
	if _, err := e.tools.ListChats(ctx, "", nil); err == nil {
		t.Fatal("a change must apply to the next call, without a restart")
	}
}

func toolNames(t *testing.T, url string) []string {
	t.Helper()
	_, list := rpc(t, url, testOrchToken, "tools/list", map[string]any{})
	var names []string
	for _, tool := range list["result"].(map[string]any)["tools"].([]any) {
		names = append(names, tool.(map[string]any)["name"].(string))
	}
	slices.Sort(names)
	return names
}

func TestMCP_ToolListFollowsPermissions(t *testing.T) {
	e := newToolEnv(t)
	p := DefaultPermissions()
	e.withPerms(&p)
	srv := httptest.NewServer(NewMCPHandler(e.tools, func() string { return testOrchToken }))
	t.Cleanup(srv.Close)
	// create_orchestrator is only the main orchestrator's.
	if got := toolNames(t, srv.URL); len(got) != len(toolActions)-1 || slices.Contains(got, "create_orchestrator") {
		t.Fatalf("defaults list every tool but create_orchestrator: %v", got)
	}
	p.Actions.Send, p.Actions.Close, p.Actions.Place = false, false, false
	got := toolNames(t, srv.URL)
	want := []string{"inbox_log", "list_chats", "list_inboxes", "list_orchestrators", "list_projects", "open_chat", "read_chat", "resume_chat", "search_chats", "unarchive_project"}
	if !slices.Equal(got, want) {
		t.Fatalf("tools/list = %v, want %v", got, want)
	}
	// A hidden tool called anyway is refused, and reaches no daemon.
	_, resp := rpc(t, srv.URL, testOrchToken, "tools/call", map[string]any{"name": "send_message",
		"arguments": map[string]any{"chat": "station|web|s:s-escape-fix", "text": "hi"}})
	if result, ok := resp["result"].(map[string]any); ok {
		if isErr, _ := result["isError"].(bool); !isErr {
			t.Fatalf("a call to a tool that is off must fail: %v", resp)
		}
	}
	if len(e.station.calls) != 0 {
		t.Fatalf("the refused call reached the daemon: %v", e.station.calls)
	}
}
