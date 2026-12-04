package peercred

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

func TestGet_sameProcess(t *testing.T) {
	d, err := os.MkdirTemp("/tmp", "pc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(d)
	path := filepath.Join(d, "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	done := make(chan *net.UnixConn, 1)
	go func() {
		c, err := ln.AcceptUnix()
		if err != nil {
			done <- nil
			return
		}
		done <- c
	}()
	cli, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	srv := <-done
	if srv == nil {
		t.Fatal("accept failed")
	}
	defer srv.Close()

	for name, c := range map[string]*net.UnixConn{"server side": srv, "client side": cli} {
		cr, err := Get(c)
		if err != nil {
			t.Fatalf("%s: Get: %v", name, err)
		}
		if cr.UID != os.Getuid() {
			t.Errorf("%s: uid = %d, want %d", name, cr.UID, os.Getuid())
		}
		if cr.PID != os.Getpid() {
			t.Errorf("%s: pid = %d, want %d", name, cr.PID, os.Getpid())
		}
	}
}
