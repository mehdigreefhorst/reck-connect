package orchestrator

import (
	"crypto/subtle"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

// resolveHolderEnv gives a chat reattached after a daemon restart its
// orchestrator token back (docs/plans/chats-survive-daemon-restart.md,
// phase 4). The running process still has the token in its environment;
// the holder's meta names it only by digest, so the token is never stored
// with the holder. The pane is recorded as that orchestrator's, so the
// token, the orchestrator and the pane stay matched. A later wake starts
// the process with the token again.
func (c *Controller) resolveHolderEnv(paneID, projectID, name, digest string) (string, bool) {
	if projectID != ProjectID || name != TokenEnv {
		return "", false
	}
	c.regMu.Lock()
	defer c.regMu.Unlock()
	for _, inst := range c.insts {
		if subtle.ConstantTimeCompare([]byte(pty.EnvDigest(inst.token)), []byte(digest)) == 1 {
			inst.paneID = paneID
			return inst.token, true
		}
	}
	return "", false
}
