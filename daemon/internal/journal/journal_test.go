package journal

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
)

const chat = "station|web|s:aaaa"

var t0 = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

func newJournal(t *testing.T) (*Journal, *db.DB) {
	t.Helper()
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return New(d), d
}

type turnRow struct {
	sender, outcome, answeredBy string
	started, ended, next        sql.NullInt64
	wait                        int64
}

func turns(t *testing.T, d *db.DB) []turnRow {
	t.Helper()
	rows, err := d.R.Query(`SELECT coalesce(sender,''), coalesce(outcome,''), coalesce(answered_by,''), started_at, ended_at,
		next_message_at, permission_wait_ms FROM turns WHERE chat_id = ? ORDER BY id`, chat)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []turnRow
	for rows.Next() {
		var r turnRow
		if err := rows.Scan(&r.sender, &r.outcome, &r.answeredBy, &r.started, &r.ended, &r.next, &r.wait); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

type msgRow struct {
	role, sender, text string
	turn               sql.NullInt64
	at                 int64
}

func messages(t *testing.T, d *db.DB) []msgRow {
	t.Helper()
	rows, err := d.R.Query(`SELECT role, coalesce(sender,''), coalesce(text,''), turn_id, at FROM messages WHERE chat_id = ? ORDER BY id`, chat)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []msgRow
	for rows.Next() {
		var r msgRow
		if err := rows.Scan(&r.role, &r.sender, &r.text, &r.turn, &r.at); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func ms(t time.Time) int64 { return t.UnixMilli() }

func TestJournal_PromptReplyAndTurn(t *testing.T) {
	j, d := newJournal(t)
	j.Event(chat, Event{Kind: events.KindUserPrompt, At: at(0), Sender: "user", Text: "fix it"})
	j.Event(chat, Event{Kind: events.KindPreTool, At: at(5)})
	j.Event(chat, Event{Kind: events.KindStop, At: at(30), Text: "fixed"})
	tr := turns(t, d)
	if len(tr) != 1 || tr[0].sender != "user" || tr[0].outcome != "done" || tr[0].started.Int64 != ms(at(0)) || tr[0].ended.Int64 != ms(at(30)) {
		t.Fatalf("turns = %+v", tr)
	}
	m := messages(t, d)
	if len(m) != 2 || m[0].role != "sent" || m[0].sender != "user" || m[0].text != "fix it" || m[0].at != ms(at(0)) ||
		m[1].role != "reply" || m[1].sender != "agent" || m[1].text != "fixed" || m[1].turn != m[0].turn || !m[0].turn.Valid {
		t.Fatalf("messages = %+v", m)
	}
}

func TestJournal_OutcomesAndPermissionWait(t *testing.T) {
	j, d := newJournal(t)
	j.Event(chat, Event{Kind: events.KindUserPrompt, At: at(0), Sender: "orchestrator:main", Text: "a"})
	j.Event(chat, Event{Kind: events.KindPermissionRequest, At: at(10)})
	j.Event(chat, Event{Kind: events.KindPermissionRequest, At: at(12)}) // still waiting: counted once
	j.Event(chat, Event{Kind: events.KindPostTool, At: at(25)})
	j.Event(chat, Event{Kind: events.KindElicitation, At: at(30)})
	j.Event(chat, Event{Kind: events.KindStopFailure, At: at(35)})
	j.Event(chat, Event{Kind: events.KindUserPrompt, At: at(40), Sender: "user", Text: "b"})
	j.Event(chat, Event{Kind: events.KindUserInterrupt, At: at(50)})
	tr := turns(t, d)
	if len(tr) != 2 {
		t.Fatalf("turns = %+v", tr)
	}
	if tr[0].outcome != "error" || tr[0].wait != 20_000 || tr[0].sender != "orchestrator:main" {
		t.Errorf("first turn = %+v (want error, 15s+5s wait)", tr[0])
	}
	if tr[0].next.Int64 != ms(at(40)) || tr[0].answeredBy != "user" {
		t.Errorf("the next prompt answers the first turn: %+v", tr[0])
	}
	if tr[1].outcome != "interrupted" || tr[1].ended.Int64 != ms(at(50)) {
		t.Errorf("second turn = %+v", tr[1])
	}
}

// A turn no prompt started (an inbox notice, a task): recorded from its
// first event, by system, with no sent message.
func TestJournal_StopWithoutAPromptIsASystemTurn(t *testing.T) {
	j, d := newJournal(t)
	j.Event(chat, Event{Kind: events.KindPreTool, At: at(3)})
	j.Event(chat, Event{Kind: events.KindStop, At: at(9), Text: "done"})
	j.Event(chat, Event{Kind: events.KindStop, At: at(20)}) // a second Stop alone: its own time
	tr := turns(t, d)
	if len(tr) != 2 || tr[0].sender != "system" || tr[0].started.Int64 != ms(at(3)) || tr[1].started.Int64 != ms(at(20)) {
		t.Fatalf("turns = %+v", tr)
	}
	if m := messages(t, d); len(m) != 1 || m[0].role != "reply" {
		t.Fatalf("messages = %+v", m)
	}
}

// A prompt typed during a turn runs after it: its turn starts at the Stop.
func TestJournal_APromptDuringATurnRunsNext(t *testing.T) {
	j, d := newJournal(t)
	j.Event(chat, Event{Kind: events.KindUserPrompt, At: at(0), Sender: "user", Text: "one"})
	j.Event(chat, Event{Kind: events.KindUserPrompt, At: at(5), Sender: "user", Text: "two"})
	j.Event(chat, Event{Kind: events.KindStop, At: at(10)})
	j.Event(chat, Event{Kind: events.KindStop, At: at(20)})
	tr := turns(t, d)
	if len(tr) != 2 || tr[1].started.Int64 != ms(at(10)) || tr[1].ended.Int64 != ms(at(20)) || tr[0].next.Int64 != ms(at(5)) {
		t.Fatalf("turns = %+v", tr)
	}
	if m := messages(t, d); len(m) != 2 || m[1].text != "two" || m[1].at != ms(at(5)) {
		t.Fatalf("messages = %+v", m)
	}
}

func TestJournal_ChatsApartAndAFailedWriteStopsNothing(t *testing.T) {
	j, d := newJournal(t)
	d.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON messages BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	j.Event(chat, Event{Kind: events.KindUserPrompt, At: at(0), Sender: "user", Text: "lost"})
	d.W.Exec(`DROP TRIGGER refuse`)
	j.Event("station|web|s:bbbb", Event{Kind: events.KindUserPrompt, At: at(1), Sender: "user", Text: "other"})
	j.Event(chat, Event{Kind: events.KindStop, At: at(9), Text: "ok"})
	tr := turns(t, d)
	if len(tr) != 1 || tr[0].ended.Int64 != ms(at(9)) {
		t.Fatalf("the chat's turn still ends: %+v", tr)
	}
}
