package orchestrator

import (
	"fmt"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// builtInChatStart is how chats start when the user set nothing (#243):
// Opus, with remote control, whatever /model saved as Claude Code's default.
var builtInChatStart = proto.ChatStart{Model: "opus", RemoteControl: "on"}

// DefaultChatStart is the start configuration when the user set none.
func DefaultChatStart() proto.ChatStartSettings {
	return proto.ChatStartSettings{Default: builtInChatStart, Projects: map[string]proto.ChatStart{}}
}

// tidyChatStart copies cfg without project rows that set nothing.
func tidyChatStart(cfg *proto.ChatStartSettings) *proto.ChatStartSettings {
	if cfg == nil {
		return nil
	}
	out := proto.ChatStartSettings{Default: cfg.Default, Projects: map[string]proto.ChatStart{}}
	for id, p := range cfg.Projects {
		if p != (proto.ChatStart{}) {
			out.Projects[id] = p
		}
	}
	return &out
}

// ResolveChatStart is how a chat opened in projectID starts: the call's
// own choices, then the project's, then the default, field by field.
func ResolveChatStart(cfg *proto.ChatStartSettings, projectID string, call proto.ChatStart) proto.ChatStart {
	def, proj := builtInChatStart, proto.ChatStart{}
	if cfg != nil {
		def, proj = cfg.Default, cfg.Projects[projectID]
	}
	pick := func(vals ...string) string {
		for _, v := range vals {
			if v != "" {
				return v
			}
		}
		return ""
	}
	return proto.ChatStart{
		Model:         pick(call.Model, proj.Model, def.Model),
		Effort:        pick(call.Effort, proj.Effort, def.Effort),
		RemoteControl: pick(call.RemoteControl, proj.RemoteControl, def.RemoteControl),
	}
}

// maxChatStartProjects bounds the per-project rows a settings file keeps.
const maxChatStartProjects = 500

func validateChatStartSettings(cfg *proto.ChatStartSettings) error {
	if cfg == nil {
		return nil
	}
	if len(cfg.Projects) > maxChatStartProjects {
		return fmt.Errorf("chat start: at most %d projects", maxChatStartProjects)
	}
	if err := pty.ValidateChatStart(&cfg.Default); err != nil {
		return fmt.Errorf("chat start default: %w", err)
	}
	for id, p := range cfg.Projects {
		if err := pty.ValidateChatStart(&p); err != nil {
			return fmt.Errorf("chat start for %s: %w", id, err)
		}
	}
	return nil
}
