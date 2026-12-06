package inbox

// Stand-ins (#283, round 2): while the main orchestrator is hidden, the
// visible orchestrators get what is posted in the named inboxes it
// subscribes to. The inbox does not know orchestrators; the daemon gives
// it a function that names, for a chat, the chats that stand in for it.
// Personal inboxes (reports, requests) are never redirected.
//
// The function is called without the store's lock held: it asks the pty
// manager, which itself calls into the store on a session switch.

import "slices"

// SetStandIns sets the function naming the chats that get chatID's named
// inbox notices in its place; nil (or a nil result) keeps chatID itself.
func (s *Store) SetStandIns(f func(chatID string) []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.standIns = f
}

// redirect replaces each chat in tell by its stand-ins, keeping the order
// and dropping repeats. Personal notices are passed unchanged.
func (s *Store) redirect(inbox string, tell []string) []string {
	s.mu.Lock()
	f := s.standIns
	s.mu.Unlock()
	if f == nil || IsPersonal(inbox) {
		return tell
	}
	var out []string
	for _, c := range tell {
		for _, r := range orSelf(f(c), c) {
			if !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
	}
	return out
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
