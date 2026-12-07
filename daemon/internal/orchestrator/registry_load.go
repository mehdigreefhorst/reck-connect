package orchestrator

// Reading the list of orchestrators. Damage is contained: a field of the
// wrong type damages its own entry only, which then keeps what could be
// read, may do nothing and is not started; a file that cannot be read at
// all is backed up and left alone, and the first orchestrator starts with
// nothing allowed.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// errRegistryDamaged: the list file could not be read at all.
var errRegistryDamaged = errors.New("orchestrator list damaged")

// loadRegistry reads the list. A missing file, or one without the first
// orchestrator, gets the first orchestrator unadopted at the front; an
// entry with a bad id is skipped. An unreadable file gives the first
// alone, locked, and errRegistryDamaged.
func loadRegistry(folder string) ([]entry, error) {
	first := entry{ID: FirstID, Name: firstName}
	path := filepath.Join(folder, registryFile)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return []entry{first}, nil
	}
	if err != nil {
		return []entry{lockedEntry(first)}, err
	}
	var body struct {
		Orchestrators []json.RawMessage `json:"orchestrators"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		backup, berr := backupDamaged(path, raw)
		if berr != nil {
			return []entry{lockedEntry(first)}, fmt.Errorf("%w: %v (backup failed: %v)", errRegistryDamaged, err, berr)
		}
		return []entry{lockedEntry(first)}, fmt.Errorf("%w: %v (copy kept at %s)", errRegistryDamaged, err, backup)
	}
	decoded := make([]entry, 0, len(body.Orchestrators))
	for _, item := range body.Orchestrators {
		if e, ok := decodeEntry(item); ok {
			decoded = append(decoded, e)
		}
	}
	return normalizeEntries(decoded), nil
}

// normalizeEntries applies the list's rules to what was read: the first
// orchestrator at the front (unadopted and named when it is missing),
// never closed; bad or repeated ids skipped; names cleaned; every other
// entry adopted.
func normalizeEntries(decoded []entry) []entry {
	first := entry{ID: FirstID, Name: firstName}
	out := []entry{first}
	seen := map[string]bool{}
	for _, e := range decoded {
		if !ValidID(e.ID) || e.ID == "" || seen[e.ID] {
			continue
		}
		seen[e.ID] = true
		if name, err := cleanName(e.Name); err == nil {
			e.Name = name
		} else if e.ID == FirstID {
			e.Name = firstName
		} else {
			e.Name = e.ID
		}
		if e.ID == FirstID {
			e.Closed = false
			out[0] = e
			continue
		}
		e.Adopted = true
		out = append(out, e)
	}
	return out
}

// decodeEntry reads one entry field by field, so one bad field does not
// lose the others. ok is false when it has no readable id.
func decodeEntry(item json.RawMessage) (entry, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(item, &fields); err != nil {
		return entry{}, false
	}
	var e entry
	if raw, ok := fields["id"]; !ok || json.Unmarshal(raw, &e.ID) != nil {
		return entry{}, false
	}
	damaged := false
	field := func(key string, dst any) {
		if raw, ok := fields[key]; ok && json.Unmarshal(raw, dst) != nil {
			damaged = true
		}
	}
	field("name", &e.Name)
	field("session_id", &e.SessionID)
	field("adopted", &e.Adopted)
	field("closed", &e.Closed)
	field("hidden", &e.Hidden)
	if raw, ok := fields["permissions"]; ok && string(raw) != "null" {
		var p Permissions
		if json.Unmarshal(raw, &p) != nil || p.Validate() != nil {
			// Damaged permissions must never widen what the user
			// narrowed: the orchestrator may do nothing until they are
			// saved again.
			p = lockedPermissions()
		}
		e.Permissions = &p
	}
	if damaged {
		e = lockedEntry(e)
		// Not started until the user has looked at it (never the first).
		e.Closed = e.ID != FirstID
	}
	return e, true
}

// storeList writes the list for a change the user made. Caller holds
// regMu and then makes next the list in memory.
func (c *Controller) storeList(next []entry) error {
	if err := c.saveList(c.state, next); err != nil {
		return err
	}
	c.listHeld = false
	return nil
}

// noteEntry is updateEntry for what the daemon notices on its own (the
// conversation an orchestrator is in): while the list file is held it
// changes the list in memory only.
func (c *Controller) noteEntry(id string, fn func(entry) entry) error {
	c.regMu.Lock()
	defer c.regMu.Unlock()
	next, found := withEntry(c.entries, id, fn)
	if !found {
		return ErrUnknownOrchestrator
	}
	if !c.listHeld {
		if err := c.storeList(next); err != nil {
			return fmt.Errorf("orchestrator: save list: %w", err)
		}
	}
	c.entries = next
	return nil
}

// lockedEntry is e allowed nothing.
func lockedEntry(e entry) entry {
	p := lockedPermissions()
	e.Permissions = &p
	return e
}

// backupDamaged keeps a copy of an unreadable list beside it, owner-only.
// One copy per damaged content: a daemon restarted again and again does
// not add one each time.
func backupDamaged(path string, raw []byte) (string, error) {
	if old, _ := filepath.Glob(path + ".damaged-*"); len(old) > 0 {
		for _, b := range old {
			if got, err := os.ReadFile(b); err == nil && bytes.Equal(got, raw) {
				return b, nil
			}
		}
	}
	backup := fmt.Sprintf("%s.damaged-%s", path, time.Now().UTC().Format("20060102T150405.000000000Z"))
	if err := writeFileAtomic(backup, raw, 0o600); err != nil {
		return "", err
	}
	return backup, nil
}
