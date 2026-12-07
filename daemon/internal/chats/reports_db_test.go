package chats

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestStoreReports_EveryReportIsARow(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l := NewReportLog()
	StoreReports(l, d, "station")
	r := l.Add(proto.ChatReport{ChatID: "station|p|s:a", Outcome: "done", Summary: "did it",
		Orchestrator: "main", At: "2026-12-07T09:00:00Z"})
	var epoch, chat, orch, kind, body string
	var seq, at int64
	for i := 0; i < 100; i++ { // written on the store's own goroutine
		var n int
		if d.R.QueryRow(`SELECT count(*) FROM reports`).Scan(&n); n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := d.R.QueryRow(`SELECT epoch, seq, chat_id, orchestrator_id, kind, body, at FROM reports WHERE machine = 'station'`).
		Scan(&epoch, &seq, &chat, &orch, &kind, &body, &at); err != nil {
		t.Fatal(err)
	}
	var got proto.ChatReport
	json.Unmarshal([]byte(body), &got)
	if epoch != l.Epoch() || seq != int64(r.Seq) || chat != r.ChatID || orch != "main" || kind != "done" || got.Summary != "did it" || at == 0 {
		t.Fatalf("row = %s %d %s %s %s %s %d", epoch, seq, chat, orch, kind, body, at)
	}
}

// A report that cannot be stored still reaches the orchestrator.
func TestStoreReports_AFailedWriteStopsNothing(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	d.W.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON reports BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	l := NewReportLog()
	StoreReports(l, d, "station")
	told := 0
	l.Subscribe(func(proto.ChatReport) { told++ })
	l.Add(proto.ChatReport{ChatID: "c", Outcome: "done"})
	if told != 1 || len(l.After(0)) != 1 {
		t.Fatalf("told %d, ring %d", told, len(l.After(0)))
	}
}

// Review I2: a report reaches its subscribers while reck.db is busy.
func TestStoreReports_ABusyDatabaseDelaysNothing(t *testing.T) {
	d, err := db.Open(filepath.Join(t.TempDir(), "reck.db"), db.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	l := NewReportLog()
	StoreReports(l, d, "station")
	told := make(chan struct{}, 1)
	l.Subscribe(func(proto.ChatReport) { told <- struct{}{} })
	tx, err := d.W.Begin() // holds the one writer connection
	if err != nil {
		t.Fatal(err)
	}
	go l.Add(proto.ChatReport{ChatID: "c", Outcome: "done"})
	select {
	case <-told:
	case <-time.After(time.Second):
		t.Error("the report waited for the database")
	}
	tx.Rollback()
}
