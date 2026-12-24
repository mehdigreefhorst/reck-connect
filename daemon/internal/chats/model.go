package chats

import (
	"errors"
	"fmt"
	"strings"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// ErrBadModel: the request names no model or effort, or not a valid one.
var ErrBadModel = errors.New("not a model or effort")

// SetModel changes the model and/or effort of an existing Claude chat. An
// idle chat is restarted in place on the same conversation; a sleeping or
// closed one takes the change on its next start. See pty.SetChatModel.
func SetModel(m *pty.Manager, l *Lister, req proto.ChatModelRequest) (proto.ChatModelResponse, error) {
	req.Model, req.Effort = strings.TrimSpace(req.Model), strings.ToLower(strings.TrimSpace(req.Effort))
	if req.Model == "" && req.Effort == "" {
		return proto.ChatModelResponse{}, fmt.Errorf("%w: name a model, an effort, or both", ErrBadModel)
	}
	if err := pty.ValidateChatStart(&proto.ChatStart{Model: req.Model, Effort: req.Effort}); err != nil {
		return proto.ChatModelResponse{}, fmt.Errorf("%w: %v", ErrBadModel, err)
	}
	c, err := l.Find(req.ChatID)
	if err != nil {
		return proto.ChatModelResponse{}, err
	}
	if c.Kind != proto.PaneKindClaude || c.SessionID == "" {
		return proto.ChatModelResponse{}, fmt.Errorf("%w: this works for Claude chats only", pty.ErrModelNotChanged)
	}
	return m.SetChatModel(c.ProjectID, c.SessionID, c.PaneID, req)
}
