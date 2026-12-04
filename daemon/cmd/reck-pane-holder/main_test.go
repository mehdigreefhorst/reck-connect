package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

var holderBin string

func TestMain(m *testing.M) {
	if path := os.Getenv("HOLDER_TEST_CLIENT"); path != "" {
		os.Exit(runTestClient(path))
	}
	dir, err := os.MkdirTemp("", "holderbin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	holderBin = filepath.Join(dir, "reck-pane-holder")
	build := exec.Command("go", "build", "-o", holderBin, ".")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build holder:", err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// runTestClient is a separate client process: it attaches, sends input,
// reports ATTACHED on stdout and waits to be killed.
func runTestClient(path string) int {
	c, err := client.Dial(path, 5*time.Second)
	if err != nil {
		fmt.Println("dial:", err)
		return 1
	}
	if err := c.Attach(); err != nil {
		return 1
	}
	_ = c.Input([]byte("echo $((2+3))w\n"))
	fmt.Println("ATTACHED")
	for {
		if _, err := c.Next(); err != nil {
			return 0
		}
	}
}

type runningHolder struct {
	cmd  *exec.Cmd
	sock string
	done chan error
}

func startBinary(t *testing.T, args ...string) *runningHolder {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "rhb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	dir := filepath.Join(base, "holders")
	logf := filepath.Join(base, "holder.log")
	argv := append([]string{"--dir", dir, "--id", "p1", "--log", logf, "--stop-grace", "300ms"}, args...)
	cmd := exec.Command(holderBin, argv...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	rh := &runningHolder{cmd: cmd, sock: filepath.Join(dir, "p1.sock"), done: make(chan error, 1)}
	go func() { rh.done <- cmd.Wait() }()
	t.Cleanup(func() {
		_ = cmd.Process.Signal(syscall.SIGTERM)
		select {
		case <-rh.done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			t.Error("holder ignored SIGTERM")
		}
		if t.Failed() {
			b, _ := os.ReadFile(logf)
			t.Logf("holder log:\n%s", b)
		}
	})
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(rh.sock); err == nil {
			return rh
		}
		if time.Now().After(deadline) {
			t.Fatal("holder socket never appeared")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (rh *runningHolder) alive() bool {
	select {
	case err := <-rh.done:
		rh.done <- err
		return false
	default:
		return true
	}
}

func dialAttach(t *testing.T, sock string) *client.Conn {
	t.Helper()
	c, err := client.Dial(sock, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.Attach(); err != nil {
		t.Fatal(err)
	}
	return c
}

func readUntil(t *testing.T, c *client.Conn, want string) string {
	t.Helper()
	var acc strings.Builder
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(acc.String(), want) {
		_ = c.SetReadDeadline(deadline)
		f, err := c.Next()
		if err != nil {
			t.Fatalf("waiting for %q: %v; got %q", want, err, acc.String())
		}
		if f.Kind == proto.KindReplay || f.Kind == proto.KindOutput {
			acc.Write(f.Payload)
		}
	}
	return acc.String()
}

func TestBinary_survivesClientProcessDeath(t *testing.T) {
	rh := startBinary(t, "--", "sh")
	cl := exec.Command(os.Args[0])
	cl.Env = append(os.Environ(), "HOLDER_TEST_CLIENT="+rh.sock)
	out, err := cl.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cl.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	if strings.TrimSpace(line) != "ATTACHED" {
		_ = cl.Process.Kill()
		_ = cl.Wait()
		t.Fatalf("client said %q", line)
	}
	_ = cl.Process.Kill() // the daemon dies hard
	_ = cl.Wait()

	time.Sleep(200 * time.Millisecond)
	if !rh.alive() {
		t.Fatal("holder exited when its client died")
	}
	c := dialAttach(t, rh.sock)
	// The replay holds what the dead client caused; the shell still answers.
	readUntil(t, c, "5w")
	_ = c.Input([]byte("echo $((3*3))k\n"))
	readUntil(t, c, "9k")

	if err := c.Stop(0); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-rh.done:
		if err != nil {
			t.Fatalf("holder exit: %v", err)
		}
		rh.done <- nil
	case <-time.After(10 * time.Second):
		t.Fatal("holder did not exit after stop")
	}
	if _, err := os.Lstat(rh.sock); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func TestBinary_ignoresSIGHUPAndStopsOnSIGTERM(t *testing.T) {
	rh := startBinary(t, "--", "sh")
	c := dialAttach(t, rh.sock)
	childPid := c.Hello.State.ChildPid
	_ = rh.cmd.Process.Signal(syscall.SIGHUP)
	time.Sleep(200 * time.Millisecond)
	if !rh.alive() {
		t.Fatal("holder died on SIGHUP")
	}
	_ = c.Input([]byte("echo $((1+6))h\n"))
	readUntil(t, c, "7h")

	_ = rh.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-rh.done:
		rh.done <- err
		if err != nil {
			t.Fatalf("holder exit after SIGTERM: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("holder did not exit on SIGTERM")
	}
	if syscall.Kill(childPid, 0) == nil {
		t.Fatalf("child %d survived holder SIGTERM", childPid)
	}
}

func TestBinary_exitCodeAndCwdAndSize(t *testing.T) {
	cwd := t.TempDir()
	rh := startBinary(t, "--cwd", cwd, "--cols", "91", "--rows", "17", "--",
		"sh", "-c", "pwd; stty size; read x; exit 42")
	c := dialAttach(t, rh.sock)
	got := readUntil(t, c, "17 91")
	real, _ := filepath.EvalSymlinks(cwd)
	if !strings.Contains(got, real) && !strings.Contains(got, cwd) {
		t.Fatalf("output %q lacks cwd %q", got, cwd)
	}
	_ = c.Input([]byte("\n"))
	deadline := time.Now().Add(10 * time.Second)
	for {
		_ = c.SetReadDeadline(deadline)
		f, err := c.Next()
		if err != nil {
			t.Fatal(err)
		}
		if f.Kind == proto.KindExit {
			var st proto.ExitStatus
			_ = proto.DecodeJSON(f.Payload, &st)
			if st.Code != 42 {
				t.Fatalf("exit = %+v, want 42", st)
			}
			return
		}
	}
}

func TestBinary_usageErrors(t *testing.T) {
	cases := [][]string{
		{"--id", "p1"},               // no command
		{"--id", "../x", "--", "sh"}, // bad id
		{"--", "sh"},                 // no id or socket
		{"--id", "p1", "--bogus", "--", "sh"},
	}
	for _, args := range cases {
		err := exec.Command(holderBin, args...).Run()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 2 {
			t.Errorf("%v: err = %v, want exit 2", args, err)
		}
	}
}

func TestBinary_version(t *testing.T) {
	out, err := exec.Command(holderBin, "--version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), fmt.Sprintf("protocol %d.%d", proto.Major, proto.Minor)) {
		t.Fatalf("version output %q", out)
	}
}
