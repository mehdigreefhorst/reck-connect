package orchestrator

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestMachineID_NamedStation(t *testing.T) {
	for name, want := range map[string]string{
		"":                      "station",
		"  ":                    "station",
		"radxa":                 "station:radxa",
		" radxa ":               "station:radxa",
		"rented-2":              "station:rented-2",
		strings.Repeat("a", 32): "station:" + strings.Repeat("a", 32),
	} {
		got, err := MachineID(true, name, t.TempDir())
		if err != nil || got != want {
			t.Errorf("MachineID(true, %q) = %q, %v; want %q", name, got, err, want)
		}
		if !ValidMachine(got) {
			t.Errorf("%q must be a valid machine", got)
		}
	}
}

func TestMachineID_RefusesABadName(t *testing.T) {
	for _, name := range []string{"Radxa", "ra dxa", "a|b", "a:b", "-a", "a/b", "a\nb", strings.Repeat("a", 33)} {
		if got, err := MachineID(true, name, t.TempDir()); err == nil {
			t.Errorf("MachineID(true, %q) = %q; want an error", name, got)
		}
	}
}

// The Mac's daemon keeps its own id, whatever its environment says.
func TestMachineID_NameIsForStationsOnly(t *testing.T) {
	got, err := MachineID(false, "radxa", t.TempDir())
	if err != nil || !strings.HasPrefix(got, "local:") {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestValidMachine_RefusesMalformedStations(t *testing.T) {
	for _, m := range []string{"station:", "station:A", "station:a|b", "stations", "station:a\n", "local:radxa"} {
		if ValidMachine(m) {
			t.Errorf("%q must not be valid", m)
		}
	}
}

// A list from before there were several stations says "station": that stays
// the home station, and never opens a project on an extra one, or on the Mac.
func TestPermissions_NameTheStation(t *testing.T) {
	p := DefaultPermissions()
	p.Projects = proto.OrchestratorProjectScope{Mode: ScopeList, List: []proto.OrchestratorProject{
		{Machine: "station", ProjectID: "web"},
		{Machine: "station:radxa", ProjectID: "wild"},
		{Machine: "mac", ProjectID: "notes"},
	}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		machine, project string
		want             bool
	}{
		{"station", "web", true},
		{"station:radxa", "web", false},
		{"local:0123abcd", "web", false},
		{"station:radxa", "wild", true},
		{"station:other", "wild", false},
		{"station", "wild", false},
		{"local:0123abcd", "notes", true},
		{"station:radxa", "notes", false},
	} {
		if got := p.AllowsProject(c.machine, c.project); got != c.want {
			t.Errorf("AllowsProject(%q, %q) = %v, want %v", c.machine, c.project, got, c.want)
		}
	}
}

func TestPermissions_ValidateRefusesOtherMachines(t *testing.T) {
	for _, m := range []string{"", "local:0123abcd", "station:", "station:Bad", "pi"} {
		p := DefaultPermissions()
		p.Projects = proto.OrchestratorProjectScope{Mode: ScopeList, List: []proto.OrchestratorProject{{Machine: m, ProjectID: "web"}}}
		if p.Validate() == nil {
			t.Errorf("machine %q must be refused", m)
		}
	}
	var p Permissions
	if err := json.Unmarshal([]byte(`{"projects":{"mode":"list","list":[{"machine":"station:radxa","project_id":"web"}]}}`), &p); err != nil {
		t.Fatal(err)
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}
