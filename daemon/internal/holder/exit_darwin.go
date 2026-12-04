//go:build darwin

package holder

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// waitExitNoReap blocks until pid exits and returns its status without
// reaping it, so its pid, pgid and sid stay reserved. macOS has no waitid
// in x/sys; kqueue's NOTE_EXITSTATUS reports the wait status instead. If the
// child is already a zombie when we register, the status comes from
// kern.proc.pid (p_xstat), which doesn't reap either.
func waitExitNoReap(pid int) (proto.ExitStatus, error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return proto.ExitStatus{}, err
	}
	defer unix.Close(kq)
	var ev unix.Kevent_t
	unix.SetKevent(&ev, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
	ev.Fflags = unix.NOTE_EXIT | unix.NOTE_EXITSTATUS
	changes := []unix.Kevent_t{ev}
	out := make([]unix.Kevent_t, 1)
	for {
		n, err := unix.Kevent(kq, changes, out, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return proto.ExitStatus{}, err
		}
		changes = nil
		if n == 0 {
			continue
		}
		if out[0].Flags&unix.EV_ERROR != 0 {
			if syscall.Errno(out[0].Data) == syscall.ESRCH {
				return zombieStatus(pid)
			}
			return proto.ExitStatus{}, syscall.Errno(out[0].Data)
		}
		return statusOf(syscall.WaitStatus(out[0].Data)), nil
	}
}

func zombieStatus(pid int) (proto.ExitStatus, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return proto.ExitStatus{}, err
	}
	if kp.Proc.P_stat != 5 { // SZOMB
		return proto.ExitStatus{}, errors.New("holder: child gone but not a zombie")
	}
	return statusOf(syscall.WaitStatus(kp.Proc.P_xstat)), nil
}
