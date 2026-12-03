package pty

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
)

// MemInfo is the machine's memory as the sleep rule sees it, in bytes.
// Available is what can be handed to new processes: Linux's
// MemAvailable; on macOS kern.memorystatus_level (the percentage of
// memory available that the kernel's own pressure logic works from)
// times the total.
type MemInfo struct {
	Total, Available uint64
}

// readMemInfo is the reader the manager uses unless a test injects one.
var readMemInfo = ReadMemInfo

// darwinMemsize caches hw.memsize: it does not change while running.
var darwinMemsize struct {
	once  sync.Once
	total uint64
	err   error
}

// ReadMemInfo reads the machine's total and available memory. It works
// on Linux (/proc/meminfo) and macOS (sysctl).
func ReadMemInfo() (MemInfo, error) {
	switch runtime.GOOS {
	case "linux":
		b, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return MemInfo{}, err
		}
		return parseMeminfo(b)
	case "darwin":
		darwinMemsize.once.Do(func() {
			out, err := exec.Command("sysctl", "-n", "hw.memsize").Output()
			if err != nil {
				darwinMemsize.err = fmt.Errorf("sysctl hw.memsize: %w", err)
				return
			}
			darwinMemsize.total, darwinMemsize.err = parseSysctlMemsize(out)
		})
		if darwinMemsize.err != nil {
			return MemInfo{}, darwinMemsize.err
		}
		out, err := exec.Command("sysctl", "-n", "kern.memorystatus_level").Output()
		if err != nil {
			return MemInfo{}, fmt.Errorf("sysctl kern.memorystatus_level: %w", err)
		}
		level, err := parseMemorystatusLevel(out)
		if err != nil {
			return MemInfo{}, err
		}
		return memInfoFromLevel(darwinMemsize.total, level), nil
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

// parseMemorystatusLevel reads `sysctl -n kern.memorystatus_level`: a
// percentage, 0 to 100.
func parseMemorystatusLevel(b []byte) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || n < 0 || n > 100 {
		return 0, fmt.Errorf("sysctl kern.memorystatus_level: unexpected %q", strings.TrimSpace(string(b)))
	}
	return n, nil
}

func memInfoFromLevel(total uint64, level int) MemInfo {
	return MemInfo{Total: total, Available: total / 100 * uint64(level)}
}
