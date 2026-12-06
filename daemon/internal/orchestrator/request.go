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
	name := id
	if e, ok := c.entryOf(id); ok && e.Name != "" {
		name = e.Name
	}
	return "delivered to " + name, nil
}
