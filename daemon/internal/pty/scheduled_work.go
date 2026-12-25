package pty

import (
	"strconv"
	"strings"
	"time"
)

// When scheduled work that lives only in the running Claude is over, for
// the transcript scan (holder_upgrade_transcript.go). Chats set one-time
// reminders all the time; counting each for the whole run would keep
// every such chat awake for good.

// firedGrace is how long after its time one-time work still counts: it
// fires a little off the mark, and only once the chat is between turns.
const firedGrace = 30 * time.Minute

// maxWakeupDelay is the longest delay ScheduleWakeup accepts.
const maxWakeupDelay = time.Hour

// scheduled says what the tool call, made at at, scheduled in memory only
// ("" nothing), and from when it no longer counts (zero: unknown or
// recurring, so it counts for the whole run).
func (u transcriptToolUse) scheduled(at time.Time, stamped bool) (why string, until time.Time) {
	if u.Type != "tool_use" {
		return "", time.Time{}
	}
	switch u.Name {
	case "CronCreate":
		if u.Input.Durable {
			return "", time.Time{}
		}
		why = "it scheduled a session-only cron job; a sleep would drop it"
		if !stamped || u.Input.Recurring == nil || *u.Input.Recurring {
			return why, time.Time{}
		}
		if fire, ok := oneShotTime(u.Input.Cron, at.Local()); ok {
			until = fire.Add(firedGrace)
		}
		return why, until
	case "ScheduleWakeup":
		if u.Input.Stop {
			return "", time.Time{}
		}
		if stamped {
			delay := time.Duration(u.Input.DelaySeconds * float64(time.Second))
			if delay <= 0 || delay > maxWakeupDelay {
				delay = maxWakeupDelay
			}
			until = at.Add(delay + firedGrace)
		}
		return "it scheduled a wakeup (/loop); a sleep would drop it", until
	}
	return "", time.Time{}
}

// oneShotTime is the first time after from, in its zone, that a cron
// expression with a plain minute, hour, day and month matches, which is
// how a one-time reminder is written ("57 14 25 12 *"). ok is false for
// any other expression.
func oneShotTime(cron string, from time.Time) (time.Time, bool) {
	f := strings.Fields(cron)
	if len(f) != 5 || f[4] != "*" {
		return time.Time{}, false
	}
	limits := [4][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}}
	var n [4]int
	for i, l := range limits {
		v, err := strconv.Atoi(f[i])
		if err != nil || v < l[0] || v > l[1] {
			return time.Time{}, false
		}
		n[i] = v
	}
	from = from.Truncate(time.Minute)
	for y := from.Year(); y <= from.Year()+1; y++ {
		t := time.Date(y, time.Month(n[3]), n[2], n[1], n[0], 0, 0, from.Location())
		if t.Day() == n[2] && !t.Before(from) {
			return t, true
		}
	}
	return time.Time{}, false
}
