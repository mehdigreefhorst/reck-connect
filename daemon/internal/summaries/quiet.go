package summaries

import "time"

// Activity is what tells whether a chat is quiet.
type Activity struct {
	// Working: the agent is mid-turn.
	Working bool
	// LastInput: the user (or anyone) last wrote to the pane.
	LastInput time.Time
	// LastOutput: the pane's processes last produced output.
	LastOutput time.Time
	// TranscriptMod: the transcript file was last written.
	TranscriptMod time.Time
}

// QuietSince is the latest of the activity times.
func (a Activity) QuietSince() time.Time {
	latest := a.LastInput
	for _, t := range []time.Time{a.LastOutput, a.TranscriptMod} {
		if t.After(latest) {
			latest = t
		}
	}
	return latest
}

// QuietFor is how long the chat has been quiet at now: 0 while it works.
func (a Activity) QuietFor(now time.Time) time.Duration {
	if a.Working {
		return 0
	}
	d := now.Sub(a.QuietSince())
	if d < 0 {
		return 0
	}
	return d
}
