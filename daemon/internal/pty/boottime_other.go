//go:build !linux && !darwin

package pty

import "time"

// systemBootTime (a var for tests) is unknown here: a resumed chat says "a restart".
var systemBootTime = func() (time.Time, bool) { return time.Time{}, false }
