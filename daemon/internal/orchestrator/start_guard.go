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

func newStartGuard() *startGuard {
	return &startGuard{earlyExit: defaultEarlyExit, backoffBase: defaultBackoffBase}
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

// SetStartTiming changes the early-exit window and the first back-off.
func (c *Controller) SetStartTiming(earlyExit, backoff time.Duration) {
	c.starts.mu.Lock()
	defer c.starts.mu.Unlock()
	c.starts.earlyExit, c.starts.backoffBase = earlyExit, backoff
}

// LastStartError describes the last failed start, or "" when the last
// start went well.
func (c *Controller) LastStartError() string {
	_, msg := c.starts.state()
	return msg
}

func (c *Controller) startFailures() int {
	n, _ := c.starts.state()
	return n
}
