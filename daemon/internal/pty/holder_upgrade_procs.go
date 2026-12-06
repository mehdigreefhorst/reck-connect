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
//     pipe or socket and started within helperStartWindow of Claude: that
//     is how Claude runs its MCP servers (33-53 s after it on a station;
//     language servers, npx's sh -c in between). The Bash tool runs
//     commands, and their background jobs, through a shell with stdin on
//     /dev/null, and a wrapper between the holder and Claude has the
//     terminal there, so all of those count as jobs. What an MCP tool
//     starts (a dev server, a browser, a kernel) inherits a pipe or
//     socket too, but starts later: the start time makes it a job, and
//     so does a server started late (a /mcp reconnect), which then just
//     holds the chat back;
//   - a process of the chat outside its scope is a job: Claude Code can
//     move tools and MCP servers to cgroups of their own, and nothing
//     here can tell what they do;
//   - everything else is a job: the chat is left alone.

// chatProc is one process of a chat as the upgrade sees it.
type chatProc struct {
	Pid, Ppid int
	Comm      string
	// Stdin is where fd 0 points ("/dev/null", "pipe:[n]", "socket:[n]",
	// "/dev/pts/3"); empty when it could not be read.
	Stdin string
	// Start is when it started, in clock ticks since boot (field 22 of
	// /proc/<pid>/stat); 0 when unknown.
	Start uint64
}

// clockTicksPerSecond is USER_HZ, the unit of /proc start times: 100 on
// every Linux build this runs on.
const clockTicksPerSecond = 100

// helperStartWindow is how long after Claude a helper may have started.
const helperStartWindow = 90 * clockTicksPerSecond

// chatProcSnapshot is a chat's processes: Members are the pids that a
// sleep would end, Procs every process needed to walk their ancestry.
type chatProcSnapshot struct {
	Members []int
	Procs   map[int]chatProc
	// Outside are members that descend from the holder but run outside
	// its scope.
	Outside map[int]bool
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
	return chatJobsWithin(s, holderPid, claudePid, helperStartWindow)
}

// chatJobsWithin is chatJobs with the helper window ending window ticks
// after Claude started: earlier than helperStartWindow when this run's
// first prompt came sooner, since a tool that prompt ran could start a
// long-lived child on a pipe as early as that.
func chatJobsWithin(s chatProcSnapshot, holderPid, claudePid int, window uint64) []chatProc {
	if window > helperStartWindow {
		window = helperStartWindow
	}
	var jobs []chatProc
	for _, pid := range s.Members {
		if pid == holderPid || pid == claudePid {
			continue
		}
		pr, ok := s.Procs[pid]
		if !ok {
			pr = chatProc{Pid: pid}
		}
		if s.Outside[pid] || !isClaudeHelper(s.Procs, pid, claudePid, window) {
			jobs = append(jobs, pr)
		}
	}
	return jobs
}

// isClaudeHelper walks pid's ancestry up to claudePid: every process on
// the way has its stdin on a pipe or socket and started within
// helperStartWindow of Claude, and the one right below Claude is not a
// shell.
func isClaudeHelper(procs map[int]chatProc, pid, claudePid int, window uint64) bool {
	claude, ok := procs[claudePid]
	if !ok || claude.Start == 0 {
		return false
	}
	seen := map[int]bool{}
	cur := pid
	for depth := 0; depth < 64; depth++ {
		pr, ok := procs[cur]
		if !ok || seen[cur] || !stdioToParent(pr.Stdin) {
			return false
		}
		if pr.Start < claude.Start || pr.Start-claude.Start > window {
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

// /proc and the cgroup filesystem are read at procRoot and cgroupRoot
// (memory_scope.go), which tests point at a fake tree.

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
	inScope := map[int]bool{}
	hasScope := false
	if scope, ok := holderScopeCgroup(holderPid); ok {
		pids, err := readCgroupProcs(scope)
		if err != nil {
			return chatProcSnapshot{}, err
		}
		hasScope = true
		for _, p := range pids {
			members[p] = true
			inScope[p] = true
		}
	} else if scoped {
		return chatProcSnapshot{}, errors.New("the holder runs in a scope whose members can't be found")
	}
	out := chatProcSnapshot{Procs: procs}
	for _, p := range descendantPids(procs, holderPid) {
		members[p] = true
		if hasScope && !inScope[p] {
			if out.Outside == nil {
				out.Outside = map[int]bool{}
			}
			out.Outside[p] = true
		}
	}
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
	pr := chatProc{Pid: pid, Ppid: ppid, Comm: string(b[open+1 : end])}
	// rest[0] is field 3 (state), so field 22 (starttime) is rest[19].
	if len(rest) > 19 {
		if st, err := strconv.ParseUint(rest[19], 10, 64); err == nil {
			pr.Start = st
		}
	}
	return pr, true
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

// readCgroupProcs lists the processes of a cgroup and of every cgroup
// below it.
func readCgroupProcs(cgroupPath string) ([]int, error) {
	root := filepath.Join(cgroupRoot, cgroupPath)
	if _, err := os.Stat(filepath.Join(root, "cgroup.procs")); err != nil {
		return nil, fmt.Errorf("read scope members: %w", err)
	}
	var pids []int
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(filepath.Join(path, "cgroup.procs"))
		if err != nil {
			return err
		}
		for _, f := range strings.Fields(string(b)) {
			if p, err := strconv.Atoi(f); err == nil {
				pids = append(pids, p)
			}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("read scope members: %w", err)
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
