package pty

import (
	"bufio"
	"bytes"
	"errors"
	"strconv"
	"strings"
)

// restoreMemFloorPercent: at boot, awake chats are only spawned while at
// least this share of memory is available. The rest come back sleeping.
const restoreMemFloorPercent = 25

// readRestoreMemInfo returns total and available memory in bytes, from
// the same reader the memory sleep rule uses (Linux and macOS).
func readRestoreMemInfo() (total, avail uint64, err error) {
	mi, err := ReadMemInfo()
	if err != nil {
		return 0, 0, err
	}
	return mi.Total, mi.Available, nil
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
	n, _, _ := m.restoreSpawnBudgetReading()
	return n
}

// restoreSpawnBudgetReading is restoreSpawnBudget with the reading it was
// computed from (zero when unreadable), for the sleep record of a chat
// it keeps asleep.
func (m *Manager) restoreSpawnBudgetReading() (budget int, total, avail uint64) {
	read := m.memInfo
	if read == nil {
		read = readRestoreMemInfo
	}
	total, avail, err := read()
	if err != nil || total == 0 {
		return -1, 0, 0
	}
	floor := total / 100 * restoreMemFloorPercent
	if avail <= floor {
		return 0, total, avail
	}
	return int((avail - floor) / restoreChatBytes), total, avail
}
