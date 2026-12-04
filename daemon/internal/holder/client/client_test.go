package client

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// fakeHolder serves one hello claiming pid, then holds the connection.
func fakeHolder(t *testing.T, pid int) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "hc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	path := filepath.Join(d, "p.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			b, _ := proto.EncodeJSON(proto.Hello{ProtoMajor: proto.Major, Pid: pid})
			_ = proto.WriteFrame(c, proto.KindHello, b)
			t.Cleanup(func() { c.Close() })
		}
	}()
	return path
}

func TestDial_acceptsOurHolder(t *testing.T) {
	c, err := Dial(fakeHolder(t, os.Getpid()), time.Second)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	c.Close()
}

func TestDial_rejectsPidMismatch(t *testing.T) {
	// A socket squatted by some other process that claims a holder's pid.
	_, err := Dial(fakeHolder(t, os.Getpid()+1), time.Second)
	if !errors.Is(err, ErrNotOwner) {
		t.Fatalf("err = %v, want ErrNotOwner", err)
	}
}

func TestDial_rejectsOtherUID(t *testing.T) {
	// Connecting as another uid needs root; instead expect a different uid,
	// so our own (real, kernel-reported) uid is the mismatch.
	_, err := dial(fakeHolder(t, os.Getpid()), time.Second, os.Getuid()+1)
	if !errors.Is(err, ErrNotOwner) {
		t.Fatalf("err = %v, want ErrNotOwner", err)
	}
}

func TestDial_rejectsNonHelloFirstFrame(t *testing.T) {
	d, _ := os.MkdirTemp("/tmp", "hc")
	defer os.RemoveAll(d)
	path := filepath.Join(d, "p.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			_ = proto.WriteFrame(c, proto.KindOutput, []byte("x"))
			time.Sleep(time.Second)
			c.Close()
		}
	}()
	if _, err := Dial(path, time.Second); err == nil {
		t.Fatal("Dial accepted a non-hello first frame")
	}
}
