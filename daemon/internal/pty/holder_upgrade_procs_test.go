package pty

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"testing"
)

// The trees below are the shapes seen on a station: holder → claude →
// MCP servers on socket stdio (started 33-53 s after claude), Bash tool
// commands on /dev/null. Start times are in clock ticks since boot.
func TestChatJobs(t *testing.T) {
	const holder, claude = 100, 101
	const claudeStart = 100000
	soon := uint64(claudeStart + 40*clockTicksPerSecond) // an MCP server's start
	late := uint64(claudeStart + 300*clockTicksPerSecond)
	base := map[int]chatProc{
		holder: {Pid: holder, Ppid: 1, Comm: "reck-pane-holde", Start: claudeStart - 10},
		claude: {Pid: claude, Ppid: holder, Comm: "claude", Stdin: "/dev/pts/4", Start: claudeStart},
	}
	with := func(extra ...chatProc) chatProcSnapshot {
		procs := map[int]chatProc{}
		for k, v := range base {
			procs[k] = v
		}
		members := []int{holder, claude}
		for _, e := range extra {
			if e.Start == 0 {
				e.Start = soon
			}
			procs[e.Pid] = e
			members = append(members, e.Pid)
		}
		return chatProcSnapshot{Members: members, Procs: procs}
	}
	mcp := chatProc{Pid: 200, Ppid: claude, Comm: "reck-stationd", Stdin: "socket:[26271]"}
	npx := chatProc{Pid: 210, Ppid: claude, Comm: "npm exec", Stdin: "pipe:[555]"}
	npxShell := chatProc{Pid: 211, Ppid: 210, Comm: "sh", Stdin: "pipe:[555]"}
	npxNode := chatProc{Pid: 212, Ppid: 211, Comm: "node", Stdin: "pipe:[555]"}
	bashTool := chatProc{Pid: 300, Ppid: claude, Comm: "bash", Stdin: "/dev/null"}
	bashChild := chatProc{Pid: 301, Ppid: 300, Comm: "timeout", Stdin: "/dev/null"}
	execd := chatProc{Pid: 302, Ppid: claude, Comm: "sleep", Stdin: "/dev/null"}
	orphan := chatProc{Pid: 400, Ppid: 1, Comm: "sleep", Stdin: "/dev/null"}
	shellMCP := chatProc{Pid: 500, Ppid: claude, Comm: "sh", Stdin: "pipe:[9]"}
	ttyChild := chatProc{Pid: 600, Ppid: claude, Comm: "vim", Stdin: "/dev/pts/4"}
	// A non-shell wrapper on a pipe, with a Bash-style shell on /dev/null
	// below it (a sandbox launcher, say).
	wrapper := chatProc{Pid: 700, Ppid: claude, Comm: "bwrap", Stdin: "pipe:[7]"}
	wrapped := chatProc{Pid: 701, Ppid: 700, Comm: "bash", Stdin: "/dev/null"}
	// An MCP server that started a long-lived process of its own.
	mcpJob := chatProc{Pid: 202, Ppid: 200, Comm: "node", Stdin: "/dev/null"}
	noStdin := chatProc{Pid: 203, Ppid: 200, Comm: "node"}
	// Review H1: what an MCP tool starts inherits a pipe or socket stdin
	// (Node's child_process 'pipe', Python's subprocess); it starts later
	// than the server, so its start time gives it away.
	mcpDevServer := chatProc{Pid: 204, Ppid: 200, Comm: "node", Stdin: "socket:[31]", Start: late}
	mcpBrowser := chatProc{Pid: 205, Ppid: 204, Comm: "chrome", Stdin: "pipe:[32]", Start: late}
	lateMCP := chatProc{Pid: 220, Ppid: claude, Comm: "node", Stdin: "pipe:[40]", Start: late} // /mcp reconnect, lazy LSP

	cases := []struct {
		name string
		snap chatProcSnapshot
		want []int
	}{
		{"claude alone", with(), nil},
		{"MCP server on socket stdio", with(mcp), nil},
		{"MCP server through npx and a shell", with(npx, npxShell, npxNode), nil},
		{"Bash tool command and its child", with(bashTool, bashChild), []int{300, 301}},
		{"exec'd single command", with(execd), []int{302}},
		{"job that left claude's tree, still in the scope", with(orphan), []int{400}},
		{"MCP server run through a shell counts as a job", with(shellMCP), []int{500}},
		{"child on the terminal (wrapper or interactive tool)", with(ttyChild), []int{600}},
		{"mixed", with(mcp, bashTool), []int{300}},
		{"shell on /dev/null below a non-shell wrapper", with(wrapper, wrapped), []int{701}},
		{"process an MCP server started off its stdio", with(mcp, mcpJob), []int{202}},
		{"unreadable stdin counts as a job", with(mcp, noStdin), []int{203}},
		{"process an MCP tool started later on a pipe", with(mcp, mcpDevServer, mcpBrowser), []int{204, 205}},
		{"helper started long after claude", with(lateMCP), []int{220}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []int
			for _, j := range chatJobs(tc.snap, holder, claude) {
				got = append(got, j.Pid)
			}
			sort.Ints(got)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("jobs = %v, want %v", got, tc.want)
			}
		})
	}

	// A member the process list doesn't know is a job: never assume.
	unknown := chatProcSnapshot{Members: []int{holder, claude, 777}, Procs: base}
	if jobs := chatJobs(unknown, holder, claude); len(jobs) != 1 || jobs[0].Pid != 777 {
		t.Fatalf("unknown member: jobs = %+v", jobs)
	}
	// Review N1: the window ends at this run's first prompt. A child an
	// MCP tool started after it (still within 90 s of Claude) is a job;
	// with the full window it would pass.
	firstPrompt := uint64(20 * clockTicksPerSecond)
	toolChild := chatProc{Pid: 230, Ppid: 200, Comm: "node", Stdin: "socket:[50]", Start: claudeStart + 30*clockTicksPerSecond}
	early := with(chatProc{Pid: 200, Ppid: claude, Comm: "reck-stationd", Stdin: "socket:[26271]", Start: claudeStart + 10*clockTicksPerSecond}, toolChild)
	if jobs := chatJobs(early, holder, claude); len(jobs) != 0 {
		t.Fatalf("full window: jobs = %+v, want none", jobs)
	}
	if jobs := chatJobsWithin(early, holder, claude, firstPrompt); len(jobs) != 1 || jobs[0].Pid != 230 {
		t.Fatalf("window to the first prompt: jobs = %+v, want the tool's child", jobs)
	}
	// Claude's start unknown: no helper can be told from a job.
	noStart := with(mcp)
	c := noStart.Procs[claude]
	c.Start = 0
	noStart.Procs[claude] = c
	if jobs := chatJobs(noStart, holder, claude); len(jobs) != 1 {
		t.Fatalf("claude's start unknown: jobs = %+v", jobs)
	}
	// Review M4: a process of the chat outside its scope (Claude Code can
	// move tools and MCP servers to cgroups of their own) is a job.
	outside := with(mcp)
	outside.Outside = map[int]bool{200: true}
	if jobs := chatJobs(outside, holder, claude); len(jobs) != 1 || jobs[0].Pid != 200 {
		t.Fatalf("outside the scope: jobs = %+v", jobs)
	}
	// A cycle in the ppid chain ends the walk (as a job).
	loop := with(chatProc{Pid: 800, Ppid: 801, Comm: "a"}, chatProc{Pid: 801, Ppid: 800, Comm: "b"})
	if jobs := chatJobs(loop, holder, claude); len(jobs) != 2 {
		t.Fatalf("cycle: jobs = %+v", jobs)
	}
}

