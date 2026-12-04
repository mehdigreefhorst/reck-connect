package orchestrator

// The tools under the calling orchestrator's permissions. Every tool
// method checks its action first, and every chat or project it touches
// is checked against the allowed projects, on this daemon and on the
// peer alike. The permissions are read on every call, so a change
// applies at once.

import (
	"errors"
	"fmt"
)

// errProjectNotAllowed is what a chat or project outside the allowed
// ones gets. It does not say whether the chat exists.
var errProjectNotAllowed = errors.New("that chat or project is not one this orchestrator may use (see its settings in the Reck app)")

// perms are the permissions the tools act under. Tools made without a
// source (tests, older callers) allow everything.
func (t *Tools) perms() Permissions {
	if t.Perms == nil {
		return DefaultPermissions()
	}
	return t.Perms()
}

// allow refuses a call whose action is off.
func (t *Tools) allow(a Action) error {
	if !t.perms().Allows(a) {
		return fmt.Errorf("this orchestrator is not allowed to %s (see its settings in the Reck app)", actionPhrase[a])
	}
	return nil
}

var actionPhrase = map[Action]string{
	ActionRead:  "list, search or read chats",
	ActionSend:  "send messages into chats",
	ActionOpen:  "open or resume chats",
	ActionClose: "close chats",
	ActionPlace: "place or show chats on the user's screen",
}

// searchScope is the projects a search on machine is narrowed to: nil for
// every project, and none when no project there is allowed. Hits are
// still checked one by one afterwards (an older peer ignores the scope).
func (t *Tools) searchScope(machine string) (projects []string, none bool) {
	p := t.perms()
	if p.Projects.Mode == ScopeAll {
		return nil, false
	}
	projects = []string{}
	if p.Projects.Mode == ScopeList {
		kind := machineKind(machine)
		for _, ref := range p.Projects.List {
			if ref.Machine == kind {
				projects = append(projects, ref.ProjectID)
			}
		}
	}
	return projects, len(projects) == 0
}

// allowedProject reports whether projectID on machine may be used.
func (t *Tools) allowedProject(machine, projectID string) bool {
	return t.perms().AllowsProject(machine, projectID)
}
