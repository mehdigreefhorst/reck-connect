package orchestrator

// Each orchestrator's own notes file (#283), next to the shared CLAUDE.md:
// notes/<id>.md in the orchestrators' folder. CLAUDE.md is what every
// orchestrator knows; a notes file is what one work session knows. The
// user fills it when creating the orchestrator, or another orchestrator
// writes it. It is named in that orchestrator's system prompt rather than
// pasted in, so it can grow and change without a restart and costs no
// room in the 16 KiB a system prompt may have.

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	notesDir = "notes"
	// MaxNotesChars bounds notes written through the daemon.
	MaxNotesChars = 8000
)

// ErrInvalidNotes marks notes refused by WriteNotes.
var ErrInvalidNotes = errors.New("invalid orchestrator notes")

// notesRel is orchestrator id's notes file, relative to the folder. Ids
// are "main" or "o-" and hex, so they are safe as a file name.
func notesRel(id string) string { return filepath.Join(notesDir, id+".md") }

// ownPreamble is what orchestrator id's system prompt says about it
// alone: where its notes are, then the user's extra instructions.
func ownPreamble(id, name, extra string) string {
	notes := fmt.Sprintf("Your own notes, for you alone, are in %s in your working folder (it may not exist yet). Read it before your first task. Write there what holds for this orchestrator only; CLAUDE.md stays shared by every orchestrator.", notesRel(id))
	if more := extraInstructionsPreamble(name, extra); more != "" {
		return notes + "\n\n" + more
	}
	return notes
}

// ValidateNotes refuses notes WriteNotes would refuse.
func ValidateNotes(text string) error {
	if n := utf8.RuneCountInString(strings.TrimSpace(text)); n > MaxNotesChars {
		return fmt.Errorf("%w: the notes are %d characters; at most %d", ErrInvalidNotes, n, MaxNotesChars)
	}
	return nil
}

// WriteNotes replaces orchestrator id's notes file with text.
func (c *Controller) WriteNotes(id, text string) error {
	if _, ok := c.entryOf(id); !ok {
		return fmt.Errorf("%w: %s", ErrUnknownOrchestrator, id)
	}
	if err := ValidateNotes(text); err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if err := os.MkdirAll(filepath.Join(c.folder, notesDir), 0o700); err != nil {
		return fmt.Errorf("orchestrator notes folder: %w", err)
	}
	if text != "" {
		text += "\n"
	}
	if err := writeFileAtomic(filepath.Join(c.folder, notesRel(id)), []byte(text), 0o600); err != nil {
		return fmt.Errorf("orchestrator notes: %w", err)
	}
	return nil
}

// isNotesFile reports whether a cleaned path is a notes file in folder.
func isNotesFile(folder, path string) bool {
	return filepath.Dir(path) == filepath.Join(folder, notesDir) && strings.HasSuffix(path, ".md")
}

// CreateWithNotes adds an orchestrator under name with its notes file.
// The notes are checked first; if they cannot be written the orchestrator
// is removed again, so a retry does not leave two of the same session.
func (c *Controller) CreateWithNotes(name, notes string) (Info, error) {
	if err := ValidateNotes(notes); err != nil {
		return Info{}, err
	}
	info, err := c.Create(name)
	if err != nil || strings.TrimSpace(notes) == "" {
		return info, err
	}
	if err := c.WriteNotes(info.ID, notes); err != nil {
		slog.Warn("orchestrator: notes of a new orchestrator not written; removing it", "orchestrator", info.ID, "err", err)
		if rmErr := c.Remove(info.ID); rmErr != nil {
			slog.Error("orchestrator: could not remove it again", "orchestrator", info.ID, "err", rmErr)
		}
		return Info{}, err
	}
	return info, nil
}
