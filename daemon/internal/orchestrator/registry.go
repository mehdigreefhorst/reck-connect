package orchestrator

// The list of orchestrators on this daemon, kept in the orchestrator's
// folder. The first orchestrator is implicit: a folder from before there
// could be more than one has no list file, and its token file, view file
// and conversation are the first orchestrator's as they are.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// FirstID is the first orchestrator's id. It keeps the paths every
	// setup had before there could be more than one: .token, view.json.
	FirstID = "main"
	// firstName is the first orchestrator's name until it is renamed.
	firstName = "Orchestrator"
	// registryFile lists the orchestrators, mode 0600.
	registryFile = "orchestrators.json"
	// MaxNameChars is the longest orchestrator name, in characters.
	MaxNameChars = 40
)

var (
	// ErrUnknownOrchestrator: no orchestrator has that id.
	ErrUnknownOrchestrator = errors.New("no orchestrator has that id")
	// ErrFirstOrchestrator: the first orchestrator cannot be removed.
	ErrFirstOrchestrator = errors.New("the first orchestrator cannot be removed")
	// ErrInvalidName: a name that is empty, too long or has control characters.
	ErrInvalidName = fmt.Errorf("an orchestrator's name is 1 to %d characters, without control or invisible characters", MaxNameChars)

	extraIDRe = regexp.MustCompile(`^o-[0-9a-f]{8}$`)
	machineRe = regexp.MustCompile(`^(station(:[a-z0-9][a-z0-9-]{0,31})?|local:[0-9a-f]{8})$`)
	// namedStationRe matches an extra station only.
	namedStationRe = regexp.MustCompile(`^station:[a-z0-9][a-z0-9-]{0,31}$`)
)

// entry is one orchestrator as stored.
type entry struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// SessionID is the conversation it continues; "" starts a new one.
	SessionID string `json:"session_id,omitempty"`
	// Adopted: SessionID is authoritative. Only the first orchestrator
	// of a folder from before the list existed is not adopted; it then
	// continues the folder's most recent conversation, as it always did.
	Adopted bool `json:"adopted"`
	// Permissions are what it may do; nil (an entry from before there
	// were permissions) allows everything.
	Permissions *Permissions `json:"permissions,omitempty"`
	// Closed: the user closed it. It keeps its conversation, credential,
	// view and permissions, but is not started until opened again. The
	// first orchestrator is never closed.
	Closed bool `json:"closed,omitempty"`
	// Hidden: the user hid its tab; it keeps running (#283).
	Hidden bool `json:"hidden,omitempty"`
}

// permissions are the entry's permissions, the defaults when it has none.
func (e entry) permissions() Permissions {
	if e.Permissions == nil {
		return DefaultPermissions()
	}
	return e.Permissions.normalized()
}

type registryFileBody struct {
	Orchestrators []entry `json:"orchestrators"`
}

// ValidID reports whether id can name an orchestrator; "" means the first.
func ValidID(id string) bool {
	return id == "" || id == FirstID || extraIDRe.MatchString(id)
}

// ValidMachine reports whether m can name a daemon's machine (see
// MachineID); "" means not given.
func ValidMachine(m string) bool {
	return m == "" || machineRe.MatchString(m)
}

// cleanName trims a name and checks it.
func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxNameChars {
		return "", ErrInvalidName
	}
	for _, r := range name {
		// Control and format characters (bidi overrides, zero-width
		// ones) and the Unicode line and paragraph separators would hide,
		// reorder or break the name where it is shown.
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return "", ErrInvalidName
		}
	}
	return name, nil
}

func newExtraID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return "o-" + hex.EncodeToString(b[:]), nil
}

// saveRegistry writes the list, readable by the owner only.
func saveRegistry(folder string, entries []entry) error {
	raw, err := json.MarshalIndent(registryFileBody{Orchestrators: entries}, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(folder, registryFile), append(raw, '\n'), 0o600)
}

// withEntry returns a copy of entries with the one of id replaced by fn's
// result.
func withEntry(entries []entry, id string, fn func(entry) entry) ([]entry, bool) {
	out := make([]entry, len(entries))
	found := false
	for i, e := range entries {
		if e.ID == id {
			e = fn(e)
			found = true
		}
		out[i] = e
	}
	return out, found
}

// withoutEntry returns a copy of entries without the one of id.
func withoutEntry(entries []entry, id string) []entry {
	out := make([]entry, 0, len(entries))
	for _, e := range entries {
		if e.ID != id {
			out = append(out, e)
		}
	}
	return out
}

// tokenFile and viewFile are an orchestrator's credential and placed
// chats. The first keeps the names it always had.
func tokenFile(id string) string {
	if id == FirstID {
		return ".token"
	}
	return ".token-" + id
}

func viewFileName(id string) string {
	if id == FirstID {
		return "view.json"
	}
	return "view-" + id + ".json"
}
