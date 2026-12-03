package pty

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

// MemInfo is the machine's memory as the sleep rule sees it, in bytes.
// Available is what can be handed to a new process without swapping:
// Linux's MemAvailable; on macOS free + inactive + purgeable +
// speculative pages.
type MemInfo struct {
	Total, Available uint64
}

// readMemInfo is the reader the manager uses unless a test injects one.
var readMemInfo = ReadMemInfo

// ReadMemInfo reads the machine's total and available memory. It works
// on Linux (/proc/meminfo) and macOS (sysctl and vm_stat).
func ReadMemInfo() (MemInfo, error) {
	switch runtime.GOOS {
	case "linux":
		b, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return MemInfo{}, err
		}
		return parseMeminfo(b)
	case "darwin":
		size, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
		if err != nil {
			return MemInfo{}, fmt.Errorf("sysctl hw.memsize: %w", err)
		}
		total, err := parseSysctlMemsize(size)
		if err != nil {
			return MemInfo{}, err
		}
		vm, err := exec.Command("vm_stat").Output()
		if err != nil {
			return MemInfo{}, fmt.Errorf("vm_stat: %w", err)
		}
		return parseVmStat(vm, total)
	default:
		return MemInfo{}, fmt.Errorf("reading memory is not supported on %s", runtime.GOOS)
	}
}

// parseMeminfo reads MemTotal and MemAvailable (both in kB) from
// /proc/meminfo. Both must be present: a missing MemAvailable must not
// read as "nothing free".
func parseMeminfo(b []byte) (MemInfo, error) {
	var mi MemInfo
	var haveTotal, haveAvail bool
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok || (key != "MemTotal" && key != "MemAvailable") {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return MemInfo{}, fmt.Errorf("meminfo %s: %w", key, err)
		}
		if key == "MemTotal" {
			mi.Total, haveTotal = kb<<10, true
		} else {
			mi.Available, haveAvail = kb<<10, true
		}
	}
	if !haveTotal || !haveAvail || mi.Total == 0 {
		return MemInfo{}, errors.New("meminfo: MemTotal or MemAvailable missing")
	}
	return mi, nil
}

func parseSysctlMemsize(b []byte) (uint64, error) {
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || n == 0 {
		return 0, fmt.Errorf("sysctl hw.memsize: unexpected %q", strings.TrimSpace(string(b)))
	}
	return n, nil
}

var vmStatPageSize = regexp.MustCompile(`page size of (\d+) bytes`)

// vmStatAvailable are the vm_stat page counts macOS can hand out
// without paging anything out.
var vmStatAvailable = map[string]bool{
	"Pages free":        true,
	"Pages inactive":    true,
	"Pages purgeable":   true,
	"Pages speculative": true,
}

// parseVmStat turns vm_stat output into available bytes; total comes
// from sysctl hw.memsize.
func parseVmStat(b []byte, total uint64) (MemInfo, error) {
	m := vmStatPageSize.FindSubmatch(b)
	if m == nil {
		return MemInfo{}, errors.New("vm_stat: no page size")
	}
	pageSize, err := strconv.ParseUint(string(m[1]), 10, 64)
	if err != nil || pageSize == 0 {
		return MemInfo{}, fmt.Errorf("vm_stat: bad page size %q", m[1])
	}
	var pages uint64
	found := 0
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok || !vmStatAvailable[strings.TrimSpace(key)] {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(rest), "."), 10, 64)
		if err != nil {
			return MemInfo{}, fmt.Errorf("vm_stat %s: %w", key, err)
		}
		pages += n
		found++
	}
	if found == 0 {
		return MemInfo{}, errors.New("vm_stat: no page counts")
	}
	avail := pages * pageSize
	if avail > total {
		avail = total
	}
	return MemInfo{Total: total, Available: avail}, nil
}
