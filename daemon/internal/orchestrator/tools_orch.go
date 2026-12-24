package orchestrator

// Tools about the orchestrators themselves (#283, round 2): which are
// open, hidden or closed, and, for the main one only, adding a work
// session. Who may start an orchestrator matters: it is a Claude process
// that runs with permission prompts skipped.

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// orchestratorAdmin is what these tools need from the controller.
type orchestratorAdmin interface {
	List() []Info
	CreateWithNotes(name, notes string) (Info, error)
	ChatIDOf(id string) string
	InboxStandIns(chatID string) []string
}

// ListOrchestrators lists every orchestrator with its state.
func (t *Tools) ListOrchestrators(_ context.Context) (string, error) {
	if err := t.allow(ActionRead); err != nil {
		return "", err
	}
	if t.Orchestrators == nil {
		return "", errors.New("no orchestrators here")
	}
	var b strings.Builder
	for _, i := range t.Orchestrators.List() {
		state := "open"
		switch {
		case i.Closed:
			state = "closed"
		case i.Hidden:
			state = "hidden"
		}
		if i.ID == t.Orchestrator {
			state += ", you"
		}
		fmt.Fprintf(&b, "%s (%s): %s%s\n", i.Name, i.ID, state, t.inboxRoutes(i.ID))
	}
	return b.String(), nil
}

// CreateOrchestrator adds an orchestrator with its own notes file.
func (t *Tools) CreateOrchestrator(_ context.Context, name, notes string) (string, error) {
	if t.Orchestrator != FirstID {
		return "", errors.New("only the main orchestrator may create orchestrators")
	}
	if err := t.allow(ActionOpen); err != nil {
		return "", err
	}
	if t.Orchestrators == nil {
		return "", errors.New("no orchestrators here")
	}
	info, err := t.Orchestrators.CreateWithNotes(name, notes)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Created %s (%s). It appears as a tab in the Orchestrate view; its notes are in %s.", info.Name, info.ID, notesRel(info.ID)), nil
}
