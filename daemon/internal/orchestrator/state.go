package orchestrator

// The daemon's own orchestrator state (every credential, the list with
// its permissions, the placed chats) lives in a folder beside the panes'
// working folder, never inside it: an orchestrator runs with permission
// prompts bypassed, and its working folder is the first place it looks.
// This keeps the files out of its way; it is not a security boundary,
// because a shell running as the same user can still read them.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// stateFolderName is the state folder, a sibling of folderName.
const stateFolderName = ".orchestrator-state"

// prepareState creates (or tightens) the state folder, mode 0700, and
// moves into it the state files an older daemon kept in the panes'
// folder.
func prepareState(root, folder string) (string, error) {
	state := filepath.Join(root, stateFolderName)
	if err := os.MkdirAll(state, 0o700); err != nil {
		return "", fmt.Errorf("orchestrator: create state folder: %w", err)
	}
	if err := os.Chmod(state, 0o700); err != nil {
		return "", fmt.Errorf("orchestrator: restrict state folder: %w", err)
	}
	if err := migrateState(folder, state); err != nil {
		return "", fmt.Errorf("orchestrator: move state out of %s: %w", folder, err)
	}
	return state, nil
}

// isStateFile reports whether name is a state file of an older daemon.
func isStateFile(name string) bool {
	switch {
	case name == registryFile, name == ".token", name == "view.json":
		return true
	case strings.HasPrefix(name, ".token-"):
		return extraIDRe.MatchString(strings.TrimPrefix(name, ".token-"))
	case strings.HasPrefix(name, "view-") && strings.HasSuffix(name, ".json"):
		return extraIDRe.MatchString(strings.TrimSuffix(strings.TrimPrefix(name, "view-"), ".json"))
	}
	return false
}

// migrateState moves every state file from folder to state, keeping its
// contents so running panes keep their tokens. A file state already has
// is the one in use; the copy left in folder is removed.
func migrateState(folder, state string) error {
	des, err := os.ReadDir(folder)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	for _, de := range des {
		name := de.Name()
		if !de.Type().IsRegular() || !isStateFile(name) {
			continue
		}
		from, to := filepath.Join(folder, name), filepath.Join(state, name)
		if _, err := os.Lstat(to); err == nil {
			if err := os.Remove(from); err != nil {
				return err
			}
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
		if err := os.Chmod(to, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// StateFolder is where the credentials, the list and the views are kept.
func (c *Controller) StateFolder() string { return c.state }
