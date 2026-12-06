package pty

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// What runs in a chat besides Claude, for the holder upgrade
// (holder_upgrade.go). A sleep ends every process in the chat's scope, so
// a chat is only upgraded when nothing but Claude and its helpers runs
// there. Linux only: it reads /proc and the cgroup filesystem.
//
// The rule, from the process trees of real chats on a station:
//
//   - every process in the holder's systemd scope counts (jobs that left
//     Claude's process tree stay in the scope, and a sleep stops the
//     scope); a holder without a scope counts its descendants;
//   - the holder and the chat's own process (Claude) are fine;
//   - anything else is a helper only if it descends from Claude, the
//     direct child of Claude it descends through is not a shell, and
//     every process on that path (itself included) has its stdin on a
//     pipe or socket: that is how Claude runs its MCP servers (and
//     language servers, and npx's sh -c in between). The Bash tool runs
//     commands, and their background jobs, through a shell with stdin on
//     /dev/null, and a wrapper between the holder and Claude has the
//     terminal there, so all of those count as jobs;
//   - everything else is a job: the chat is left alone.

// chatProc is one process of a chat as the upgrade sees it.
type chatProc struct {
	Pid, Ppid int
	Comm      string
	// Stdin is where fd 0 points ("/dev/null", "pipe:[n]", "socket:[n]",
	// "/dev/pts/3"); empty when it could not be read.
	Stdin string
}

// chatProcSnapshot is a chat's processes: Members are the pids that a
// sleep would end, Procs every process needed to walk their ancestry.
type chatProcSnapshot struct {
	Members []int
	Procs   map[int]chatProc
}

// shellComms are the process names of shells.
var shellComms = map[string]bool{
	"sh": true, "bash": true, "dash": true, "zsh": true, "fish": true, "ksh": true,
	"mksh": true, "ash": true, "csh": true, "tcsh": true, "busybox": true,
}

// stdioToParent reports whether stdin is a pipe or a socket, as for a
// stdio MCP server.
func stdioToParent(stdin string) bool {
	return strings.HasPrefix(stdin, "pipe:[") || strings.HasPrefix(stdin, "socket:[")
}

// chatJobs returns the members of s that are neither the holder, nor
// Claude, nor one of Claude's helpers (see the rule above). An empty
// result means nothing a sleep would end beyond the chat itself.
func chatJobs(s chatProcSnapshot, holderPid, claudePid int) []chatProc {
	var jobs []chatProc
	for _, pid := range s.Members {
		if pid == holderPid || pid == claudePid {
			continue
		}
		pr, ok := s.Procs[pid]
		if !ok {
			pr = chatProc{Pid: pid}
		}
		if !isClaudeHelper(s.Procs, pid, claudePid) {
			jobs = append(jobs, pr)
		}
	}
	return jobs
}

// isClaudeHelper walks pid's ancestry up to claudePid: every process on
// the way has its stdin on a pipe or socket, and the one right below
// Claude is not a shell.
func isClaudeHelper(procs map[int]chatProc, pid, claudePid int) bool {
	seen := map[int]bool{}
	cur := pid
	for depth := 0; depth < 64; depth++ {
		pr, ok := procs[cur]
		if !ok || seen[cur] || !stdioToParent(pr.Stdin) {
			return false
		}
		seen[cur] = true
		if pr.Ppid == claudePid {
			return !shellComms[pr.Comm]
		}
		if pr.Ppid <= 1 {
			return false
		}
		cur = pr.Ppid
	}
	return false
}

// procRoot is where /proc and the cgroup filesystem are; tests point it
// at a fake tree.
var (
	procRoot   = "/proc"
	cgroupRoot = "/sys/fs/cgroup"
)

