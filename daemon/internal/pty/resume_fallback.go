package pty

import (
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
)

// Resume fallback (issue #233).
//
// A resume takes the model/effort the session last ran with from its
// transcript. Should Claude refuse that value (a model since withdrawn, a
// value this Claude does not know) it exits at once, and every later
// resume would do the same. So a resume whose argv carries such an
// override is watched: if the child exits with a non-zero code within
// ResumeEarlyExitWindow, the pane is started once more, in place, with the
// plain launch flags. Subscribers and the pane's identity carry over and
// the pane's exit callbacks do not fire for the first child. A deliberate
// Kill or a hibernation is never retried.

// ResumeEarlyExitWindow is how soon after starting an exit counts as
// "exited at once". It matches the orchestrator's start guard.
const ResumeEarlyExitWindow = 5 * time.Second

var resumeEarlyExitNanos atomic.Int64

func init() { resumeEarlyExitNanos.Store(int64(ResumeEarlyExitWindow)) }

func resumeEarlyExitWindow() time.Duration { return time.Duration(resumeEarlyExitNanos.Load()) }

// earlyExitRetry is the launch to fall back to.
type earlyExitRetry struct {
	argv     []string
	cwd      string
	env      []string
	override []string
}

// armResumeFallback arms (or, for a plan without an override, clears) the
// pane's one-shot fallback. Call it before the child starts.
func (p *Pane) armResumeFallback(plan agent.SpawnPlan, cwd string, env []string) {
	var r *earlyExitRetry
	if len(plan.FallbackArgv) > 0 && len(plan.SessionOverride) > 0 {
		r = &earlyExitRetry{
			argv:     append([]string(nil), plan.FallbackArgv...),
			cwd:      cwd,
			env:      append([]string(nil), env...),
			override: append([]string(nil), plan.SessionOverride...),
		}
	}
	p.mu.Lock()
	p.earlyRetry = r
	p.fellBack = false
	p.mu.Unlock()
}

// resumeFellBack reports whether the pane's latest resume was started
// again with the plain launch flags.
func (p *Pane) resumeFellBack() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fellBack
}

// takeEarlyExitRetryLocked returns the armed fallback if this exit
// qualifies for it, and always disarms it. p.mu must be held.
func (p *Pane) takeEarlyExitRetryLocked(code int) *earlyExitRetry {
	r := p.earlyRetry
	p.earlyRetry = nil
	if r == nil || p.hibernating || code == 0 || time.Since(p.startedAt) >= resumeEarlyExitWindow() {
		return nil
	}
	p.fellBack = true
	return r
}

// retiredChild is what finalizeExit took off the pane for the exited
// child: its tty (closed here) and its read loop's done channel.
type retiredChild struct {
	tty      *os.File
	readDone chan struct{}
}

// retryAfterEarlyExit starts the fallback in place of the child that just
// exited. It reports false when the fallback must not or could not start
// (a Kill or a sleep came in meanwhile, or Start failed); the caller then
// finishes the exit as usual. p.retrying is set on entry and cleared here.
func (p *Pane) retryAfterEarlyExit(r *earlyExitRetry, code int, old retiredChild) bool {
	p.runRetryHook("taken")
	if old.readDone != nil {
		select {
		case <-old.readDone:
		case <-time.After(time.Second):
		}
	}
	if old.tty != nil {
		_ = old.tty.Close()
	}
	p.mu.Lock()
	cols, rows := p.cols, p.rows
	if p.retryCancelled || p.hibernating {
		p.retrying = false
		p.mu.Unlock()
		return false
	}
	p.mu.Unlock()

	slog.Warn("resume: claude exited at once with the session's model/effort — retrying with the launch flags",
		"pane", p.ID, "project", p.ProjectID, "code", code, "override", strings.Join(r.override, " "))
	p.broadcastOutput([]byte(fmt.Sprintf("\r\n[reck] Claude exited right away with %s (this chat's last settings); starting it with your launch flags instead.\r\n",
		strings.Join(r.override, " "))))
	if cols <= 0 {
		cols = defaultCols
	}
	if rows <= 0 {
		rows = defaultRows
	}
	p.runRetryHook("beforeStart")
	if err := p.Start(r.argv, r.cwd, cols, rows, r.env); err != nil {
		slog.Warn("resume: fallback start failed", "pane", p.ID, "err", err)
		p.mu.Lock()
		p.retrying = false
		p.mu.Unlock()
		return false
	}
	p.mu.Lock()
	cancelled := p.retryCancelled
	p.retrying, p.retryCancelled = false, false
	p.mu.Unlock()
	if cancelled {
		// A Kill landed before the new child was published and found
		// nothing to signal. Stop the new child; its exit ends the pane
		// the normal way.
		slog.Info("resume: pane killed during the fallback start — stopping it", "pane", p.ID)
		p.Kill()
	}
	return true
}

// broadcastOutput appends b to the replay buffer and sends it to viewers.
func (p *Pane) broadcastOutput(b []byte) {
	p.mu.Lock()
	p.replay.write(b)
	subs := make([]*Subscriber, 0, len(p.subs))
	for _, s := range p.subs {
		subs = append(subs, s)
	}
	p.mu.Unlock()
	for _, s := range subs {
		select {
		case s.Output <- b:
		default:
		}
	}
}

func (p *Pane) runRetryHook(stage string) {
	p.mu.Lock()
	h := p.retryHook
	p.mu.Unlock()
	if h != nil {
		h(stage)
	}
}
