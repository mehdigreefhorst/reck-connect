package holder

import (
	"errors"
	"io"
	"net"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"

	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/peercred"
	"github.com/rudie-verweij/reck-connect/daemon/internal/holder/proto"
)

// outQueue bounds the frames queued for one client. A client that falls this
// far behind is dropped; it can reattach and gets the ring as replay.
const outQueue = 1024

// conn is one client connection with its own writer goroutine, so the holder
// never blocks on a client's socket.
type conn struct {
	c        *net.UnixConn
	out      chan []byte // encoded frames; nil entry = close after flushing
	quit     chan struct{}
	flushed  chan struct{}
	quitOnce sync.Once
}

func newConn(c *net.UnixConn) *conn {
	cn := &conn{c: c, out: make(chan []byte, outQueue), quit: make(chan struct{}), flushed: make(chan struct{})}
	go cn.writeLoop()
	return cn
}

func (cn *conn) writeLoop() {
	defer close(cn.flushed)
	defer cn.c.Close()
	for {
		select {
		case b := <-cn.out:
			if b == nil {
				return
			}
			if _, err := cn.c.Write(b); err != nil {
				cn.kill()
				return
			}
		case <-cn.quit:
			return
		}
	}
}

func (cn *conn) kill() { cn.quitOnce.Do(func() { close(cn.quit) }) }

// send queues a frame without blocking; false means the queue is full.
func (cn *conn) send(kind proto.Kind, payload []byte) bool {
	var b frameBuf
	if err := proto.WriteFrame(&b, kind, payload); err != nil {
		return false
	}
	select {
	case cn.out <- b:
		return true
	default:
		return false
	}
}

func (cn *conn) sendJSON(kind proto.Kind, v any) bool {
	p, err := proto.EncodeJSON(v)
	if err != nil {
		return false
	}
	return cn.send(kind, p)
}

// closeWith queues a detached frame and closes after flushing; if the queue
// is full it closes at once.
func (cn *conn) closeWith(reason string) {
	if !cn.sendJSON(proto.KindDetached, proto.Detached{Reason: reason}) {
		cn.kill()
		return
	}
	select {
	case cn.out <- nil:
	default:
		cn.kill()
	}
}

func (cn *conn) waitFlushed(d time.Duration) {
	select {
	case <-cn.flushed:
	case <-time.After(d):
		cn.kill()
	}
}

// frameBuf collects one encoded frame (WriteFrame does a single Write).
type frameBuf []byte

func (b *frameBuf) Write(p []byte) (int, error) { *b = append((*b)[:0], p...); return len(p), nil }

// serve runs one client connection until it ends.
func (h *Holder) serve(c *net.UnixConn) {
	cred, err := peercred.Get(c)
	if err != nil || cred.UID != h.cfg.allowedUID {
		h.log.Printf("rejecting peer uid=%d pid=%d err=%v", cred.UID, cred.PID, err)
		c.Close()
		return
	}
	cn := newConn(c)
	h.mu.Lock()
	h.conns[cn] = struct{}{}
	cn.sendJSON(proto.KindHello, h.helloLocked())
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.conns, cn)
		if h.attached == cn {
			h.attached = nil
		}
		h.mu.Unlock()
		cn.kill()
	}()
	for {
		f, err := proto.ReadFrame(c)
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, net.ErrClosed) {
				h.log.Printf("client read: %v", err)
			}
			return
		}
		if !h.handle(cn, f) {
			return
		}
	}
}

// handle processes one frame; false ends the connection.
func (h *Holder) handle(cn *conn, f proto.Frame) bool {
	switch f.Kind {
	case proto.KindStop:
		var s proto.Stop
		_ = proto.DecodeJSON(f.Payload, &s)
		h.Stop(time.Duration(s.GraceMs) * time.Millisecond)
	case proto.KindAttach:
		h.attach(cn)
	case proto.KindStateRequest:
		h.mu.Lock()
		cn.sendJSON(proto.KindState, h.stateLocked())
		h.mu.Unlock()
	case proto.KindDetach:
		return false
	case proto.KindInput, proto.KindResize, proto.KindSignal, proto.KindSetMeta:
		h.mu.Lock()
		isAttached := h.attached == cn
		h.mu.Unlock()
		if !isAttached {
			cn.sendJSON(proto.KindError, errorf(f.Kind, "not attached"))
			return true
		}
		if e := h.control(f); e != nil {
			cn.sendJSON(proto.KindError, *e)
		}
	default:
		// Unknown or holder→client kinds: skip (forward compatibility).
		h.log.Printf("ignoring frame %v", f.Kind)
	}
	return true
}

func (h *Holder) attach(cn *conn) {
	h.mu.Lock()
	old := h.attached
	h.attached = cn
	cn.send(proto.KindReplay, h.ring.Snapshot())
	if h.exit != nil {
		cn.sendJSON(proto.KindExit, *h.exit)
	}
	if old != nil && old != cn {
		old.closeWith(proto.DetachReplaced)
	}
	h.mu.Unlock()
}

// control applies input, resize, signal or set-meta from the attached client.
func (h *Holder) control(f proto.Frame) *proto.Error {
	switch f.Kind {
	case proto.KindInput:
		if _, err := h.child.master.Write(f.Payload); err != nil {
			e := errorf(f.Kind, "write pty: %v", err)
			return &e
		}
	case proto.KindResize:
		var r proto.Resize
		if err := proto.DecodeJSON(f.Payload, &r); err != nil || r.Cols < 1 || r.Rows < 1 || r.Cols > 10000 || r.Rows > 10000 {
			e := errorf(f.Kind, "invalid size %dx%d (%v)", r.Cols, r.Rows, err)
			return &e
		}
		if err := pty.Setsize(h.child.master, &pty.Winsize{Cols: uint16(r.Cols), Rows: uint16(r.Rows)}); err != nil {
			e := errorf(f.Kind, "setsize: %v", err)
			return &e
		}
		h.mu.Lock()
		h.cols, h.rows = r.Cols, r.Rows
		h.mu.Unlock()
	case proto.KindSignal:
		var s proto.Signal
		if err := proto.DecodeJSON(f.Payload, &s); err != nil || s.Signal < 1 || s.Signal > 64 {
			e := errorf(f.Kind, "invalid signal %d (%v)", s.Signal, err)
			return &e
		}
		if err := h.child.signalGroup(syscall.Signal(s.Signal)); err != nil {
			e := errorf(f.Kind, "kill: %v", err)
			return &e
		}
	case proto.KindSetMeta:
		if len(f.Payload) > maxMetaLen {
			e := errorf(f.Kind, "meta too large (%d > %d)", len(f.Payload), maxMetaLen)
			return &e
		}
		h.mu.Lock()
		h.meta = append([]byte(nil), f.Payload...)
		h.mu.Unlock()
	}
	return nil
}
