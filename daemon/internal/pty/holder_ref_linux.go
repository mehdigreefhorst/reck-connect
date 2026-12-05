package pty

import (
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// holderRef is a handle on a holder process this daemon did not start (one
// it reattached to after a restart). It is a pidfd: signals sent through it
// reach that process or nobody, never a process that was later given the
// same pid.
type holderRef struct {
	mu sync.Mutex
	fd int // -1 once closed
}

// openHolderRef opens a handle on pid; nil if that is not possible (old
// kernel, pid gone).
func openHolderRef(pid int) *holderRef {
	if pid <= 1 {
		return nil
	}
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		return nil
	}
	return &holderRef{fd: fd}
}

// signal sends sig to the holder; an error when it is gone.
func (r *holderRef) signal(sig syscall.Signal) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fd < 0 {
		return syscall.ESRCH
	}
	return unix.PidfdSendSignal(r.fd, sig, nil, 0)
}

func (r *holderRef) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fd >= 0 {
		_ = unix.Close(r.fd)
		r.fd = -1
	}
}
