package inbox

// Stand-ins (#283, round 2): while the main orchestrator is hidden, the
// visible orchestrators get what is posted in the named inboxes it
// subscribes to. The inbox does not know orchestrators; the daemon gives
// it a function that names, for a chat, the chats that stand in for it.
// Personal inboxes (reports, requests) are never redirected.
//
// The function is called without the store's lock held: it asks the pty
// manager, which itself calls into the store on a session switch.

import (
	"log/slog"
	"slices"
)

// SetStandIns sets the function naming the chats that get chatID's named
// inbox notices in its place; nil (or a nil result) keeps chatID itself.
func (s *Store) SetStandIns(f func(chatID string) []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.standIns = f
}

// redirect replaces each chat in tell by its stand-ins, keeping the order
// and dropping repeats. Personal notices are passed unchanged. Message id,
// just posted in inbox, is noted as covered for each chat it went past.
func (s *Store) redirect(inbox, id string, tell []string) []string {
	s.mu.Lock()
	f := s.standIns
	s.mu.Unlock()
	if f == nil || IsPersonal(inbox) {
		return tell
	}
	var out, past []string
	for _, c := range tell {
		r := f(c)
		if r != nil && !slices.Contains(r, c) {
			past = append(past, c)
		}
		for _, x := range orSelf(r, c) {
			if !slices.Contains(out, x) {
				out = append(out, x)
			}
		}
	}
	s.cover(past, inbox, seq(id))
	return out
}

// cover notes notice n of inbox as gone to the stand-ins of chats.
// ponytail: the notice is in the log a moment before this; a Pending for
// such a chat in that moment shows it once. Cover inside postLocked if
// that ever matters.
func (s *Store) cover(chats []string, inbox string, n int) {
	if len(chats) == 0 || n == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.st.Covered == nil {
		s.st.Covered = map[string]map[string]int{}
	}
	for _, c := range chats {
		if s.st.Covered[c] == nil {
			s.st.Covered[c] = map[string]int{}
		}
		s.st.Covered[c][inbox] = max(s.st.Covered[c][inbox], n)
	}
	if err := s.saveLocked(); err != nil {
		slog.Warn("inbox: save covered positions", "inbox", inbox, "err", err)
	}
}

// away reports whether chatID's named-inbox notices go to stand-ins that
// do not include it (a hidden main). Called without the lock.
func (s *Store) away(chatID string) bool {
	s.mu.Lock()
	f := s.standIns
	s.mu.Unlock()
	if f == nil {
		return false
	}
	r := f(chatID)
	return r != nil && !slices.Contains(r, chatID)
}

func orSelf(r []string, c string) []string {
	if r == nil {
		return []string{c}
	}
	return r
}

// standingInFor maps each named inbox chatID gets as a stand-in to the
// subscriber it stands in for. Called without the lock.
func (s *Store) standingInFor(chatID string) map[string]string {
	s.mu.Lock()
	f := s.standIns
	subs := map[string][]string{}
	for name, in := range s.st.Inboxes {
		subs[name] = append([]string(nil), in.Subscribers...)
	}
	s.mu.Unlock()
	out := map[string]string{}
	if f == nil {
		return out
	}
	for name, cs := range subs {
		for _, c := range cs {
			if c != chatID && slices.Contains(f(c), chatID) {
				out[name] = c
			}
		}
	}
	return out
}

// standInTargets lists every chat standing in for a subscriber now.
func (s *Store) standInTargets() []string {
	s.mu.Lock()
	f := s.standIns
	var subs []string
	for _, in := range s.st.Inboxes {
		subs = append(subs, in.Subscribers...)
	}
	s.mu.Unlock()
	var out []string
	if f == nil {
		return out
	}
	for _, c := range subs {
		for _, r := range f(c) {
			if !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
	}
	return out
}

// Uncover gives chatID back what its last stand-in, standIn, leaves behind
// when it goes away and chatID is shown again (#298): its covered
// positions drop to where standIn had read, so the notices standIn had not
// read reach chatID instead of being lost. all (standIn was mid-turn, so
// what it read may not have been acted on) drops them to chatID's own read
// positions: everything from its hidden time comes back. A doubled notice
// is better than a lost one.
func (s *Store) Uncover(chatID, standIn string, all bool) error {
	if err := s.uncover(chatID, standIn, all); err != nil {
		return err
	}
	// Tell it now: what came back is waiting, and nothing else may come.
	s.mu.Lock()
	cb := s.onPosted
	s.mu.Unlock()
	if cb != nil && len(s.Pending(chatID)) > 0 {
		cb([]string{chatID})
	}
	return nil
}

func (s *Store) uncover(chatID, standIn string, all bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	covered := s.st.Covered[chatID]
	if len(covered) == 0 {
		return nil
	}
	next := map[string]int{}
	for name, n := range covered {
		if all {
			continue
		}
		// A stand-in with no position of its own started from chatID's.
		had := max(s.st.Read[standIn][name], s.st.Read[chatID][name])
		if lowered := min(n, had); lowered > s.st.Read[chatID][name] {
			next[name] = lowered
		}
	}
	if len(next) == 0 {
		delete(s.st.Covered, chatID)
	} else {
		s.st.Covered[chatID] = next
	}
	return s.saveLocked()
}
