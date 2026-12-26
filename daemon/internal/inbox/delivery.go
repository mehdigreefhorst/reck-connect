package inbox

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// SenderReck is the sender id of messages the daemon posts itself, such as
// chat reports.
const SenderReck = "reck"

// OnPosted registers cb to be told, after each accepted message, which
// chats it is for. It runs on the poster's goroutine, outside the store
// lock.
func (s *Store) OnPosted(cb func(chatIDs []string)) {
	s.mu.Lock()
	s.onPosted = cb
	s.mu.Unlock()
}

// PostInternal stores a message the daemon itself sends (a report): no key,
// no rate limit, no dedupe. One-line fields are flattened rather than
// refused. It returns the message id.
func (s *Store) PostInternal(inbox string, m Message) (string, error) {
	return s.postInternal(inbox, m, true)
}

// NoteStatus marks an orchestrator's note: a message that needs no action
// (#363). It waits until the chat reads its inbox; it is never told.
const NoteStatus = "note"

// IsNote reports whether m is an orchestrator's note.
func IsNote(m Message) bool { return m.Sender == SenderReck && m.Status == NoteStatus }

// PostNote leaves a note from orchestrator from in chatID's own inbox. No
// chat is told, so nothing is woken: the chat finds it with read_inbox,
// or along with its next notice.
func (s *Store) PostNote(chatID, from, text string) (string, error) {
	return s.postInternal(Personal(chatID), Message{From: from, Title: "a note, no action needed", Body: text, Status: NoteStatus}, false)
}

func (s *Store) postInternal(inbox string, m Message, tellChats bool) (string, error) {
	s.mu.Lock()
	if _, named := s.st.Inboxes[inbox]; !named && !IsPersonal(inbox) {
		s.mu.Unlock()
		return "", fmt.Errorf("no inbox is named %q", inbox)
	}
	m.From, m.Title, m.Ref = oneLine(m.From, maxFrom), oneLine(m.Title, maxTitle), ""
	m.SenderChat, m.Status = oneLine(m.SenderChat, maxRef), oneLine(m.Status, maxFrom)
	if len(m.Body) > MaxBody {
		m.Body = m.Body[:MaxBody]
	}
	m.Inbox, m.Sender, m.At = inbox, SenderReck, s.now().UTC()
	s.next++
	m.ID = "inb-" + strconv.Itoa(s.next)
	if err := s.appendLocked(m); err != nil {
		s.next--
		s.mu.Unlock()
		return "", err
	}
	tell, cb := s.recipientsLocked(inbox), s.onPosted
	s.mu.Unlock()
	if !tellChats {
		return m.ID, nil
	}
	tell = s.redirect(inbox, m.ID, tell)
	if cb != nil && len(tell) > 0 {
		cb(tell)
	}
	return m.ID, nil
}

// recipientsLocked is the chats a message in inbox is for.
func (s *Store) recipientsLocked(inbox string) []string {
	if IsPersonal(inbox) {
		return []string{s.currentLocked(strings.TrimPrefix(inbox, "@"))}
	}
	if in, ok := s.st.Inboxes[inbox]; ok {
		return append([]string(nil), in.Subscribers...)
	}
	return nil
}

// Pending returns the messages chatID has not read yet, oldest first: those
// in the named inboxes it subscribes to, posted after it subscribed, and
// everything in its personal inbox.
func (s *Store) Pending(chatID string) []Message {
	standing := s.standingInFor(chatID)
	away := s.away(chatID)
	s.mu.Lock()
	defer s.mu.Unlock()
	mine := map[string]bool{Personal(chatID): true}
	read := map[string]int{}
	for name, orig := range standing {
		mine[name], read[name] = true, s.st.Read[orig][name]
	}
	for _, old := range s.st.Formerly[chatID] {
		mine[Personal(old)] = true
	}
	// A chat whose notices go to its stand-ins (a hidden main) does not
	// see its named subscriptions too, or both would act on them.
	for name, in := range s.st.Inboxes {
		if away {
			break
		}
		for _, c := range in.Subscribers {
			if c == chatID {
				mine[name] = true
			}
		}
	}
	for name, n := range s.st.Read[chatID] {
		// A stand-in starts no earlier than the original: an old
		// position from an earlier subscription must not win.
		read[name] = max(read[name], n)
	}
	// What was posted while its notices went to its stand-ins is not
	// news to it when it is back.
	for name, n := range s.st.Covered[chatID] {
		if _, asStandIn := standing[name]; !asStandIn {
			read[name] = max(read[name], n)
		}
	}
	var out []Message
	for _, m := range s.msgs {
		if mine[m.Inbox] && seq(m.ID) > read[m.Inbox] {
			out = append(out, m)
		}
	}
	return out
}

// MarkRead records that chatID has read msgs: each inbox's read position
// moves up to the newest of them there.
func (s *Store) MarkRead(chatID string, msgs []Message) error {
	if len(msgs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	read := s.readLocked(chatID)
	for _, m := range msgs {
		if n := seq(m.ID); n > read[m.Inbox] {
			read[m.Inbox] = n
		}
	}
	return s.saveLocked()
}

// readLocked is chatID's read positions, created when missing.
func (s *Store) readLocked(chatID string) map[string]int {
	if s.st.Read == nil {
		s.st.Read = map[string]map[string]int{}
	}
	r, ok := s.st.Read[chatID]
	if !ok {
		r = map[string]int{}
		s.st.Read[chatID] = r
	}
	return r
}

// seq is a message id's number; 0 for an id that is not one.
func seq(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "inb-"))
	return n
}

