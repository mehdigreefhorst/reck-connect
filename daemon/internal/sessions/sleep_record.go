package sessions

import "github.com/rudie-verweij/reck-connect/proto"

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
