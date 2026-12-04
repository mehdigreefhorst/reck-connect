// Package client is the connecting side of the holder protocol: it dials a
// holder socket, verifies who is listening, and wraps the frames in methods.
// The daemon will use it from phase 2 on; in phase 1 the tests use it.
package client

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/peercred"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// ErrNotOwner means the socket is served by a process of another uid (a
// squatted socket) or by a pid other than the one its hello claims.
var ErrNotOwner = errors.New("holder client: peer is not our holder")

// Conn is one connection to a holder. Writes are safe for concurrent use;
// Next must be called from a single goroutine.
type Conn struct {
	c     *net.UnixConn
	wmu   sync.Mutex
	Hello proto.Hello
}

// Dial connects to the holder at path, checks the peer's uid and pid, and
// reads its hello. It succeeds for any holder version, so a caller can still
// stop a holder whose major it doesn't speak; check Hello.Compatible()
// before using anything beyond Stop.
func Dial(path string, timeout time.Duration) (*Conn, error) {
	return dial(path, timeout, os.Getuid())
}

func dial(path string, timeout time.Duration, wantUID int) (*Conn, error) {
	d := net.Dialer{Timeout: timeout}
	nc, err := d.Dial("unix", path)
	if err != nil {
		return nil, fmt.Errorf("holder client: dial %s: %w", path, err)
	}
	uc := nc.(*net.UnixConn)
	cred, err := peercred.Get(uc)
	if err != nil {
		uc.Close()
		return nil, err
	}
	if cred.UID != wantUID {
		uc.Close()
		return nil, fmt.Errorf("%w: uid %d", ErrNotOwner, cred.UID)
	}
	_ = uc.SetReadDeadline(time.Now().Add(timeout))
	f, err := proto.ReadFrame(uc)
	_ = uc.SetReadDeadline(time.Time{})
	if err != nil {
		uc.Close()
		return nil, fmt.Errorf("holder client: read hello: %w", err)
	}
	if f.Kind != proto.KindHello {
		uc.Close()
		return nil, fmt.Errorf("holder client: first frame is %v, want hello", f.Kind)
	}
	h, err := proto.DecodeHello(f.Payload)
	if err != nil {
		uc.Close()
		return nil, err
	}
	if cred.PID != 0 && cred.PID != h.Pid {
		uc.Close()
		return nil, fmt.Errorf("%w: hello pid %d, socket peer pid %d", ErrNotOwner, h.Pid, cred.PID)
	}
	return &Conn{c: uc, Hello: h}, nil
}

func (c *Conn) send(kind proto.Kind, payload []byte) error {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	return proto.WriteFrame(c.c, kind, payload)
}

func (c *Conn) sendJSON(kind proto.Kind, v any) error {
	b, err := proto.EncodeJSON(v)
	if err != nil {
		return err
	}
	return c.send(kind, b)
}

// Stop asks the holder to end its child (SIGTERM, then SIGKILL after grace)
// and exit. Valid for every holder version.
func (c *Conn) Stop(grace time.Duration) error {
	return c.sendJSON(proto.KindStop, proto.Stop{GraceMs: int(grace / time.Millisecond)})
}

// Attach makes this connection the holder's attached client. The holder
// answers with one replay frame, then output (and exit) frames.
func (c *Conn) Attach() error {
	return c.sendJSON(proto.KindAttach, proto.Attach{ProtoMajor: proto.Major, ProtoMinor: proto.Minor})
}

// Input writes p to the child's pty.
func (c *Conn) Input(p []byte) error { return c.send(proto.KindInput, p) }

// Resize sets the pty size.
func (c *Conn) Resize(cols, rows int) error {
	return c.sendJSON(proto.KindResize, proto.Resize{Cols: cols, Rows: rows})
}

// Signal sends sig to the child's process group.
func (c *Conn) Signal(sig syscall.Signal) error {
	return c.sendJSON(proto.KindSignal, proto.Signal{Signal: int(sig)})
}

// SetMeta stores opaque bytes in the holder, returned in State.Meta.
func (c *Conn) SetMeta(meta []byte) error { return c.send(proto.KindSetMeta, meta) }

// RequestState asks for a state frame.
func (c *Conn) RequestState() error { return c.send(proto.KindStateRequest, nil) }

// Detach tells the holder this client is leaving, then closes.
func (c *Conn) Detach() error {
	err := c.send(proto.KindDetach, nil)
	cerr := c.c.Close()
	if err != nil {
		return err
	}
	return cerr
}

// SendRaw writes an arbitrary frame (tests, and forward-compat probes).
func (c *Conn) SendRaw(kind proto.Kind, payload []byte) error { return c.send(kind, payload) }

// Next returns the next frame from the holder.
func (c *Conn) Next() (proto.Frame, error) { return proto.ReadFrame(c.c) }

// SetReadDeadline bounds the next Next calls.
func (c *Conn) SetReadDeadline(t time.Time) error { return c.c.SetReadDeadline(t) }

// Close closes the connection without a detach frame (the holder treats it
// the same way).
func (c *Conn) Close() error { return c.c.Close() }
