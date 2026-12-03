package orchestrator

// The start guard keeps a orchestrator that dies at start from being
// started again and again: the open Orchestrate view asks for it every
// second while it has no pane. A start that exits within the early-exit
// window counts as failed. After a failed start with user flags the next
// one goes without them; after two failed starts in a row, starts are
// refused for a back-off that doubles up to a cap. A start that outlives
// the window, a restart, a reset or new settings clear it all.

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

const (
	defaultEarlyExit   = 5 * time.Second
	defaultBackoffBase = 30 * time.Second
	backoffCap         = 5 * time.Minute
)

// ErrStartBackoff is returned by Ensure while starts are held back.
var ErrStartBackoff = errors.New("orchestrator keeps exiting at start; waiting before trying again")

type startGuard struct {
	mu          sync.Mutex
	earlyExit   time.Duration
	backoffBase time.Duration
	gen         int // bumped by clear, so a watcher of an older start is ignored
	failures    int
	noUserFlags bool
	notBefore   time.Time
	lastErr     string
}

// admit says whether a start may happen now and whether it may use the
// user's flags.
func (g *startGuard) admit(now time.Time) (useUserFlags bool, err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now.Before(g.notBefore) {
		return false, fmt.Errorf("%w (%s)", ErrStartBackoff, g.notBefore.Sub(now).Round(time.Second))
	}
	return !g.noUserFlags, nil
}

// watch judges a start: it fails if the pane exits within the window.
func (g *startGuard) watch(p *pty.Pane, userFlags []string) {
	g.mu.Lock()
	gen, window := g.gen, g.earlyExit
	g.mu.Unlock()
	go func() {
		exited := p.WaitForExit(window)
		g.mu.Lock()
		defer g.mu.Unlock()
		if gen != g.gen {
			return
		}
		if !exited {
			g.failures, g.noUserFlags, g.notBefore, g.lastErr = 0, false, time.Time{}, ""
			return
		}
		g.failures++
		if len(userFlags) > 0 {
			g.noUserFlags = true
			g.lastErr = fmt.Sprintf("Claude exited right after starting with %s. The orchestrator now starts without your flags; fix them and restart it.", strings.Join(userFlags, " "))
			return
		}
		if g.failures < 2 {
			// One quick exit may be a fluke: the next start goes ahead.
			g.lastErr = "The orchestrator exited right after starting; trying again."
			return
		}
		backoff := g.backoffBase << min(g.failures-2, 8)
		if backoff > backoffCap || backoff <= 0 {
			backoff = backoffCap
		}
		g.notBefore = time.Now().Add(backoff)
		g.lastErr = fmt.Sprintf("The orchestrator exits right after starting. Next try in %s; see its pane for the error.", backoff.Round(time.Second))
	}()
}

// clear forgets failures, e.g. after the user changed something.
func (g *startGuard) clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gen++
	g.failures, g.noUserFlags, g.notBefore, g.lastErr = 0, false, time.Time{}, ""
}

func (g *startGuard) state() (failures int, lastErr string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.failures, g.lastErr
}

// newStartGuard is a guard with the controller's current timing.
func (c *Controller) newStartGuard() *startGuard {
	c.timingMu.Lock()
	defer c.timingMu.Unlock()
	return &startGuard{earlyExit: c.earlyExit, backoffBase: c.backoffBase}
}

// clearStartGuards forgets every orchestrator's failed starts.
func (c *Controller) clearStartGuards() {
	for _, inst := range c.instances() {
		inst.starts.clear()
	}
}

// SetStartTiming changes the early-exit window and the first back-off,
// for every orchestrator.
func (c *Controller) SetStartTiming(earlyExit, backoff time.Duration) {
	c.timingMu.Lock()
	c.earlyExit, c.backoffBase = earlyExit, backoff
	c.timingMu.Unlock()
	for _, inst := range c.instances() {
		inst.starts.mu.Lock()
		inst.starts.earlyExit, inst.starts.backoffBase = earlyExit, backoff
		inst.starts.mu.Unlock()
	}
}

// LastStartError describes the first orchestrator's last failed start,
// or "" when its last start went well.
func (c *Controller) LastStartError() string { return c.lastStartErrorOf(FirstID) }

func (c *Controller) lastStartErrorOf(id string) string {
	inst, ok := c.instance(id)
	if !ok {
		return ""
	}
	_, msg := inst.starts.state()
	return msg
}

func (c *Controller) startFailures() int {
	inst, ok := c.instance(FirstID)
	if !ok {
		return 0
	}
	n, _ := inst.starts.state()
	return n
}
