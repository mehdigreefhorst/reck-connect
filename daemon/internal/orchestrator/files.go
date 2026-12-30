package orchestrator

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// preEditMatcher names the tools the pre-edit check covers.
	preEditMatcher = "Edit|Write|MultiEdit|NotebookEdit"
	// HookSubcommand is the daemon argument that runs the pre-edit hook.
	HookSubcommand = "orchestrator-pre-edit-hook"
	// preEditGrace is how long a retry of a refused edit is let through.
	preEditGrace = 10 * time.Minute
	// TokenEnv is the variable the orchestrator pane's credential is in.
	TokenEnv = "RECK_ORCH_TOKEN"
)

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// writeFiles lays out the orchestrator's folder. settings.json and
// mcp.json belong to the daemon and are rewritten every time; CLAUDE.md
// belongs to the user and is written only when it does not exist.
func writeFiles(folder, daemonURL, hookCommand string) error {
	if err := os.MkdirAll(filepath.Join(folder, ".claude"), 0o755); err != nil {
		return err
	}
	settings := map[string]any{"hooks": map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": preEditMatcher,
		"hooks": []any{map[string]any{
			"type":    "command",
			"command": shellQuote(hookCommand) + " " + HookSubcommand + " " + shellQuote(folder),
		}},
	}}}}
	raw, _ := json.MarshalIndent(settings, "", "  ")
	if err := writeFileAtomic(filepath.Join(folder, ".claude", "settings.json"), append(raw, '\n'), 0o644); err != nil {
		return err
	}
	mcp := map[string]any{"mcpServers": map[string]any{"reck": map[string]any{
		"type":    "http",
		"url":     strings.TrimRight(daemonURL, "/") + "/orchestrator/mcp",
		"headers": map[string]string{"Authorization": "Bearer ${" + TokenEnv + "}"},
	}}}
	raw, _ = json.MarshalIndent(mcp, "", "  ")
	if err := writeFileAtomic(filepath.Join(folder, "mcp.json"), append(raw, '\n'), 0o644); err != nil {
		return err
	}
	md := filepath.Join(folder, "CLAUDE.md")
	f, err := os.OpenFile(md, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(claudeMdTemplate)
	return err
}

// loadOrCreateToken returns an orchestrator credential kept in the folder
// under name, creating it on first use. It is stable across daemon
// restarts so a pane that outlives the daemon keeps working.
func loadOrCreateToken(folder, name string) (string, error) {
	path := filepath.Join(folder, name)
	if raw, err := os.ReadFile(path); err == nil {
		if tok := strings.TrimSpace(string(raw)); len(tok) >= 32 {
			return tok, os.Chmod(path, 0o600)
		}
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(b[:])
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	return tok, writeFileAtomic(path, []byte(tok+"\n"), 0o600)
}

// StationNameEnv names an extra station (see MachineID). Unset on the
// home station.
const StationNameEnv = "RECK_MACHINE"

// MachineID names a daemon in chat ids: "station" for the home station,
// "station:<name>" for an extra one, or "local:<8 hex>" for a satellite's
// local daemon, persisted in stateDir so it never changes. Chats and
// projects are stored under it, so a station gets its name before its
// first start. name is ignored for a local daemon.
func MachineID(station bool, name, stateDir string) (string, error) {
	if station {
		name = strings.TrimSpace(name)
		if name == "" {
			return MachineStation, nil
		}
		id := MachineStation + ":" + name
		if !namedStationRe.MatchString(id) {
			return "", fmt.Errorf("%s=%q is not a station name: use 1 to 32 lowercase letters, digits and hyphens, not starting with a hyphen", StationNameEnv, name)
		}
		return id, nil
	}
	path := filepath.Join(stateDir, "machine-id")
	if raw, err := os.ReadFile(path); err == nil {
		if id := strings.TrimSpace(string(raw)); regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(id) {
			return "local:" + id, nil
		}
	}
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	id := hex.EncodeToString(b[:])
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return "", err
	}
	return "local:" + id, writeFileAtomic(path, []byte(id+"\n"), 0o600)
}

var unsafeSessionChars = regexp.MustCompile(`[^A-Za-z0-9-]`)

// RunPreEditHook is the orchestrator's PreToolUse hook for file edits. It
// refuses the first attempt at a file with a question for the model, and
// lets a retry of the same file through for preEditGrace. It prints
// nothing to allow. It never blocks on input it cannot read: the check is
// a prompt for honesty, not a security boundary.
func RunPreEditHook(in io.Reader, out io.Writer, folder string, now time.Time) {
	var req struct {
		SessionID string `json:"session_id"`
		Cwd       string `json:"cwd"`
		ToolInput struct {
			FilePath     string `json:"file_path"`
			NotebookPath string `json:"notebook_path"`
		} `json:"tool_input"`
	}
	raw, err := io.ReadAll(io.LimitReader(in, 4<<20))
	if err != nil || json.Unmarshal(raw, &req) != nil {
		return
	}
	path := req.ToolInput.FilePath
	if path == "" {
		path = req.ToolInput.NotebookPath
	}
	if path == "" {
		return
	}
	if !filepath.IsAbs(path) && req.Cwd != "" {
		path = filepath.Join(req.Cwd, path)
	}
	path = filepath.Clean(path)
	if path == filepath.Join(folder, "CLAUDE.md") || isNotesFile(folder, path) {
		return
	}

	session := unsafeSessionChars.ReplaceAllString(req.SessionID, "_")
	if session == "" {
		session = "unknown"
	}
	stateDir := filepath.Join(folder, ".hook-state")
	statePath := filepath.Join(stateDir, session+".json")
	asked := map[string]int64{}
	if b, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(b, &asked)
	}
	if at, ok := asked[path]; ok && now.Sub(time.Unix(at, 0)) < preEditGrace && !now.Before(time.Unix(at, 0)) {
		return
	}
	for p, at := range asked { // forget expired questions
		if now.Sub(time.Unix(at, 0)) >= preEditGrace {
			delete(asked, p)
		}
	}
	asked[path] = now.Unix()
	if err := os.MkdirAll(stateDir, 0o700); err == nil {
		if b, err := json.Marshal(asked); err == nil {
			_ = writeFileAtomic(statePath, b, 0o600)
		}
	}
	decision := map[string]any{"hookSpecificOutput": map[string]any{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       "deny",
		"permissionDecisionReason": fmt.Sprintf("Reck check: did the user actually ask for this change to %s? If they did, retry the same edit. If they did not, ask them first.", path),
	}}
	_ = json.NewEncoder(out).Encode(decision)
}
