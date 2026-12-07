package artifacts

import (
	"fmt"

	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/proto"
)

// orchestratorStripQuery: every live chip of the chats in an
// orchestrator's panel (placed by it or shown by the app) and of its own
// chat, newest first. One chip per artifact is made from it in Go.
const orchestratorStripQuery = `WITH panel(chat_id) AS (
	  SELECT chat_id FROM orchestrator_chats
	  WHERE machine = ?1 AND orchestrator_id = ?2 AND (placed = 1 OR shown = 1)
	  UNION SELECT ?3 WHERE ?3 <> ''
	)
	SELECT a.id, a.url, coalesce(a.title,''), coalesce(a.slug,''), ca.chat_id, ca.updated_at
	FROM panel p
	JOIN chat_artifacts ca ON ca.chat_id = p.chat_id AND ca.removed_at IS NULL
	JOIN artifacts a ON a.id = ca.artifact_id
	ORDER BY ca.updated_at DESC, ca.arrival DESC`

// OrchestratorStrip is an orchestrator's artifact strip: one chip per
// artifact held by a chat in its panel or by ownChat ("" for none),
// newest first, at most limit (0 = all). Each chip lists the chats
// holding it, the newest publisher first; it takes its time from that one.
func OrchestratorStrip(d *db.DB, machine, orchestratorID, ownChat string, limit int) ([]proto.OrchArtifact, error) {
	rows, err := d.R.Query(orchestratorStripQuery, machine, orchestratorID, ownChat)
	if err != nil {
		return nil, fmt.Errorf("artifacts: orchestrator strip %s: %w", orchestratorID, err)
	}
	defer rows.Close()
	out := []proto.OrchArtifact{}
	at := map[int64]int{}
	for rows.Next() {
		var id, ms int64
		var a proto.OrchArtifact
		var chat string
		if err := rows.Scan(&id, &a.URL, &a.Title, &a.Slug, &chat, &ms); err != nil {
			return nil, err
		}
		src := proto.OrchArtifactSource{ChatID: chat, UpdatedAt: db.FromMs(ms)}
		if i, ok := at[id]; ok {
			out[i].Sources = append(out[i].Sources, src)
			continue
		}
		if limit > 0 && len(out) == limit {
			continue // still read: a chip already listed may gain a source
		}
		a.UpdatedAt = src.UpdatedAt
		a.Sources = []proto.OrchArtifactSource{src}
		at[id] = len(out)
		out = append(out, a)
	}
	return out, rows.Err()
}