func TestParseProcStat(t *testing.T) {
	line := "42 (my (odd) name) S 7 42 42 0 -1 4194560 1 0 0 0 5 3 0 0 20 0 1 0 987654 1000 200"
	pr, ok := parseProcStat(42, []byte(line))
	if !ok || pr.Ppid != 7 || pr.Comm != "my (odd) name" || pr.Start != 987654 {
		t.Fatalf("parse = %+v %v", pr, ok)
	}
	// Short line: no start time, still a process.
	if pr, ok := parseProcStat(42, []byte("42 (x) S 7 42")); !ok || pr.Start != 0 {
		t.Fatalf("short = %+v %v", pr, ok)
	}
	if _, ok := parseProcStat(1, []byte("garbage")); ok {
		t.Fatal("garbage parsed")
	}
}

func TestParseHolderVersionLine(t *testing.T) {
	v, err := parseHolderVersionLine("reck-pane-holder 0123456789ab (protocol 1.2)\n")
	if err != nil || v != "0123456789ab" {
		t.Fatalf("version = %q %v", v, err)
	}
	if _, err := parseHolderVersionLine("something else"); err == nil {
		t.Fatal("foreign output accepted")
	}
}

// fakeProc writes one process into a fake /proc.
func fakeProc(t *testing.T, root string, pid, ppid int, comm, stdin, cgroup string) {
	t.Helper()
	fakeProcAt(t, root, pid, ppid, comm, stdin, cgroup, 5000)
}

