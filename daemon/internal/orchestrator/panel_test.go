package orchestrator

import (
	"encoding/json"
	"errors"
	"testing"
)

// ownChatsOnly is what the view tells the satellite for orchestrator id.
func ownChatsOnly(t *testing.T, c *Controller, id string) bool {
	t.Helper()
	for _, o := range c.Snapshot().Orchestrators {
		if o.ID == id {
			return o.OwnChatsOnly
		}
	}
	t.Fatalf("orchestrator %s is not in the view", id)
	return false
}

func TestPanel_DefaultFirstAllOthersOwn(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session 6 Dec")
	if err != nil {
		t.Fatal(err)
	}
	if ownChatsOnly(t, e.ctl, FirstID) {
		t.Error("the first orchestrator shows every awake chat by default")
	}
	if !ownChatsOnly(t, e.ctl, info.ID) {
		t.Error("an added orchestrator shows only its own chats by default")
	}
}

func TestPanel_SettingOverridesDefault(t *testing.T) {
	e := newEnv(t)
	info, err := e.ctl.Create("Session")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, panel string
		want      bool
	}{
		{FirstID, PanelOwn, true},
		{info.ID, PanelAll, false},
		{info.ID, PanelDefault, true},
	} {
		p := DefaultPermissions()
		p.Panel = tc.panel
		if err := e.ctl.SetPermissions(tc.id, p); err != nil {
			t.Fatal(err)
		}
		if got := ownChatsOnly(t, e.ctl, tc.id); got != tc.want {
			t.Errorf("%s with panel %q: own only = %v, want %v", tc.id, tc.panel, got, tc.want)
		}
	}
}

func TestPanel_ValidateRefusesUnknown(t *testing.T) {
	p := DefaultPermissions()
	p.Panel = "some"
	if err := p.Validate(); !errors.Is(err, ErrInvalidPermissions) {
		t.Fatalf("an unknown panel value must be refused, got %v", err)
	}
}

func TestPanel_MissingFieldKeepsDefault(t *testing.T) {
	var p Permissions
	if err := json.Unmarshal([]byte(`{"reports": true}`), &p); err != nil {
		t.Fatal(err)
	}
	if p.Panel != PanelDefault {
		t.Fatalf("a stored entry from before the setting keeps the default, got %q", p.Panel)
	}
	if !p.OwnChatsOnly(false) || p.OwnChatsOnly(true) {
		t.Fatal("default: first all, others own")
	}
}
