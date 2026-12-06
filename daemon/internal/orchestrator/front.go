package orchestrator

// Which orchestrator is in front (#283, for the day review in
// CyborgStudio #1750): the app says so when the user switches tabs, and
// the daemon only remembers the last switch, in memory. It keeps no log
// and no timers; a reader polls Front.

import (
	"fmt"
	"sync"
	"time"
)

type frontState struct {
	mu    sync.Mutex
	id    string
	since time.Time
}

// Front is the orchestrator in front and when it came there.
type Front struct {
	Info
	Since time.Time
}

// SetFront notes that orchestrator id is now in front. The same one again
// keeps its time.
func (c *Controller) SetFront(id string) error {
	if _, ok := c.entryOf(id); !ok {
		return fmt.Errorf("%w: %s", ErrUnknownOrchestrator, id)
	}
	c.front.mu.Lock()
	defer c.front.mu.Unlock()
	if c.front.id != id {
		c.front.id, c.front.since = id, time.Now().UTC()
	}
	return nil
}

// FrontNow is the orchestrator in front; false before any app said so,
// or when that one has since been removed.
func (c *Controller) FrontNow() (Front, bool) {
	c.front.mu.Lock()
	id, since := c.front.id, c.front.since
	c.front.mu.Unlock()
	if id == "" {
		return Front{}, false
	}
	info, ok := c.info(id)
	if !ok {
		return Front{}, false
	}
	return Front{Info: info, Since: since}, true
}
