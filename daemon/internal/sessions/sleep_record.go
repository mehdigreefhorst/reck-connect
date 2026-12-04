package sessions

import (
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// SetAsleep records that the session's pane was put to sleep, and why:
// it marks the row asleep and stores rec as its LastSleep in one write.
// Unknown identities are a no-op.
func (s *Store) SetAsleep(projectID, identity string, rec proto.SleepRecord) error {
	return s.mutateEntry(projectID, identity, func(e Entry) (Entry, bool) {
		asleep := false
		e.Awake = &asleep
		e.LastSleep = (&rec).Clone()
		return e, true
	})
}

// MarkWoken stamps woke_at on the session's sleep record, if it has one
// not yet marked. Unknown identities are a no-op.
func (s *Store) MarkWoken(projectID, identity string, at time.Time) error {
	return s.mutateEntry(projectID, identity, func(e Entry) (Entry, bool) {
		if e.LastSleep == nil || e.LastSleep.WokeAt != nil {
			return e, false
		}
		e.LastSleep = e.LastSleep.Woken(at.UTC())
		return e, true
	})
}

// newerSleep is the later of two sleep records (by slept_at), so a write
// built from an entry read earlier cannot replace a record written since.
// On a tie the incoming one wins (it may carry woke_at).
func newerSleep(incoming, current *proto.SleepRecord) *proto.SleepRecord {
	switch {
	case incoming == nil:
		return current.Clone()
	case current == nil || !current.SleptAt.After(incoming.SleptAt):
		return incoming.Clone()
	default:
		return current.Clone()
	}
}

// stampWokeIfAwake: a row written as awake has woken from its last sleep.
// The wake time is the row's last activity, or now.
func stampWokeIfAwake(e Entry) *proto.SleepRecord {
	if e.Awake == nil || !*e.Awake || e.LastSleep == nil {
		return e.LastSleep
	}
	at := e.LastActiveAt
	if at.IsZero() {
		at = time.Now()
	}
	return e.LastSleep.Woken(at.UTC())
}
