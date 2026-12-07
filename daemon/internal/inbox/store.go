// Package inbox holds the daemon's inboxes: named endpoints that systems
// on the station post messages to, each delivered to the chats subscribed
// to it, and every chat's personal inbox for messages addressed to it
// alone. See docs/plans/reck-inbox.md and docs/reference/inbox.md.
//
// The store keeps two files in its directory: state.json (inboxes,
// subscriptions, sender keys, each chat's permission), rewritten
// atomically on every change, and log.jsonl, the append-only message log,
// fsynced before a post is answered.
package inbox

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Permission is what a chat may do with a message it receives.
type Permission string

const (
	// PermissionAsk: read the message and ask the user before acting on
	// it. The default for every chat, the orchestrator included.
	PermissionAsk Permission = "ask"
	// PermissionAct: act on the message without asking.
	PermissionAct Permission = "act"
)

// PersonalAny is the sender scope that may post to every personal inbox.
const PersonalAny = "@"

// Personal names a chat's personal inbox, or a sender scope for it.
func Personal(chatID string) string { return "@" + chatID }

// IsPersonal reports whether an inbox name is a personal inbox.
func IsPersonal(name string) bool { return strings.HasPrefix(name, "@") && len(name) > 1 }

var nameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Inbox is one named inbox's settings.
type Inbox struct {
	Subscribers []string `json:"subscribers,omitempty"` // chat ids
	Paused      bool     `json:"paused,omitempty"`
	// Owner is the orchestrator that made or first changed the inbox; ""
	// while no orchestrator has. Only its owner's tools may change it, so
	// one orchestrator cannot reach another through it.
	Owner string `json:"owner,omitempty"`
	// Wait is how many seconds a chat waits for more after a message
	// here before it is told; nil means DefaultWait. See wait.go.
	Wait *int `json:"wait,omitempty"`
}

// ErrNotOwner: another orchestrator owns the inbox.
var ErrNotOwner = errors.New("another orchestrator owns that inbox")

