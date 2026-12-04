package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/client"
)

func waitSocket(t *testing.T, sock string, done <-chan error) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(sock); err == nil {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("holder exited early: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("socket never appeared")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func stopHolderAt(t *testing.T, sock string, done <-chan error) {
	t.Helper()
	if c, err := client.Dial(sock, 2*time.Second); err == nil {
		_ = c.Stop(0)
		c.Close()
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Error("holder did not stop")
	}
}

func tmpBase(t *testing.T) string {
	t.Helper()
	base, err := os.MkdirTemp("/tmp", "rhs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	return base
}

// Started from an ordinary process group, the holder makes its own session.
func TestBinary_startsOwnSession(t *testing.T) {
	base := tmpBase(t)
	sock := filepath.Join(base, "h", "p1.sock")
	cmd := exec.Command(holderBin, "--socket", sock, "--", "sh")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer stopHolderAt(t, sock, done)
	waitSocket(t, sock, done)
	sid, err := unix.Getsid(cmd.Process.Pid)
	if err != nil || sid != cmd.Process.Pid {
		t.Fatalf("holder sid = %d (%v), want its own pid %d", sid, err, cmd.Process.Pid)
	}
	fi, err := os.Lstat(filepath.Dir(sock))
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("--socket dir mode = %v (%v), want 0700", fi.Mode(), err)
	}
}

// Started like the launcher does (session leader on a pty), the holder drops
// that controlling terminal and survives its hang-up.
func TestBinary_dropsLauncherTTY(t *testing.T) {
	base := tmpBase(t)
	sock := filepath.Join(base, "h", "p1.sock")
	cmd := exec.Command(holderBin, "--socket", sock, "--", "sh")
	master, err := pty.Start(cmd)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer stopHolderAt(t, sock, done)
	waitSocket(t, sock, done)

	out, err := exec.Command("ps", "-o", "tty=", "-p", strconv(cmd.Process.Pid)).Output()
	if err != nil {
		t.Fatal(err)
	}
	if tty := strings.TrimSpace(string(out)); tty != "?" && tty != "??" {
		t.Fatalf("holder still has controlling tty %q", tty)
	}
	master.Close() // the launcher side goes away
	time.Sleep(300 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("holder died when the launcher's pty closed: %v", err)
	default:
	}
	c, err := client.Dial(sock, 2*time.Second)
	if err != nil {
		t.Fatalf("dial after hang-up: %v", err)
	}
	c.Close()
}

func strconv(n int) string { return fmt.Sprint(n) }

func TestBinary_refusesSymlinkLog(t *testing.T) {
	base := tmpBase(t)
	target := filepath.Join(base, "victim")
	if err := os.WriteFile(target, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "holder.log")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	err := exec.Command(holderBin, "--socket", filepath.Join(base, "h", "p.sock"), "--log", link, "--", "sh").Run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 1 {
		t.Fatalf("err = %v, want exit 1", err)
	}
	if b, _ := os.ReadFile(target); string(b) != "keep" {
		t.Fatalf("symlink target written: %q", b)
	}
}

func TestBinary_logIs0600(t *testing.T) {
	base := tmpBase(t)
	logf := filepath.Join(base, "holder.log")
	if err := os.WriteFile(logf, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(base, "h", "p.sock")
	cmd := exec.Command(holderBin, "--socket", sock, "--log", logf, "--", "sh")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	defer stopHolderAt(t, sock, done)
	waitSocket(t, sock, done)
	if fi, _ := os.Stat(logf); fi.Mode().Perm() != 0o600 {
		t.Fatalf("log mode = %v, want 0600", fi.Mode().Perm())
	}
}