// readChatProcs reads the processes of the chat whose holder is
// holderPid; scoped says the holder was started in a systemd scope (a
// sleep then stops the whole scope, so its members must be read). It
// fails when the holder is gone or anything needed can't be read, so a
// caller never takes "could not tell" for "nothing runs".
func readChatProcs(holderPid int, scoped bool) (chatProcSnapshot, error) {
	if holderPid <= 0 {
		return chatProcSnapshot{}, errors.New("holder pid unknown")
	}
	procs, err := readProcTable()
	if err != nil {
		return chatProcSnapshot{}, err
	}
	if _, ok := procs[holderPid]; !ok {
		return chatProcSnapshot{}, fmt.Errorf("holder %d is not running", holderPid)
	}
	members := map[int]bool{}
	if scope, ok := holderScopeCgroup(holderPid); ok {
		pids, err := readCgroupProcs(scope)
		if err != nil {
			return chatProcSnapshot{}, err
		}
		for _, p := range pids {
			members[p] = true
		}
	} else if scoped {
		return chatProcSnapshot{}, errors.New("the holder runs in a scope whose members can't be found")
	}
	for _, p := range descendantPids(procs, holderPid) {
		members[p] = true
	}
	out := chatProcSnapshot{Procs: procs}
	for p := range members {
		out.Members = append(out.Members, p)
		if pr, ok := procs[p]; ok && pr.Stdin == "" {
			pr.Stdin = readStdin(p)
			procs[p] = pr
		}
	}
	// Their ancestors need their stdin too (every step decides).
	for _, p := range out.Members {
		for cur, n := p, 0; n < 64; n++ {
			pr, ok := procs[cur]
			if !ok || pr.Ppid <= 1 {
				break
			}
			if pr.Stdin == "" {
				pr.Stdin = readStdin(cur)
				procs[cur] = pr
			}
			cur = pr.Ppid
		}
	}
	return out, nil
}

// readProcTable lists every process: pid, ppid and name.
func readProcTable() (map[int]chatProc, error) {
	ents, err := os.ReadDir(procRoot)
	if err != nil {
		return nil, err
	}
	procs := make(map[int]chatProc, len(ents))
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(procRoot, e.Name(), "stat"))
		if err != nil {
			continue // gone meanwhile
		}
		if pr, ok := parseProcStat(pid, b); ok {
			procs[pid] = pr
		}
	}
	if len(procs) == 0 {
		return nil, errors.New("no processes readable under " + procRoot)
	}
	return procs, nil
}

// parseProcStat reads "pid (comm) state ppid ..." from /proc/<pid>/stat.
// comm may contain spaces and parentheses, so it ends at the last ')'.
func parseProcStat(pid int, b []byte) (chatProc, bool) {
	open := bytes.IndexByte(b, '(')
	end := bytes.LastIndexByte(b, ')')
	if open < 0 || end < open {
		return chatProc{}, false
	}
	rest := strings.Fields(string(b[end+1:]))
	if len(rest) < 2 {
		return chatProc{}, false
	}
	ppid, err := strconv.Atoi(rest[1])
	if err != nil {
		return chatProc{}, false
	}
	return chatProc{Pid: pid, Ppid: ppid, Comm: string(b[open+1 : end])}, true
}

func readStdin(pid int) string {
	s, err := os.Readlink(filepath.Join(procRoot, strconv.Itoa(pid), "fd", "0"))
	if err != nil {
		return ""
	}
	return s
}

// holderScopeCgroup is the holder's cgroup v2 path when it runs in its own
// systemd scope (…/<unit>.scope); false otherwise (no scope: the holder
// shares the daemon's cgroup, whose members are not the chat's).
func holderScopeCgroup(holderPid int) (string, bool) {
	f, err := os.Open(filepath.Join(procRoot, strconv.Itoa(holderPid), "cgroup"))
	if err != nil {
		return "", false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "0::") {
			continue
		}
		path := strings.TrimPrefix(line, "0::")
		if strings.HasSuffix(path, ".scope") && filepath.IsAbs(path) && !strings.Contains(path, "..") {
			return path, true
		}
	}
	return "", false
}

func readCgroupProcs(cgroupPath string) ([]int, error) {
	b, err := os.ReadFile(filepath.Join(cgroupRoot, cgroupPath, "cgroup.procs"))
	if err != nil {
		return nil, fmt.Errorf("read scope members: %w", err)
	}
	var pids []int
	for _, f := range strings.Fields(string(b)) {
		if p, err := strconv.Atoi(f); err == nil {
			pids = append(pids, p)
		}
	}
	return pids, nil
}

// descendantPids is root and every process below it.
func descendantPids(procs map[int]chatProc, root int) []int {
	children := map[int][]int{}
	for _, p := range procs {
		children[p.Ppid] = append(children[p.Ppid], p.Pid)
	}
	out := []int{root}
	seen := map[int]bool{root: true}
	for i := 0; i < len(out); i++ {
		for _, c := range children[out[i]] {
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}
