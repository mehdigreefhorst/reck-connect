package orchestrator

// Launch settings: which flags the orchestrator pane starts with and the
// role prompt it is given. Stored in the orchestrator's folder so every
// orchestrator on this daemon shares them.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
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
	return pty.ValidateClaudeExtraArgs(userLaunchArgs(s.ExtraArgs), folder)
}

// normalized stores the built-in prompt as empty, so it follows updates
// to the built-in one, and never returns a nil flag list.
func (s Settings) normalized() Settings {
	out := Settings{UsePaneDefaults: s.UsePaneDefaults, Prompt: s.Prompt}
	if strings.TrimSpace(out.Prompt) == "" || out.Prompt == rolePrompt {
		out.Prompt = ""
	}
	out.ExtraArgs = append([]string{}, s.ExtraArgs...)
	return out
}

// LoadSettings reads the settings in folder. A missing file gives the
// defaults; a field missing from the file keeps its default.
func LoadSettings(folder string) (Settings, error) {
	s := DefaultSettings()
	raw, err := os.ReadFile(filepath.Join(folder, settingsFile))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return DefaultSettings(), err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return DefaultSettings(), fmt.Errorf("orchestrator settings: %w", err)
	}
	return s.normalized(), nil
}

// SaveSettings writes the settings to folder, readable by the owner only.
func SaveSettings(folder string, s Settings) error {
	raw, err := json.MarshalIndent(s.normalized(), "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(folder, ".settings-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(folder, settingsFile))
}

// droppedFlags are user flags the orchestrator never takes: they would
// change its permissions, its conversation or its role prompt, or they
// duplicate one of its fixed flags. The value says whether the flag is
// followed by a value (taken only when it does not look like a flag).
var droppedFlags = map[string]bool{
	"--dangerously-skip-permissions": false,
	"--permission-mode":              true,
	"--resume":                       true,
	"-r":                             true,
	"--session-id":                   true,
	"--continue":                     false,
	"-c":                             false,
	"--fork-session":                 false,
	"--name":                         true,
	"-n":                             true,
	"--append-system-prompt":         true,
	"--append-system-prompt-file":    true,
	"--system-prompt":                true,
	"--system-prompt-file":           true,
	"--cwd":                          true,
}

// userLaunchArgs removes the flags the orchestrator never takes from the
// user's flags. The orchestrator's fixed flags are added separately and
// cannot be affected by what is left.
func userLaunchArgs(args []string) []string {
	out := []string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, _, hasValue := strings.Cut(a, "=")
		takesValue, dropped := droppedFlags[name]
		if !dropped {
			out = append(out, a)
			continue
		}
		if !hasValue && takesValue && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
			i++
		}
	}
	return out
}
