package orchestrator

import (
	"errors"
	"fmt"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/proto"
)

// requestOutcome is a request's report outcome (delivery.RequestStatus).
const requestOutcome = "request"

// Request delivers a chat's request (tell_orchestrator, #280) to the
// orchestrator it names, here, straight into its inbox, and says what
// became of it so the chat can be told. Unlike a report it is delivered
// with reports off, but only from a project the orchestrator may see.
func (c *Controller) Request(rep proto.ChatReport) (string, error) {
	if rep.OrchestratorMachine == c.cfg.Machine && rep.Orchestrator != "" && c.closed(rep.Orchestrator) {
		return "", fmt.Errorf("the orchestrator this chat is attached to (%s) is closed; nothing was sent. Ask the user in the pane", c.nameOf(rep.Orchestrator))
	}
	if rep.OrchestratorMachine == c.cfg.Machine && rep.Orchestrator == "" {
		return "", errors.New("no orchestrator is attached to this chat; nothing was sent. Ask the user in the pane")
	}
	id, ok := c.recipient(rep)
	if !ok {
		return "", errors.New("the orchestrator is on another machine")
	}
	if _, ok := c.instance(id); !ok || c.closed(id) {
		return "", fmt.Errorf("there is no orchestrator %q here", id)
	}
	if p := c.permsFor(id); p.Projects.Mode != ScopeAll {
		machine, projectID, _, _, err := chats.ParseID(rep.ChatID)
		if err != nil || !p.AllowsProject(machine, projectID) {
			return "", errors.New("the orchestrator may not see this project")
		}
	}
	chatID := c.chatIDFor(id)
	if chatID == "" || c.cfg.ReportInbox == nil {
		return "", errors.New("the orchestrator is not running")
	}
	if err := c.cfg.ReportInbox(chatID, rep); err != nil {
		return "", fmt.Errorf("the request could not be stored: %w", err)
	}
	return "delivered to " + c.nameOf(id), nil
}

// nameOf is orchestrator id's name, or the id when it has none.
func (c *Controller) nameOf(id string) string {
	if e, ok := c.entryOf(id); ok && e.Name != "" {
		return e.Name
	}
	return id
}
