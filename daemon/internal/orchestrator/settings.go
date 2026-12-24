package orchestrator

// Launch settings: which flags the orchestrator pane starts with and the
// role prompt it is given. Stored in the orchestrator's folder so every
// orchestrator on this daemon shares them.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"

	"github.com/rudie-verweij/reck-connect/daemon/internal/settingsdb"
)

const settingsFile = "settings.json"

// MaxPromptChars is the longest role prompt accepted, in characters.
const MaxPromptChars = 20_000

// Limits on the orchestrator's own flags, against a runaway field.
const (
	maxExtraArgs     = 64
	maxExtraArgChars = 4096
)

// Settings are the orchestrator's launch settings.
type Settings struct {
	// UsePaneDefaults launches the orchestrator with the extras the app
	// sends for regular Claude panes. When false, ExtraArgs are used.
	UsePaneDefaults bool `json:"use_pane_defaults"`
	// ExtraArgs are the orchestrator's own flags.
	ExtraArgs []string `json:"extra_args"`
	// Prompt is the role prompt. Empty means the built-in one.
	Prompt string `json:"prompt"`
	// LastAppExtras are the flags the app last sent when it opened the
	// orchestrator, so the daemon can start it the same way on its own.
	// Nil means the app never sent any. Not set through PUT.
	LastAppExtras []string `json:"last_app_extras"`
	// ChatStart is how the chats the orchestrators open start; nil is
	// the built-in default (Opus, remote control on).
	ChatStart *proto.ChatStartSettings `json:"chat_start,omitempty"`
}

// DefaultSettings are the settings of a folder with no settings file.
func DefaultSettings() Settings { return Settings{UsePaneDefaults: true} }

// DefaultPrompt is the built-in role prompt.
func DefaultPrompt() string { return rolePrompt }

// EffectivePrompt is the role prompt the pane is started with.
func (s Settings) EffectivePrompt() string {
	if s.Prompt == "" {
		return rolePrompt
	}
	return s.Prompt
}

// Validate reports settings that cannot be stored. folder is the
// orchestrator's working directory, against which path flags are checked.
func (s Settings) Validate(folder string) error {
	if n := utf8.RuneCountInString(s.Prompt); n > MaxPromptChars {
		return fmt.Errorf("prompt is %d characters; at most %d", n, MaxPromptChars)
	}
	if len(s.ExtraArgs) > maxExtraArgs {
		return fmt.Errorf("at most %d flags", maxExtraArgs)
	}
	for _, a := range s.ExtraArgs {
		if utf8.RuneCountInString(a) > maxExtraArgChars {
			return fmt.Errorf("a flag is longer than %d characters", maxExtraArgChars)
		}
	}
	if err := validateChatStartSettings(s.ChatStart); err != nil {
		return err
	}
	if _, dropped := userLaunchArgs(s.ExtraArgs, folder); len(dropped) > 0 {
		return fmt.Errorf("the orchestrator does not take %s (allowed: %s)", strings.Join(dropped, " "), allowedFlagList())
	}
	return nil
}

func allowedFlagList() string {
	names := make([]string, 0, len(allowedSwitches)+len(allowedValued))
	for n := range allowedSwitches {
		names = append(names, n)
	}
	for n := range allowedValued {
		names = append(names, n+" <value>")
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// normalized stores the built-in prompt as empty, so it follows updates
// to the built-in one, and never returns a nil flag list.
func (s Settings) normalized() Settings {
	out := Settings{UsePaneDefaults: s.UsePaneDefaults, Prompt: s.Prompt, ChatStart: tidyChatStart(s.ChatStart)}
	if strings.TrimSpace(out.Prompt) == "" || out.Prompt == rolePrompt {
		out.Prompt = ""
	}
	out.ExtraArgs = append([]string{}, s.ExtraArgs...)
	if s.LastAppExtras != nil {
		out.LastAppExtras = append([]string{}, s.LastAppExtras...)
	}
	return out
}

// LoadSettings reads the settings in folder. A missing file gives the
// defaults; a field missing from the file keeps its default.
func LoadSettings(folder string) (Settings, error) {
	return LoadSettingsFrom(settingsdb.File(filepath.Join(folder, settingsFile)), folder)
}

// LoadSettingsFrom reads the settings kept in b (a file, or a reck.db
// row); folder is the orchestrator's folder, for validation.
func LoadSettingsFrom(b settingsdb.Blob, folder string) (Settings, error) {
	s := DefaultSettings()
	raw, err := b.Load()
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return DefaultSettings(), err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return DefaultSettings(), fmt.Errorf("orchestrator settings: %w", err)
	}
	// A bad start configuration costs only itself, not the prompt and flags.
	if err := validateChatStartSettings(s.ChatStart); err != nil {
		slog.Warn("orchestrator settings: start configuration dropped", "err", err)
		s.ChatStart = nil
	}
	if err := s.Validate(folder); err != nil {
		return DefaultSettings(), fmt.Errorf("orchestrator settings: %w", err)
	}
	return s.normalized(), nil
}

// SaveSettings writes the settings to folder, readable by the owner only.
func SaveSettings(folder string, s Settings) error {
	return SaveSettingsTo(settingsdb.File(filepath.Join(folder, settingsFile)), s)
}

// SaveSettingsTo stores the settings in b.
func SaveSettingsTo(b settingsdb.Blob, s Settings) error {
	raw, err := json.MarshalIndent(s.normalized(), "", "  ")
	if err != nil {
		return err
	}
	return b.Save(append(raw, '\n'))
}

// The orchestrator takes only these user flags: the ones the app's Claude
// launch settings are used for that cannot weaken or shadow its fixed
// flags. Anything else (--settings, tool lists, --mcp-config, --print,
// permission or session flags, positional words) is dropped, token by
// token. Spaced and "=" forms are both accepted.
var (
	allowedSwitches = map[string]bool{
		"--remote-control":   true,
		"--chrome":           true,
		"--no-chrome":        true,
		"--verbose":          true,
		"--enable-auto-mode": true,
	}
	allowedValued = map[string]bool{
		"--model":          true,
		"--fallback-model": true,
		"--effort":         true,
		"--betas":          true,
		"--add-dir":        true,
	}
)

// userLaunchArgs keeps the user flags the orchestrator takes and reports
// the tokens it dropped. folder is the orchestrator's working directory,
// which bounds --add-dir as it does for any pane.
func userLaunchArgs(args []string, folder string) (kept, dropped []string) {
	kept = []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, value, hasValue := strings.Cut(a, "=")
		switch {
		case allowedSwitches[a]:
			kept = append(kept, a)
		case allowedValued[name] && hasValue:
			if value == "" || strings.HasPrefix(value, "-") || pty.ValidateClaudeExtraArgs([]string{a}, folder) != nil {
				dropped = append(dropped, a)
				continue
			}
			kept = append(kept, a)
		case allowedValued[a]:
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "-") {
				dropped = append(dropped, a)
				continue
			}
			pair := []string{a, args[i+1]}
			i++
			if args[i] == "" || pty.ValidateClaudeExtraArgs(pair, folder) != nil {
				dropped = append(dropped, pair...)
				continue
			}
			kept = append(kept, pair...)
		default:
			dropped = append(dropped, a)
		}
	}
	return kept, dropped
}
