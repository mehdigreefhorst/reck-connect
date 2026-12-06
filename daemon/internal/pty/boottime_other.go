//go:build !linux && !darwin

package pty

import "time"

// systemBootTime is unknown here: a resumed chat says "a restart".
func systemBootTime() (time.Time, bool) { return time.Time{}, false }
