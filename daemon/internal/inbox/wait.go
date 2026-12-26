package inbox

import (
	"fmt"
	"time"
)

// How long a chat waits after a message before it is told, so that what
// arrives close together reaches it as one notice (#279). Each message has
// its own wait:
//   - in a named inbox, that inbox's Wait;
//   - in a personal inbox, the Wait of the key that posted it, because the
//     key tells what kind of message it is (a page's "I'm done", a forge);
//   - a report the daemon posts itself: ReportWait;
//   - otherwise, or when the setting is gone or out of range: DefaultWait.
//
// A chat is told at the earliest of its pending messages' deadlines
// (GatherDeadline), with everything pending in one notice.
const (
	DefaultWait = 10 * time.Second
	// ReportWait: reports never interrupt the orchestrator mid-turn (they
	// wait for its turn to end), so they need no long gather (Mehdi, 6 Dec).
	ReportWait = 1 * time.Second
	// MinWaitSeconds and MaxWaitSeconds bound a setting.
	MinWaitSeconds = 1
	MaxWaitSeconds = 300
)

func cloneInt(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func checkWait(secs *int) error {
	if secs != nil && (*secs < MinWaitSeconds || *secs > MaxWaitSeconds) {
		return fmt.Errorf("a wait is %d to %d seconds, not %d", MinWaitSeconds, MaxWaitSeconds, *secs)
	}
	return nil
}

// SetInboxWait sets a named inbox's wait in seconds; nil means the default.
func (s *Store) SetInboxWait(name string, secs *int) error {
	if err := checkWait(secs); err != nil {
		return err
	}
	return s.editInbox(name, func(in *Inbox) { in.Wait = cloneInt(secs) })
}

// SetSenderWait sets a sender key's wait in seconds; nil means the default.
func (s *Store) SetSenderWait(id string, secs *int) error {
	if err := checkWait(secs); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.st.Senders {
		if s.st.Senders[i].ID == id {
			s.st.Senders[i].Wait = cloneInt(secs)
			return s.saveLocked()
		}
	}
	return fmt.Errorf("no sender has the id %q", id)
}

// waitForLocked is message m's wait. Callers hold s.mu.
func (s *Store) waitForLocked(m Message) time.Duration {
	var set *int
	switch {
	case m.Sender == SenderReck:
		return ReportWait
	case IsPersonal(m.Inbox):
		for _, snd := range s.st.Senders {
			if snd.ID == m.Sender {
				set = snd.Wait
			}
		}
	default:
		if in, ok := s.st.Inboxes[m.Inbox]; ok {
			set = in.Wait
		}
	}
	if set == nil || checkWait(set) != nil {
		return DefaultWait
	}
	return time.Duration(*set) * time.Second
}

// GatherDeadline is when chatID should be told of its pending messages
// numbered above after: the earliest of their deadlines. ok is false when
// there are none.
func (s *Store) GatherDeadline(chatID string, after int) (deadline time.Time, ok bool) {
	pending := s.Pending(chatID)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range pending {
		if seq(m.ID) <= after || IsNote(m) {
			continue // a note is never told (#363)
		}
		d := m.At.Add(s.waitForLocked(m))
		if !ok || d.Before(deadline) {
			deadline, ok = d, true
		}
	}
	return deadline, ok
}
