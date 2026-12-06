package pty

import (
	"time"

	"golang.org/x/sys/unix"
)

// systemBootTime is when the machine booted: now minus the uptime. A var
// for tests.
var systemBootTime = func() (time.Time, bool) {
	var si unix.Sysinfo_t
	if err := unix.Sysinfo(&si); err != nil {
		return time.Time{}, false
	}
	return time.Now().Add(-time.Duration(si.Uptime) * time.Second), true
}