// Sender is one sender key. The key itself is shown once, at creation;
// only its SHA-256 is kept.
type Sender struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	KeyHash string `json:"key_hash"`
	// Scopes are inbox names, PersonalAny, or Personal(chatID).
	Scopes []string `json:"scopes"`
	// Owner is the orchestrator that made the key; "" for the user's.
	Owner     string    `json:"owner,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	// Wait is the wait for what this key posts to personal inboxes; nil
	// means DefaultWait. See wait.go.
	Wait *int `json:"wait,omitempty"`
}

type state struct {
	Inboxes     map[string]*Inbox     `json:"inboxes"`
	Senders     []Sender              `json:"senders"`
	Permissions map[string]Permission `json:"permissions"`
	// Read is each chat's read position per inbox: the number of the
	// newest message it has read there.
	Read map[string]map[string]int `json:"read,omitempty"`
	// ReadSince: read positions are kept. A store from before that has
	// them all set to its last message once, so nobody gets the history.
	ReadSince bool `json:"read_since,omitempty"`
	// Formerly lists the ids a chat had before (/clear, /resume), so its
	// personal messages to an old id still reach it.
	Formerly map[string][]string `json:"formerly,omitempty"`
	// Covered is, per chat and inbox, the last notice that went to its
	// stand-ins instead of to it (standin.go): back, it is not told those.
	Covered map[string]map[string]int `json:"covered,omitempty"`
}

// Store is the daemon's inbox store. Safe for concurrent use.
type Store struct {
	b   backend
	now func() time.Time

	mu sync.Mutex
	st state
	// saved is a copy of the state as last stored: what a failed save
	// puts back, without reading the store that just failed.
	saved state
	msgs  []Message // the whole log, oldest first
	next  int

	onPosted func(chatIDs []string)
	standIns func(chatID string) []string // see standin.go
}

// backend is where the store keeps its state and its message log: two
// files in a directory (the Mac), or reck.db (the station).
type backend interface {
	// loadState returns the stored state; a store with none yet gives
	// the zero state.
	loadState() (state, error)
	saveState(st state) error
	// loadLog returns every message, oldest first.
	loadLog() ([]Message, error)
	// appendLog stores m durably, or nothing of it.
	appendLog(m Message) error
	close() error
}

// Open loads (or creates) the store in dir.
func Open(dir string, now func() time.Time) (*Store, error) {
	b, err := openFileBackend(dir)
	if err != nil {
		return nil, err
	}
	return openStore(b, now)
}

func openStore(b backend, now func() time.Time) (*Store, error) {
	if now == nil {
		now = time.Now
	}
	st, err := b.loadState()
	if err != nil {
		_ = b.close()
		return nil, err
	}
	s := &Store{b: b, now: now, st: withMaps(st)}
	s.saved = cloneState(s.st)
	msgs, err := b.loadLog()
	if err != nil {
		_ = b.close()
		return nil, err
	}
	s.msgs = msgs
	for _, m := range msgs {
		if n, err := strconv.Atoi(strings.TrimPrefix(m.ID, "inb-")); err == nil && n > s.next {
			s.next = n
		}
	}
	if !s.st.ReadSince {
		s.startReadAtTheEnd()
		if err := s.saveLocked(); err != nil {
			_ = b.close()
			return nil, err
		}
	}
	return s, nil
}

// withMaps gives st the maps the store writes into.
func withMaps(st state) state {
	if st.Inboxes == nil {
		st.Inboxes = map[string]*Inbox{}
	}
	if st.Permissions == nil {
		st.Permissions = map[string]Permission{}
	}
	if st.Read == nil {
		st.Read = map[string]map[string]int{}
	}
	if st.Formerly == nil {
		st.Formerly = map[string][]string{}
	}
	return st
}

// saveLocked stores the state durably. If that fails, the in-memory state
// is put back to the copy last stored, so a change that was not saved is
// not in effect either. Caller holds s.mu.
func (s *Store) saveLocked() error {
	if err := s.b.saveState(s.st); err != nil {
		s.st = cloneState(s.saved)
		return fmt.Errorf("inbox: save: %w", err)
	}
	s.saved = cloneState(s.st)
	return nil
}

// cloneState is a deep copy of st (every field is plain data).
func cloneState(st state) state {
	raw, err := json.Marshal(st)
	if err != nil {
		panic(fmt.Sprintf("inbox: copy state: %v", err)) // only plain data: cannot happen
	}
	var out state
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(fmt.Sprintf("inbox: copy state: %v", err))
	}
	return withMaps(out)
}

// CreateInbox adds a named inbox. Names are lower case letters, digits
// and dashes, up to 64.
// CreateInboxFor makes inbox name owned by an orchestrator.
func (s *Store) CreateInboxFor(name, owner string) error {
	return s.createInbox(name, owner)
}

// Claim makes owner the inbox's owner if it has none; it fails if another
// owns it. Atomic, so two orchestrators cannot both take an inbox.
func (s *Store) Claim(name, owner string) error {
	if owner == "" {
		return errors.New("an owner is needed")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.st.Inboxes[name]
	switch {
	case !ok:
		return fmt.Errorf("no inbox is named %q", name)
	case in.Owner == owner:
		return nil
	case in.Owner != "":
		return ErrNotOwner
	}
	in.Owner = owner
	return s.saveLocked()
}

func (s *Store) CreateInbox(name string) error { return s.createInbox(name, "") }

func (s *Store) createInbox(name, owner string) error {
	if !nameRe.MatchString(name) {
		return fmt.Errorf("an inbox name is lower case letters, digits and dashes, starting with a letter or digit, at most 64: %q", name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.st.Inboxes[name]; ok {
		return fmt.Errorf("inbox %q already exists", name)
	}
	s.st.Inboxes[name] = &Inbox{Owner: owner}
	return s.saveLocked()
}

// Inbox returns a copy of a named inbox's settings, or nil.
func (s *Store) Inbox(name string) *Inbox {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.st.Inboxes[name]
	if !ok {
		return nil
	}
	return &Inbox{Subscribers: slices.Clone(in.Subscribers), Paused: in.Paused, Owner: in.Owner, Wait: cloneInt(in.Wait)}
}

// Names lists the named inboxes, sorted.
func (s *Store) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.st.Inboxes))
	for n := range s.st.Inboxes {
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

// SetPaused stops (or resumes) accepting posts to a named inbox.
func (s *Store) SetPaused(name string, paused bool) error {
	return s.editInbox(name, func(in *Inbox) { in.Paused = paused })
}

// Subscribe adds a chat to a named inbox. Subscribing twice is once.
func (s *Store) Subscribe(name, chatID string) error {
	if strings.TrimSpace(chatID) == "" {
		return errors.New("a subscription needs a chat id")
	}
	return s.editInbox(name, func(in *Inbox) {
		if !slices.Contains(in.Subscribers, chatID) {
			in.Subscribers = append(in.Subscribers, chatID)
			// Only what is posted from now on is for it.
			s.readLocked(chatID)[name] = s.next
		}
	})
}

// Unsubscribe removes a chat from a named inbox.
func (s *Store) Unsubscribe(name, chatID string) error {
	return s.editInbox(name, func(in *Inbox) {
		in.Subscribers = slices.DeleteFunc(in.Subscribers, func(c string) bool { return c == chatID })
	})
}

func (s *Store) editInbox(name string, edit func(*Inbox)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	in, ok := s.st.Inboxes[name]
	if !ok {
		return fmt.Errorf("no inbox is named %q", name)
	}
	edit(in)
	return s.saveLocked()
}

// Permission returns a chat's permission; PermissionAsk unless set.
func (s *Store) Permission(chatID string) Permission {
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.st.Permissions[chatID]; ok {
		return p
	}
	return PermissionAsk
}

// SetPermission sets a chat's permission.
func (s *Store) SetPermission(chatID string, p Permission) error {
	if p != PermissionAsk && p != PermissionAct {
		return fmt.Errorf("a permission is %q or %q, not %q", PermissionAsk, PermissionAct, p)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if p == PermissionAsk {
		delete(s.st.Permissions, chatID)
	} else {
		s.st.Permissions[chatID] = p
	}
	return s.saveLocked()
}

// AddSender creates a sender key for the given scopes and returns the key,
// which is not kept and cannot be shown again.
// AddSenderFor makes a key owned by an orchestrator. See AddSender.
func (s *Store) AddSenderFor(owner, label string, scopes []string) (string, Sender, error) {
	return s.addSender(owner, label, scopes)
}

func (s *Store) AddSender(label string, scopes []string) (string, Sender, error) {
	return s.addSender("", label, scopes)
}

func (s *Store) addSender(owner, label string, scopes []string) (string, Sender, error) {
	if strings.TrimSpace(label) == "" {
		return "", Sender{}, errors.New("a sender needs a label")
	}
	if len(scopes) == 0 {
		return "", Sender{}, errors.New("a sender needs at least one inbox to post to")
	}
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", Sender{}, err
	}
	key := "rk_" + base64.RawURLEncoding.EncodeToString(raw[:])
	var id [6]byte
	_, _ = rand.Read(id[:])
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sc := range scopes {
		if _, named := s.st.Inboxes[sc]; !named && !strings.HasPrefix(sc, "@") {
			return "", Sender{}, fmt.Errorf("no inbox is named %q", sc)
		}
	}
	snd := Sender{ID: "snd-" + hex.EncodeToString(id[:]), Label: label, KeyHash: hashKey(key),
		Scopes: slices.Clone(scopes), Owner: owner, CreatedAt: s.now().UTC()}
	s.st.Senders = append(s.st.Senders, snd)
	if err := s.saveLocked(); err != nil {
		return "", Sender{}, err
	}
	return key, snd, nil
}

// Senders lists the sender keys (their hashes only).
func (s *Store) Senders() []Sender {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Sender, len(s.st.Senders))
	for i, snd := range s.st.Senders {
		snd.Scopes = slices.Clone(snd.Scopes)
		snd.Wait = cloneInt(snd.Wait)
		out[i] = snd
	}
	return out
}

// RevokeSender deletes a sender key.
func (s *Store) RevokeSender(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.st.Senders)
	s.st.Senders = slices.DeleteFunc(s.st.Senders, func(snd Sender) bool { return snd.ID == id })
	if len(s.st.Senders) == n {
		return fmt.Errorf("no sender has the id %q", id)
	}
	return s.saveLocked()
}

// MoveChat moves a chat's row (its subscriptions, its permission, and
// direct keys scoped to it) to a new chat id: a chat's id is its session,
// and /clear, /resume and the orchestrator's New conversation change it
// while the tab stays the same. A chat with no row is a no-op.
func (s *Store) MoveChat(oldID, newID string) error {
	if oldID == "" || newID == "" || oldID == newID {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	changed := false
	for _, in := range s.st.Inboxes {
		if i := slices.Index(in.Subscribers, oldID); i >= 0 {
			if slices.Contains(in.Subscribers, newID) {
				in.Subscribers = slices.Delete(in.Subscribers, i, i+1)
			} else {
				in.Subscribers[i] = newID
			}
			changed = true
		}
	}
	if r, ok := s.st.Read[oldID]; ok {
		delete(s.st.Read, oldID)
		into := s.readLocked(newID)
		for k, v := range r {
			into[k] = max(into[k], v)
		}
		changed = true
	}
	s.st.Formerly[newID] = append(append(s.st.Formerly[newID], s.st.Formerly[oldID]...), oldID)
	delete(s.st.Formerly, oldID)
	changed = true
	if p, ok := s.st.Permissions[oldID]; ok {
		delete(s.st.Permissions, oldID)
		s.st.Permissions[newID] = p
		changed = true
	}
	for i := range s.st.Senders {
		if j := slices.Index(s.st.Senders[i].Scopes, Personal(oldID)); j >= 0 {
			s.st.Senders[i].Scopes[j] = Personal(newID)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return s.saveLocked()
}

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}