// fakeProcAt is fakeProc with a start time (clock ticks since boot).
func fakeProcAt(t *testing.T, root string, pid, ppid int, comm, stdin, cgroup string, start uint64) {
	t.Helper()
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	stat := strconv.Itoa(pid) + " (" + comm + ") S " + strconv.Itoa(ppid) +
		" 1 1 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 " + strconv.FormatUint(start, 10) + " 1000 200"
	if err := os.WriteFile(filepath.Join(dir, "stat"), []byte(stat), 0o644); err != nil {
		t.Fatal(err)
	}
	if stdin != "" {
		if err := os.Symlink(stdin, filepath.Join(dir, "fd", "0")); err != nil {
			t.Fatal(err)
		}
	}
	if cgroup != "" {
		if err := os.WriteFile(filepath.Join(dir, "cgroup"), []byte("0::"+cgroup+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func useFakeProc(t *testing.T) (proc, cg string) {
	t.Helper()
	dir := t.TempDir()
	proc, cg = filepath.Join(dir, "proc"), filepath.Join(dir, "cgroup")
	prevP, prevC := procRoot, cgroupRoot
	procRoot, cgroupRoot = proc, cg
	t.Cleanup(func() { procRoot, cgroupRoot = prevP, prevC })
	return proc, cg
}

// The scope's members count, even a job that left claude's tree; stdin is
// read for members and for the ancestors that decide.
func TestReadChatProcs_scopedHolder(t *testing.T) {
	proc, cg := useFakeProc(t)
	scope := "/user.slice/user@1000.service/app.slice/reck-pane-p_x.scope"
	fakeProc(t, proc, 1, 0, "systemd", "", "")
	fakeProc(t, proc, 100, 1, "reck-pane-holde", "/dev/null", scope)
	fakeProc(t, proc, 101, 100, "claude", "/dev/pts/3", scope)
	fakeProc(t, proc, 200, 101, "reck-stationd", "socket:[1]", scope)
	fakeProc(t, proc, 400, 1, "sleep", "/dev/null", scope)
	fakeProc(t, proc, 900, 1, "unrelated", "/dev/null", "/other.scope")
	if err := os.MkdirAll(filepath.Join(cg, scope), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cg, scope, "cgroup.procs"), []byte("100\n101\n200\n400\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap, err := readChatProcs(100, true)
	if err != nil {
		t.Fatal(err)
	}
	sort.Ints(snap.Members)
	if !reflect.DeepEqual(snap.Members, []int{100, 101, 200, 400}) {
		t.Fatalf("members = %v", snap.Members)
	}
	if got := snap.Procs[200].Stdin; got != "socket:[1]" {
		t.Fatalf("stdin of the MCP server = %q", got)
	}
	jobs := chatJobs(snap, 100, 101)
	if len(jobs) != 1 || jobs[0].Pid != 400 {
		t.Fatalf("jobs = %+v, want the orphaned sleep", jobs)
	}
}

// Without a scope, the holder's descendants are the chat.
func TestReadChatProcs_unscopedHolderUsesDescendants(t *testing.T) {
	proc, _ := useFakeProc(t)
	fakeProc(t, proc, 1, 0, "systemd", "", "")
	fakeProc(t, proc, 50, 1, "reck-stationd", "/dev/null", "/user.slice/reck-stationd.service")
	fakeProc(t, proc, 100, 50, "reck-pane-holde", "/dev/null", "/user.slice/reck-stationd.service")
	fakeProc(t, proc, 101, 100, "claude", "/dev/pts/3", "")
	fakeProc(t, proc, 300, 101, "bash", "/dev/null", "")
	fakeProc(t, proc, 60, 50, "other-chat", "/dev/null", "")
	snap, err := readChatProcs(100, false)
	if err != nil {
		t.Fatal(err)
	}
	sort.Ints(snap.Members)
	if !reflect.DeepEqual(snap.Members, []int{100, 101, 300}) {
		t.Fatalf("members = %v", snap.Members)
	}
	if jobs := chatJobs(snap, 100, 101); len(jobs) != 1 || jobs[0].Pid != 300 {
		t.Fatalf("jobs = %+v", jobs)
	}
}

func TestReadChatProcs_failsWhenItCannotTell(t *testing.T) {
	proc, _ := useFakeProc(t)
	if _, err := readChatProcs(100, false); err == nil {
		t.Fatal("no /proc: want an error")
	}
	fakeProc(t, proc, 1, 0, "systemd", "", "")
	if _, err := readChatProcs(100, false); err == nil {
		t.Fatal("holder not running: want an error")
	}
	if _, err := readChatProcs(0, false); err == nil {
		t.Fatal("pid 0: want an error")
	}
	// A scope whose member list can't be read.
	// Started in a scope, but its cgroup is not one (cgroup v1, or moved):
	// the scope's members can't be listed, so nothing is assumed.
	fakeProc(t, proc, 99, 1, "reck-pane-holde", "", "/user.slice/reck-stationd.service")
	if _, err := readChatProcs(99, true); err == nil {
		t.Fatal("scoped holder without a scope cgroup: want an error")
	}
	// A scope whose member list can't be read.
	fakeProc(t, proc, 100, 1, "reck-pane-holde", "", "/x/reck-pane-p.scope")
	if _, err := readChatProcs(100, true); err == nil {
		t.Fatal("unreadable scope: want an error")
	}
}

// Review M4: members of sub-cgroups of the scope count; a descendant of
// the holder outside the scope is marked as outside.
func TestReadChatProcs_subCgroupsAndOutside(t *testing.T) {
	proc, cg := useFakeProc(t)
	scope := "/user.slice/reck-chats.slice/reck-pane-p_x.scope"
	fakeProc(t, proc, 1, 0, "systemd", "", "")
	fakeProc(t, proc, 100, 1, "reck-pane-holde", "/dev/null", scope)
	fakeProc(t, proc, 101, 100, "claude", "/dev/pts/3", scope)
	fakeProc(t, proc, 200, 101, "node", "socket:[1]", scope+"/tools")
	fakeProc(t, proc, 210, 101, "node", "socket:[2]", "/user.slice/mcp.slice")
	for dir, procs := range map[string]string{scope: "100\n101\n", scope + "/tools": "200\n", scope + "/empty": ""} {
		if err := os.MkdirAll(filepath.Join(cg, dir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cg, dir, "cgroup.procs"), []byte(procs), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	snap, err := readChatProcs(100, true)
	if err != nil {
		t.Fatal(err)
	}
	sort.Ints(snap.Members)
	if !reflect.DeepEqual(snap.Members, []int{100, 101, 200, 210}) {
		t.Fatalf("members = %v", snap.Members)
	}
	if !snap.Outside[210] || snap.Outside[200] {
		t.Fatalf("outside = %v, want only 210", snap.Outside)
	}
	if jobs := chatJobs(snap, 100, 101); len(jobs) != 1 || jobs[0].Pid != 210 {
		t.Fatalf("jobs = %+v, want the MCP server outside the scope", jobs)
	}
}