var ctlRe = regexp.MustCompile(`[\p{Cc}\x{2028}\x{2029}]+`)

// oneLine flattens v onto one line of at most max bytes.
func oneLine(v string, max int) string {
	v = strings.TrimSpace(ctlRe.ReplaceAllString(v, " "))
	if len(v) > max {
		v = strings.ToValidUTF8(v[:max], "")
	}
	return v
}

// ChatsWithPending lists the chats that have unread messages, for the
// deliverer to tell after a daemon restart.
func (s *Store) ChatsWithPending() []string {
	s.mu.Lock()
	seen := map[string]bool{}
	var cands []string
	add := func(c string) {
		if !seen[c] {
			seen[c] = true
			cands = append(cands, c)
		}
	}
	for _, name := range sortedNames(s.st.Inboxes) {
		for _, c := range s.st.Inboxes[name].Subscribers {
			add(c)
		}
	}
	for _, m := range s.msgs {
		if IsPersonal(m.Inbox) {
			add(s.currentLocked(strings.TrimPrefix(m.Inbox, "@")))
		}
	}
	s.mu.Unlock()
	for _, c := range s.standInTargets() {
		add(c)
	}
	var out []string
	for _, c := range cands {
		if slices.ContainsFunc(s.Pending(c), func(m Message) bool { return !IsNote(m) }) {
			out = append(out, c) // notes alone are never told (#363)
		}
	}
	return out
}

func sortedNames(m map[string]*Inbox) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// currentLocked is the id chatID has now, after any /clear or /resume.
func (s *Store) currentLocked(chatID string) string {
	for now, olds := range s.st.Formerly {
		if slices.Contains(olds, chatID) {
			return now
		}
	}
	return chatID
}

// startReadAtTheEnd gives every subscriber and personal inbox a read
// position at the last message, for a store from before delivery.
func (s *Store) startReadAtTheEnd() {
	for name, in := range s.st.Inboxes {
		for _, c := range in.Subscribers {
			if _, ok := s.readLocked(c)[name]; !ok {
				s.readLocked(c)[name] = s.next
			}
		}
	}
	for _, m := range s.msgs {
		if IsPersonal(m.Inbox) {
			c := strings.TrimPrefix(m.Inbox, "@")
			if _, ok := s.readLocked(c)[m.Inbox]; !ok {
				s.readLocked(c)[m.Inbox] = s.next
			}
		}
	}
	s.st.ReadSince = true
}

// ReadUpTo is the number of the newest message chatID has read in inbox.
func (s *Store) ReadUpTo(chatID, inbox string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Read[chatID][inbox]
}

// InboxOverview is one inbox as the Inbox view lists it.
type InboxOverview struct {
	Name        string
	Personal    bool
	Paused      bool
	Owner       string
	Wait        *int // seconds; nil is the default
	Count       int
	Last        *Message
	Subscribers []SubscriberState
}

// SubscriberState is how far one chat has read an inbox.
type SubscriberState struct {
	ChatID     string
	ReadUpTo   int
	Unread     int
	Permission Permission
}

// Overview lists every named inbox, then every personal inbox that has
// received something, in one pass under the lock.
func (s *Store) Overview() []InboxOverview {
	s.mu.Lock()
	defer s.mu.Unlock()
	seqs := map[string][]int{} // per inbox, ascending
	last := map[string]Message{}
	var personal []string
	for _, m := range s.msgs {
		if _, ok := seqs[m.Inbox]; !ok && IsPersonal(m.Inbox) {
			personal = append(personal, m.Inbox)
		}
		seqs[m.Inbox] = append(seqs[m.Inbox], seq(m.ID))
		last[m.Inbox] = m
	}
	sort.Strings(personal)
	build := func(name string, subs []string) InboxOverview {
		ov := InboxOverview{Name: name, Personal: IsPersonal(name), Count: len(seqs[name])}
		if m, ok := last[name]; ok {
			ov.Last = &m
		}
		if in, ok := s.st.Inboxes[name]; ok {
			ov.Paused, ov.Owner, ov.Wait = in.Paused, in.Owner, cloneInt(in.Wait)
		}
		for _, c := range subs {
			read := s.st.Read[c][name]
			after := sort.SearchInts(seqs[name], read+1)
			perm := PermissionAsk
			if p, ok := s.st.Permissions[c]; ok {
				perm = p
			}
			ov.Subscribers = append(ov.Subscribers, SubscriberState{ChatID: c, ReadUpTo: read,
				Unread: len(seqs[name]) - after, Permission: perm})
		}
		return ov
	}
	var out []InboxOverview
	for _, name := range sortedNames(s.st.Inboxes) {
		out = append(out, build(name, s.st.Inboxes[name].Subscribers))
	}
	for _, name := range personal {
		out = append(out, build(name, []string{strings.TrimPrefix(name, "@")}))
	}
	return out
}
