package orchestrator

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestDefaultPermissions_AllowEverything(t *testing.T) {
	p := DefaultPermissions()
	if p.Projects.Mode != ScopeAll || !p.Reports || p.Launch.RemoteControl != RemoteInherit {
		t.Fatalf("defaults = %+v", p)
	}
	for _, a := range allActions {
		if !p.Allows(a) {
			t.Errorf("default must allow %s", a)
		}
	}
	if !p.AllowsProject("station", "web") || !p.AllowsProject("local:0123abcd", "notes") {
		t.Fatal("default must allow every project")
	}
	if p.Inbox {
		t.Fatal("the inbox is reserved and off")
	}
}

func TestPermissions_PartialJSONKeepsDefaults(t *testing.T) {
	var p Permissions
	if err := json.Unmarshal([]byte(`{"actions":{"send":false},"launch":{"model":"opus"}}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.Allows(ActionSend) || !p.Allows(ActionRead) || !p.Allows(ActionClose) {
		t.Fatalf("actions = %+v", p.Actions)
	}
	if p.Launch.Model != "opus" || p.Launch.RemoteControl != RemoteInherit || !p.Reports || p.Projects.Mode != ScopeAll {
		t.Fatalf("missing fields must keep their defaults: %+v", p)
	}
}

func TestRegistry_LegacyEntriesGetDefaultPermissions(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"orchestrators":[{"id":"main","name":"Orchestrator","adopted":true},{"id":"o-0123abcd","name":"Ops","adopted":true}]}`
	if err := os.WriteFile(filepath.Join(dir, registryFile), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := loadRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if got := e.permissions(); !got.Allows(ActionSend) || got.Projects.Mode != ScopeAll || !got.Reports {
			t.Errorf("%s: a legacy entry must allow everything: %+v", e.ID, got)
		}
	}
	// A missing file too.
	entries, _ = loadRegistry(t.TempDir())
	if p := entries[0].permissions(); !p.Allows(ActionPlace) {
		t.Fatal("no file: the first orchestrator must allow everything")
	}
}

func TestRegistry_DamagedPermissionsAllowNothing(t *testing.T) {
	dir := t.TempDir()
	raw := `{"orchestrators":[{"id":"o-0123abcd","name":"Ops","permissions":{"projects":{"mode":"bogus"}}}]}`
	if err := os.WriteFile(filepath.Join(dir, registryFile), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	entries, err := loadRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := entries[1].permissions()
	for _, a := range allActions {
		if p.Allows(a) {
			t.Errorf("damaged permissions must not allow %s", a)
		}
	}
	if p.AllowsProject("station", "web") || p.Reports {
		t.Fatalf("damaged permissions must fail closed: %+v", p)
	}
}

func TestPermissions_StoredWithEntry(t *testing.T) {
	dir := t.TempDir()
	p := DefaultPermissions()
	p.Actions.Close = false
	p.Projects = proto.OrchestratorProjectScope{Mode: ScopeList, List: []proto.OrchestratorProject{{Machine: MachineStation, ProjectID: "web"}}}
	if err := saveRegistry(dir, []entry{{ID: FirstID, Name: "Orchestrator", Adopted: true, Permissions: &p}}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, registryFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the list must be 0600: %v %v", info.Mode(), err)
	}
	entries, err := loadRegistry(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := entries[0].permissions()
	if got.Allows(ActionClose) || got.Projects.Mode != ScopeList || !got.AllowsProject("station", "web") || got.AllowsProject("station", "api") {
		t.Fatalf("round trip = %+v", got)
	}
}

func TestPermissions_AllowsProject(t *testing.T) {
	p := DefaultPermissions()
	p.Projects = proto.OrchestratorProjectScope{Mode: ScopeList, List: []proto.OrchestratorProject{
		{Machine: MachineStation, ProjectID: "web"}, {Machine: MachineMac, ProjectID: "notes"}}}
	cases := []struct {
		machine, project string
		want             bool
	}{
		{"station", "web", true},
		{"station", "notes", false},
		{"local:0123abcd", "notes", true},
		{"local:0123abcd", "web", false},
		{"station", "", false},
	}
	for _, c := range cases {
		if got := p.AllowsProject(c.machine, c.project); got != c.want {
			t.Errorf("%s/%s: got %v", c.machine, c.project, got)
		}
	}
	if (Permissions{}).AllowsProject("station", "web") {
		t.Fatal("the zero value must allow nothing (fail closed)")
	}
}

func TestPermissions_Validate(t *testing.T) {
	ok := DefaultPermissions()
	if err := ok.Validate(); err != nil {
		t.Fatalf("defaults must validate: %v", err)
	}
	many := make([]proto.OrchestratorProject, MaxPermissionProjects+1)
	for i := range many {
		many[i] = proto.OrchestratorProject{Machine: MachineStation, ProjectID: "p" + strings.Repeat("x", i%10)}
	}
	cases := map[string]func(p *Permissions){
		"mode": func(p *Permissions) { p.Projects.Mode = "some" },
		"machine": func(p *Permissions) {
			p.Projects.List = []proto.OrchestratorProject{{Machine: "laptop", ProjectID: "web"}}
		},
		"project id": func(p *Permissions) {
			p.Projects.List = []proto.OrchestratorProject{{Machine: "station", ProjectID: "../etc"}}
		},
		"hidden project": func(p *Permissions) {
			p.Projects.List = []proto.OrchestratorProject{{Machine: "station", ProjectID: ProjectID}}
		},
		"too many":          func(p *Permissions) { p.Projects.List = many },
		"effort":            func(p *Permissions) { p.Launch.Effort = "extreme" },
		"model":             func(p *Permissions) { p.Launch.Model = "--dangerously-skip-permissions" },
		"model spaces":      func(p *Permissions) { p.Launch.Model = "opus --print" },
		"remote control":    func(p *Permissions) { p.Launch.RemoteControl = "maybe" },
		"instructions long": func(p *Permissions) { p.ExtraInstructions = strings.Repeat("a", MaxExtraInstructionsChars+1) },
		"instructions ctl":  func(p *Permissions) { p.ExtraInstructions = "hi\x1b[2J" },
	}
	for name, mutate := range cases {
		p := DefaultPermissions()
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
	good := DefaultPermissions()
	good.Launch = proto.OrchestratorLaunchPrefs{Model: "claude-opus-4-5[1m]", Effort: "high", RemoteControl: RemoteOff}
	good.ExtraInstructions = "Only the web project.\nBe brief.\tThanks."
	good.Projects = proto.OrchestratorProjectScope{Mode: ScopeList, List: []proto.OrchestratorProject{{Machine: MachineMac, ProjectID: "notes"}}}
	if err := good.Validate(); err != nil {
		t.Fatalf("valid permissions refused: %v", err)
	}
}

func TestPermissions_NormalizedDedupesAndNeverNil(t *testing.T) {
	p := DefaultPermissions()
	p.Projects.List = []proto.OrchestratorProject{{Machine: "station", ProjectID: "web"}, {Machine: "station", ProjectID: "web"}}
	p.ExtraInstructions = "  hi  \n"
	n := p.normalized()
	if len(n.Projects.List) != 1 || n.ExtraInstructions != "hi" {
		t.Fatalf("normalized = %+v", n)
	}
	if DefaultPermissions().normalized().Projects.List == nil {
		t.Fatal("the list must never be nil on the wire")
	}
}

func TestLaunchOverrides(t *testing.T) {
	base := []string{"--remote-control", "--model", "sonnet", "--effort=low", "--chrome"}
	cases := []struct {
		name string
		l    proto.OrchestratorLaunchPrefs
		want []string
	}{
		{"inherit", proto.OrchestratorLaunchPrefs{RemoteControl: RemoteInherit}, base},
		{"model and effort", proto.OrchestratorLaunchPrefs{Model: "opus", Effort: "high", RemoteControl: RemoteInherit},
			[]string{"--remote-control", "--chrome", "--model", "opus", "--effort", "high"}},
		{"remote off", proto.OrchestratorLaunchPrefs{RemoteControl: RemoteOff},
			[]string{"--model", "sonnet", "--effort=low", "--chrome"}},
	}
	for _, c := range cases {
		if got := applyLaunchPrefs(base, c.l); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	on := applyLaunchPrefs([]string{"--chrome"}, proto.OrchestratorLaunchPrefs{RemoteControl: RemoteOn})
	if !slices.Equal(on, []string{"--chrome", "--remote-control"}) {
		t.Fatalf("remote on: %v", on)
	}
	if again := applyLaunchPrefs([]string{"--remote-control"}, proto.OrchestratorLaunchPrefs{RemoteControl: RemoteOn}); len(again) != 1 {
		t.Fatalf("remote on must not repeat the flag: %v", again)
	}
}

func TestToolActions_EveryToolHasExactlyOne(t *testing.T) {
	want := []string{"add_sender", "answer_question", "attach_chat", "close_chat", "create_inbox", "create_orchestrator", "inbox_log", "list_chats", "list_inboxes", "list_orchestrators", "list_projects",
		"open_chat", "pause_inbox", "place_chat", "read_chat", "remove_chat", "resume_chat", "revoke_sender", "search_chats",
		"send_message", "set_chat_model", "set_inbox_permission", "set_inbox_wait", "show_chat", "subscribe_chat", "unarchive_project", "unsubscribe_chat"}
	var got []string
	for name, a := range toolActions {
		got = append(got, name)
		if !slices.Contains(allActions, a) {
			t.Errorf("%s maps to unknown action %q", name, a)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("mapped tools %v, want %v", got, want)
	}
}
