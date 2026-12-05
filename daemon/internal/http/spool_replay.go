package http

import (
	"log/slog"
	nethttp "net/http"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hookspool"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// ReplaySpool applies hook events and usage samples a reattached pane's
// hooks spooled while no daemon was up (phase 5 of
// docs/plans/chats-survive-daemon-restart.md), oldest first, through the
// same code as the live endpoints. Install it with Manager.SetSpoolReplayer.
//
// Each line must be one the endpoint would have accepted: it names this
// pane and its path, carries a valid HMAC over its body with the pane's
// hook secret, and its nonce is new (so an event whose POST timed out but
// reached the daemon live, or one replayed already, is not applied twice).
// Only the timestamp window is not enforced: spooled events are old by
// design, and the spool dir is private to this user. Replayed nonces go
// into the live store's own replayed set (not its per-pane cap), so the
// same event arriving live afterwards is answered as a duplicate. It
// reports how many entries were applied.
func (s *Server) ReplaySpool(pane *pty.Pane, entries []hookspool.Entry) int {
	applied := 0
	for _, e := range entries {
		if err := e.Validate(pane.ID); err != nil {
			slog.Info("spool replay: line skipped", "pane", pane.ID, "reason", err.Error())
			continue
		}
		body := []byte(e.Body)
		if !hookMACValid(pane.HookSecret, nethttp.MethodPost, e.Path, body, e.Sig) {
			slog.Info("spool replay: line skipped", "pane", pane.ID, "reason", hookAuthReasonBadSignature)
			continue
		}
		if !s.hookNonceStore().MarkReplayed(pane.ID, e.Nonce) {
			continue // it reached the daemon live after all, or was replayed already
		}
		var code int
		var msg string
		switch e.Route {
		case hookspool.RouteAgentEvent:
			_, code, msg = s.applyAgentEvent(pane, e.Agent, events.Kind(e.Kind), body, time.UnixMilli(e.AtMs).UTC(), true)
		case hookspool.RouteUsageSample:
			_, code, msg = s.applyUsageSample(pane, e.Agent, body)
		}
		if code != 0 {
			slog.Info("spool replay: line rejected", "pane", pane.ID, "route", e.Route, "code", code, "reason", msg)
			continue
		}
		applied++
	}
	return applied
}
