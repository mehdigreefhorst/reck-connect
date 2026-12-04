// Package peercred reads the uid and pid of the process on the other end of
// a unix socket: SO_PEERCRED on Linux, LOCAL_PEERCRED (what getpeereid uses)
// plus LOCAL_PEERPID on macOS. Both the holder (checking the daemon) and the
// daemon (checking a holder, against a squatted socket) use it.
package peercred

import (
	"errors"
	"fmt"
	"net"
)

// Cred is the peer's identity as reported by the kernel.
type Cred struct {
	UID int
	PID int
}

// ErrUnsupported is returned on platforms without a peer-credential API.
var ErrUnsupported = errors.New("peercred: unsupported platform")

// Get returns the credentials of the peer of c.
func Get(c *net.UnixConn) (Cred, error) {
	raw, err := c.SyscallConn()
	if err != nil {
		return Cred{}, fmt.Errorf("peercred: %w", err)
	}
	var (
		cred   Cred
		getErr error
	)
	if err := raw.Control(func(fd uintptr) { cred, getErr = getFD(int(fd)) }); err != nil {
		return Cred{}, fmt.Errorf("peercred: %w", err)
	}
	if getErr != nil {
		return Cred{}, fmt.Errorf("peercred: %w", getErr)
	}
	return cred, nil
}
