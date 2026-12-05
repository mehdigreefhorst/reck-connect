package pty

import (
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
)

// Missed events: phase 5 of docs/plans/chats-survive-daemon-restart.md.
//
// A chat in a pane holder keeps running while no daemon is up, and its
// hooks keep firing. Each holder pane's env names its spool
// (RECK_EVENT_SPOOL=<holder dir>/spool/<pane id>.jsonl); a hook whose POST
// fails appends the event there. After the daemon takes the pane back it
// replays the spool through the HTTP server's live path (SpoolReplayer),
// then once more after it starts serving (DrainHolderSpools), for hooks
// that fired while it was still booting. The dir is 0700 and ours, so the
// lines are trusted as far as their HMAC, pane, kind and size check out.

// SpoolReplayer applies a pane's spooled entries, oldest first, exactly as
// the live endpoints would (except the timestamp window: the events are
// old by design). It reports how many it applied.
type SpoolReplayer func(p *Pane, entries []hookspool.Entry) int

// SetSpoolReplayer installs the replayer; until one is installed spools
// are left for a daemon that can apply them.
func (m *Manager) SetSpoolReplayer(fn SpoolReplayer) {
	if fn == nil {
		m.spoolReplayer.Store(nil)
		return
	}
	m.spoolReplayer.Store(&fn)
}

// holderSpooler is a holder host with a spool dir.
type holderSpooler interface {
	spoolDir() (string, error)
}

func (h *execHolderHost) spoolDir() (string, error) {
	dir, err := h.socketDir()
	if err != nil {
		return "", err
	}
	return hookspool.Dir(dir), nil
}

func spoolDirOf(host holderHost) (string, bool) {
	sp, ok := host.(holderSpooler)
	if !ok {
		return "", false
	}
	dir, err := sp.spoolDir()
	return dir, err == nil
}

// withSpoolEnv adds RECK_EVENT_SPOOL for pane id to a holder child's env
// (a copy). Without a usable spool dir the env is returned unchanged and
// the pane's hooks drop failed events, as without holders.
func withSpoolEnv(host holderHost, id string, env []string) []string {
	dir, ok := spoolDirOf(host)
	if !ok {
		return env
	}
	if err := hookspool.EnsureDir(dir); err != nil {
		slog.Warn("pane holder: no spool dir; hooks fired while no daemon is up will be lost", "dir", dir, "err", err)
		return env
	}
	path, err := hookspool.Path(dir, id)
	if err != nil {
		return env
	}
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if len(kv) > len(hookspool.EnvVar) && kv[:len(hookspool.EnvVar)+1] == hookspool.EnvVar+"=" {
			continue
		}
		out = append(out, kv)
	}
	return append(out, hookspool.EnvVar+"="+path)
}

// noteEventTime moves the pane's last-event time forward to at.
func (p *Pane) noteEventTime(at time.Time) {
	if at.IsZero() {
		return
	}
	ms := at.UnixMilli()
	for {
		cur := p.lastEventMs.Load()
		if ms <= cur || p.lastEventMs.CompareAndSwap(cur, ms) {
			return
		}
	}
}

// replaySpool drains pane p's spool through the replayer. Lines older than
// the last event the pane saw are stale (a leftover a drain missed) and
// are dropped. It reports how many entries were applied.
func (m *Manager) replaySpool(host holderHost, p *Pane) int {
	fn := m.spoolReplayer.Load()
	if fn == nil {
		return 0
	}
	dir, ok := spoolDirOf(host)
	if !ok {
		return 0
	}
	m.spoolMu.Lock()
	defer m.spoolMu.Unlock()
	res, err := hookspool.Take(dir, p.ID)
	if err != nil {
		slog.Warn("pane holder: reading the event spool", "pane_id", p.ID, "err", err)
	}
	notBefore := p.lastEventMs.Load()
	fresh := make([]hookspool.Entry, 0, len(res.Entries))
	for _, e := range res.Entries {
		if e.AtMs >= notBefore {
			fresh = append(fresh, e)
		}
	}
	applied := 0
	if len(fresh) > 0 {
		applied = (*fn)(p, fresh)
	}
	if len(res.Entries)+res.Skipped > 0 {
		slog.Info("pane holder: replayed events missed while no daemon was up", "pane_id", p.ID,
			"applied", applied, "stale", len(res.Entries)-len(fresh), "invalid", res.Skipped,
			"state", p.AgentState())
	}
	return applied
}

// DrainHolderSpools replays the spools of every pane on a holder: events
// spooled while this daemon was booting (after its first replay, before it
// served HTTP). Call it a few seconds after the server starts serving. It
// reports how many entries were applied.
func (m *Manager) DrainHolderSpools() int {
	host := currentHolderHost()
	if host == nil {
		return 0
	}
	n := 0
	for _, p := range m.AllPanes() {
		if p.onHolder() {
			n += m.replaySpool(host, p)
		}
	}
	return n
}

// sweepHolderSpools removes the spools of panes that no longer exist: not
// a pane of this daemon, not left alone in a holder, no holder socket.
func (m *Manager) sweepHolderSpools(host holderHost) int {
	dir, ok := spoolDirOf(host)
	if !ok {
		return 0
	}
	held := m.heldElsewhereIDs()
	sockDir := filepath.Dir(dir)
	n := hookspool.Sweep(dir, func(id string) bool {
		if held[id] {
			return true
		}
		if _, known := m.PaneByID(id); known {
			return true
		}
		fi, err := os.Lstat(filepath.Join(sockDir, id+".sock"))
		return err == nil && fi.Mode().Type() == os.ModeSocket
	})
	if n > 0 {
		slog.Info("pane holder: removed event spools of chats that ended", "count", n)
	}
	return n
}
