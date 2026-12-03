package pty

import (
	"bufio"
	"bytes"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// restoreMemFloorPercent: at boot, awake chats are only spawned while at
// least this share of memory is available. The rest come back sleeping.
const restoreMemFloorPercent = 25

// errMemInfoUnsupported: no cheap memory reading on this OS (macOS). The
// boot memory guard is skipped.
var errMemInfoUnsupported = errors.New("memory reading not supported on this OS")

// readMemInfo returns total and available memory in bytes. Linux only.
func readMemInfo() (total, avail uint64, err error) {
	if runtime.GOOS != "linux" {
		return 0, 0, errMemInfoUnsupported
	}
	raw, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, 0, err
	}
	return parseProcMeminfo(raw)
}

// parseProcMeminfo reads MemTotal and MemAvailable (kB) from /proc/meminfo.
func parseProcMeminfo(raw []byte) (total, avail uint64, err error) {
	var haveTotal, haveAvail bool
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		v, perr := strconv.ParseUint(fields[1], 10, 64)
		if perr != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			total, haveTotal = v*1024, true
		case "MemAvailable:":
			avail, haveAvail = v*1024, true
		}
	}
	if !haveTotal || !haveAvail || total == 0 {
		return 0, 0, errors.New("meminfo: MemTotal or MemAvailable missing")
	}
	return total, avail, nil
}

// restoreChatBytes is what one restored Claude chat is budgeted to use
// once it has loaded its conversation (they settle at 300-500 MB).
const restoreChatBytes = 400 << 20

// restoreSpawnBudget is how many Claude chats the boot restore may spawn:
// (available - floor% of total) / restoreChatBytes, at least 0. -1 means
// no limit: an unreadable reading must not keep chats asleep, since the
// guard is a safety net, not a gate.
func (m *Manager) restoreSpawnBudget() int {
	read := m.memInfo
	if read == nil {
		read = readMemInfo
	}
	total, avail, err := read()
	if err != nil || total == 0 {
		return -1
	}
	floor := total / 100 * restoreMemFloorPercent
	if avail <= floor {
		return 0
	}
	return int((avail - floor) / restoreChatBytes)
}
