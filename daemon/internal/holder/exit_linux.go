//go:build linux

package holder

import (
	"encoding/binary"
	"errors"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// si_code values for SIGCHLD.
const (
	cldExited = 1
	cldKilled = 2
	cldDumped = 3
)

// waitExitNoReap blocks until pid exits and returns its status, leaving it a
// zombie (WNOWAIT) so its pid, pgid and sid can't be reused yet.
func waitExitNoReap(pid int) (proto.ExitStatus, error) {
	for {
		var info unix.Siginfo
		err := unix.Waitid(unix.P_PID, pid, &info, unix.WEXITED|unix.WNOWAIT, nil)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return proto.ExitStatus{}, err
		}
		return siginfoStatus(&info), nil
	}
}

// siginfoStatus reads si_status from the siginfo union, which x/sys leaves
// opaque: it follows si_pid and si_uid, and the union starts at 16 on 64-bit
// targets (12 on 32-bit).
func siginfoStatus(info *unix.Siginfo) proto.ExitStatus {
	raw := (*[unsafe.Sizeof(unix.Siginfo{})]byte)(unsafe.Pointer(info))
	off := 24
	if unsafe.Sizeof(uintptr(0)) == 4 {
		off = 20
	}
	status := int(int32(binary.NativeEndian.Uint32(raw[off : off+4])))
	switch info.Code {
	case cldExited:
		return proto.ExitStatus{Code: status}
	case cldKilled, cldDumped:
		return proto.ExitStatus{Code: -1, Signal: status}
	}
	return proto.ExitStatus{Code: -1}
}
