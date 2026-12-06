package sessions

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/rudie-verweij/reck-connect/proto"
)

// fileBackend keeps each project's entries in <dir>/<project>.json.
type fileBackend struct{ dir string }

func (b fileBackend) pathFor(projectID string) string {
	return filepath.Join(b.dir, projectID+".json")
}

type fileFormat struct {
	Entries []Entry `json:"entries"`
}

// load reads the project's index file. Missing file → empty slice.
//
// Migration: rows missing the "kind" field (pre-Scope-B on-disk format)
// are promoted to Kind=="claude" in memory. The file is NOT rewritten
// here — migrated rows get persisted naturally the next time any write
// path (Upsert, Touch, SetLive, SetDisplayName) fires for that project.
// This keeps load cheap and loss-free: a read-only daemon observer
// doesn't mutate disk.
func (b fileBackend) load(projectID string) ([]Entry, error) {
	return readIndexFile(b.pathFor(projectID), projectID)
}

func readIndexFile(path, projectID string) ([]Entry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	var f fileFormat
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("parse session index for %s: %w", projectID, err)
	}
	for i := range f.Entries {
		if f.Entries[i].Kind == "" {
			f.Entries[i].Kind = proto.PaneKindClaude
		}
	}
	return f.Entries, nil
}

// save atomically writes the project's index file.
func (b fileBackend) save(projectID string, entries []Entry) error {
	path := b.pathFor(projectID)
	tmp := path + ".tmp"
	raw, err := json.MarshalIndent(fileFormat{Entries: entries}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
