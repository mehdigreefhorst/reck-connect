package pty

import (
	"bufio"
	"bytes"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Per-scope memory (phase 7, after T3 Code). A chat on a pane holder runs
// in its own systemd scope (reck-pane-<id>.scope, under reck-chats.slice
// for holders started since phase 7), so the kernel already counts the
// memory of the holder, the chat and every job it started, including
// those that left the chat's process tree. memory_sleep reads that instead
// of summing RSS over the process tree when it can.
//
// The figure is the scope's working set: memory.current minus the
// inactive file cache (what the kubelet calls working set). memory.current
// alone counts every file the chat ever read, which the kernel drops
// first under pressure and RSS never included.

// procRoot and cgroupRoot are replaced in tests.
var (
	procRoot   = "/proc"
	cgroupRoot = "/sys/fs/cgroup"
)

// scopeMemory is the working set of the systemd scope pid runs in, if
// that is pane paneID's own scope (cgroup v2, Linux). ok is false
// otherwise: a pane not on a holder, a holder without a scope (it would
// be the daemon's own cgroup), or no cgroup v2; the caller then sums RSS.
func scopeMemory(pid int, paneID string) (uint64, bool) {
	if runtime.GOOS != "linux" || pid <= 0 || paneID == "" {
		return 0, false
	}
	b, err := os.ReadFile(filepath.Join(procRoot, strconv.Itoa(pid), "cgroup"))
	if err != nil {
		return 0, false
	}
	rel, ok := scopeCgroupPath(b, paneID)
	if !ok {
		return 0, false
	}
	dir := filepath.Join(cgroupRoot, filepath.FromSlash(rel))
	cur, ok := readCgroupUint(filepath.Join(dir, "memory.current"))
	if !ok {
		return 0, false
	}
	stat, err := os.ReadFile(filepath.Join(dir, "memory.stat"))
	if err != nil {
		return cur, true
	}
	if inactive, ok := memStatField(stat, "inactive_file"); ok && inactive < cur {
		return cur - inactive, true
	}
	return cur, true
}

// scopeCgroupPath finds the cgroup v2 path in a /proc/<pid>/cgroup file and
// accepts it only when its last element is pane paneID's scope.
func scopeCgroupPath(cgroupFile []byte, paneID string) (string, bool) {
	sc := bufio.NewScanner(bytes.NewReader(cgroupFile))
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "0::/") {
			continue
		}
		p := line[len("0::"):]
		if path.Clean(p) != p || strings.Contains(p, "..") {
			return "", false
		}
		if !isPaneScope(path.Base(p), paneID) {
			return "", false
		}
		return p, true
	}
	return "", false
}

func readCgroupUint(file string) (uint64, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n, err == nil
}

// memStatField reads one "name value" line of a memory.stat file.
func memStatField(stat []byte, name string) (uint64, bool) {
	sc := bufio.NewScanner(bytes.NewReader(stat))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && f[0] == name {
			n, err := strconv.ParseUint(f[1], 10, 64)
			return n, err == nil
		}
	}
	return 0, false
}

// isPaneScope reports whether unit is <prefix><paneID>.scope, and not the
// scope of another pane whose id merely ends in paneID (ids are made of
// [A-Za-z0-9_-]; a prefix ends in a character that cannot continue one,
// as reck-pane- does, or is empty).
func isPaneScope(unit, paneID string) bool {
	rest, ok := strings.CutSuffix(unit, paneID+".scope")
	if !ok {
		return false
	}
	return rest == "" || strings.HasSuffix(rest, "-") || strings.HasSuffix(rest, ".")
}
