package pty

import (
	"time"

	"golang.org/x/sys/unix"
)

// systemBootTime is when the machine booted (kern.boottime). A var for tests.
var systemBootTime = func() (time.Time, bool) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return time.Time{}, false
	}
	return time.Unix(tv.Unix()), true
}
