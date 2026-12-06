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
// MCP servers on socket stdio, Bash tool commands on /dev/null.
func TestChatJobs(t *testing.T) {
	const holder, claude = 100, 101
	base := map[int]chatProc{
		holder: {Pid: holder, Ppid: 1, Comm: "reck-pane-holde"},
		claude: {Pid: claude, Ppid: holder, Comm: "claude", Stdin: "/dev/pts/4"},
	}
	with := func(extra ...chatProc) chatProcSnapshot {
		procs := map[int]chatProc{}
		for k, v := range base {
			procs[k] = v
		}
		members := []int{holder, claude}
		for _, e := range extra {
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
	// A cycle in the ppid chain ends the walk (as a job).
	loop := with(chatProc{Pid: 800, Ppid: 801, Comm: "a"}, chatProc{Pid: 801, Ppid: 800, Comm: "b"})
	if jobs := chatJobs(loop, holder, claude); len(jobs) != 2 {
		t.Fatalf("cycle: jobs = %+v", jobs)
	}
}

func TestParseProcStat(t *testing.T) {
	pr, ok := parseProcStat(42, []byte("42 (my (odd) name) S 7 42 42 0 -1 4194560 ..."))
	if !ok || pr.Ppid != 7 || pr.Comm != "my (odd) name" {
		t.Fatalf("parse = %+v %v", pr, ok)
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
	dir := filepath.Join(root, strconv.Itoa(pid))
	if err := os.MkdirAll(filepath.Join(dir, "fd"), 0o755); err != nil {
		t.Fatal(err)
	}
	stat := strconv.Itoa(pid) + " (" + comm + ") S " + strconv.Itoa(ppid) + " 1 1 0"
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
