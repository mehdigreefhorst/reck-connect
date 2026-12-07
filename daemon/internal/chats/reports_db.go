package chats

import (
	"encoding/json"
	"log/slog"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

// StoreReports writes every report l takes to reck.db's reports table,
// with l's epoch and the report's sequence number. Kept forever; the ring
// in memory stays as it is, for peers that poll it. A write that fails is
// logged: the report still reaches its orchestrator.
func StoreReports(l *ReportLog, d *db.DB, machine string) {
	epoch := l.Epoch()
	l.Subscribe(func(r proto.ChatReport) {
		body, err := json.Marshal(r)
		if err == nil {
			at := time.Now()
			if t, perr := time.Parse(time.RFC3339, r.At); perr == nil {
				at = t
			}
			_, err = d.W.Exec(`INSERT INTO reports(machine, epoch, seq, chat_id, orchestrator_id, kind, body, at)
				VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(machine, epoch, seq) DO NOTHING`,
				machine, epoch, r.Seq, r.ChatID, r.Orchestrator, r.Outcome, string(body), db.NowMs(at))
		}
		if err != nil {
			slog.Warn("reports: could not store a report in reck.db", "chat", r.ChatID, "seq", r.Seq, "err", err)
		}
	})
}
