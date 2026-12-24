package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/rudie-verweij/reck-connect/proto"
)

// SetChatModel changes the model and/or reasoning effort of a chat that
// exists already, on either machine.
func (t *Tools) SetChatModel(ctx context.Context, chatID, model, effort string, anyway bool) (string, error) {
	if err := t.allow(ActionSend); err != nil {
		return "", err
	}
	if strings.TrimSpace(model) == "" && strings.TrimSpace(effort) == "" {
		return "", errors.New("name the model, the effort, or both")
	}
	b, c, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	res, err := b.SetModel(ctx, proto.ChatModelRequest{ChatID: c.ID, Model: model, Effort: effort, Anyway: anyway})
	if err != nil {
		if b.Machine() != t.Local.Machine() && strings.Contains(err.Error(), "operation not allowed") {
			return "", fmt.Errorf("the Reck app on %s cannot change a chat's model yet: update the Reck app on that Mac", b.Machine())
		}
		return "", t.peerErr(b, err)
	}
	name := c.ProjectName + " / " + c.Name
	if res.Status == proto.ChatModelUnchanged {
		return fmt.Sprintf("%s already uses %s. Nothing was changed.", name, chatModelText(res.After)), nil
	}
	change := fmt.Sprintf("%s: %s, was %s.", name, chatModelText(res.After), chatModelText(res.Before))
	switch {
	case res.Status == proto.ChatModelNextStart:
		return change + " The chat is not running, so this takes effect when it next starts.", nil
	case !res.Ready:
		return change + " The chat was restarted on the same conversation and is still starting.", nil
	}
	return change + " The chat was restarted on the same conversation. If Claude does not know this model, the chat says so on its next message.", nil
}

func chatModelText(m proto.ChatModel) string {
	word := func(v string) string {
		if v == "" {
			return "Claude Code's default"
		}
		return v
	}
	return "model " + word(m.Model) + ", effort " + word(m.Effort)
}
