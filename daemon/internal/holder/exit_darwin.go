//go:build darwin

package holder

import (
	"errors"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// waitExitNoReap blocks until pid exits and returns its status without
// reaping it, so its pid, pgid and sid stay reserved. macOS has no waitid
// in x/sys; kqueue's NOTE_EXITSTATUS reports the wait status instead. If the
// child is already a zombie when we register, the status comes from
// kern.proc.pid (p_xstat), which doesn't reap either.
func waitExitNoReap(pid int) (proto.ExitStatus, error) { return waitExitKqueue(pid, true) }

// exitPoll bounds each kevent wait; after it the zombie is checked directly,
// so an exit event missed by a registration that raced the exit can't hang.
const exitPoll = time.Second

func waitExitKqueue(pid int, register bool) (proto.ExitStatus, error) {
	kq, err := unix.Kqueue()
	if err != nil {
		return proto.ExitStatus{}, err
	}
	defer unix.Close(kq)
	var changes []unix.Kevent_t
	if register {
		var ev unix.Kevent_t
		unix.SetKevent(&ev, pid, unix.EVFILT_PROC, unix.EV_ADD|unix.EV_ONESHOT)
		ev.Fflags = unix.NOTE_EXIT | unix.NOTE_EXITSTATUS
		changes = []unix.Kevent_t{ev}
	}
	out := make([]unix.Kevent_t, 1)
	timeout := unix.NsecToTimespec(int64(exitPoll))
	for {
		n, err := unix.Kevent(kq, changes, out, &timeout)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return proto.ExitStatus{}, err
		}
		changes = nil
		if n == 1 && out[0].Flags&unix.EV_ERROR == 0 {
			return statusOf(syscall.WaitStatus(out[0].Data)), nil
		}
		if n == 1 && syscall.Errno(out[0].Data) != syscall.ESRCH {
			return proto.ExitStatus{}, syscall.Errno(out[0].Data)
		}
		// ESRCH (already a zombie) or a timeout: look at the process itself.
		if st, zombie, err := zombieStatus(pid); err != nil || zombie {
			return st, err
		}
	}
}

// zombieStatus reports whether pid is a zombie and, if so, its wait status.
func zombieStatus(pid int) (proto.ExitStatus, bool, error) {
	kp, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return proto.ExitStatus{}, false, err
	}
	if kp.Proc.P_pid != int32(pid) {
		return proto.ExitStatus{}, false, errors.New("holder: child already reaped")
	}
	if kp.Proc.P_stat != 5 { // SZOMB
		return proto.ExitStatus{}, false, nil
	}
	return statusOf(syscall.WaitStatus(kp.Proc.P_xstat)), true, nil
}
