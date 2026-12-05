package holder

import (
	"encoding/binary"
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

// finalWriteTimeout bounds the last write (the detached frame) to a client
// that may have stopped reading.
const finalWriteTimeout = 5 * time.Second

// drainTimeout bounds how long the holder keeps reading from a client after
// a write to it failed: long enough to take in frames it already sent (its
// last input), short enough that a hung peer that never closes is let go.
const drainTimeout = 5 * time.Second

// conn is one client connection. Frames are encoded into a pending buffer
// bounded in bytes; a writer goroutine sends everything pending in one write,
// so the holder never blocks on a client and many tiny pty reads don't count
// against the client. closeWith sets a final control frame that is always
// sent last, even when the pending buffer is full.
type conn struct {
	c     *net.UnixConn
	limit int

	mu      sync.Mutex
	pending []byte
	final   []byte
	closing bool

	wake     chan struct{}
	quit     chan struct{}
	flushed  chan struct{}
	quitOnce sync.Once
}

func newConn(c *net.UnixConn, limit int) *conn {
	cn := &conn{c: c, limit: limit, wake: make(chan struct{}, 1),
		quit: make(chan struct{}), flushed: make(chan struct{})}
	go cn.writeLoop()
	return cn
}

func (cn *conn) poke() {
	select {
	case cn.wake <- struct{}{}:
	default:
	}
}

func (cn *conn) writeLoop() {
	defer close(cn.flushed)
	for {
		select {
		case <-cn.wake:
		case <-cn.quit:
			return
		}
		cn.mu.Lock()
		buf, final, closing := cn.pending, cn.final, cn.closing
		cn.pending = nil
		cn.mu.Unlock()
		if len(buf) > 0 {
			if _, err := cn.c.Write(buf); err != nil {
				// The client went away (EPIPE) or stopped reading (write
				// deadline). Stop writing, but leave the socket open for a
				// short drain: frames it sent before leaving (its last input)
				// are still waiting to be read by serve, which closes it. The
				// read deadline ends serve even if the peer never closes.
				_ = cn.c.CloseWrite()
				_ = cn.c.SetReadDeadline(time.Now().Add(drainTimeout))
				return
			}
		}
		if closing {
			_ = cn.c.SetWriteDeadline(time.Now().Add(finalWriteTimeout))
			_, _ = cn.c.Write(final)
			// A deliberate drop (replaced, slow, stopping): end the reads too.
			_ = cn.c.Close()
			return
		}
	}
}

// kill drops the connection at once, unblocking any read or write on it.
func (cn *conn) kill() {
	cn.quitOnce.Do(func() {
		close(cn.quit)
		_ = cn.c.Close()
	})
}

// send queues a frame; false means the client is closing or too far behind.
func (cn *conn) send(kind proto.Kind, payload []byte) bool {
	if len(payload) > proto.MaxPayload {
		return false
	}
	cn.mu.Lock()
	if cn.closing || len(cn.pending)+proto.HeaderLen+len(payload) > cn.limit {
		cn.mu.Unlock()
		return false
	}
	cn.pending = appendFrame(cn.pending, kind, payload)
	cn.mu.Unlock()
	cn.poke()
	return true
}

func (cn *conn) sendJSON(kind proto.Kind, v any) bool {
	p, err := proto.EncodeJSON(v)
	if err != nil {
		return false
	}
	return cn.send(kind, p)
}

// closeWith ends the connection with detached{reason}, sent after the pending
// frames when flush is true, or instead of them when false (a slow client).
func (cn *conn) closeWith(reason string, flush bool) {
	p, _ := proto.EncodeJSON(proto.Detached{Reason: reason})
	cn.mu.Lock()
	if cn.closing {
		cn.mu.Unlock()
		return
	}
	cn.closing = true
	cn.final = appendFrame(nil, proto.KindDetached, p)
	if !flush {
		cn.pending = nil
	}
	cn.mu.Unlock()
	// A writer stuck on a client that stopped reading gives up after this.
	_ = cn.c.SetWriteDeadline(time.Now().Add(finalWriteTimeout))
	cn.poke()
}

func (cn *conn) waitFlushed(d time.Duration) {
	select {
	case <-cn.flushed:
	case <-time.After(d):
		cn.kill()
	}
}

func appendFrame(dst []byte, kind proto.Kind, payload []byte) []byte {
	var hdr [proto.HeaderLen]byte
	hdr[0] = byte(kind)
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	dst = append(dst, hdr[:]...)
	return append(dst, payload...)
}

// serve runs one client connection until it ends.
func (h *Holder) serve(c *net.UnixConn) {
	cred, err := peercred.Get(c)
	if err != nil || cred.UID != h.cfg.allowedUID {
		h.log.Printf("rejecting peer uid=%d pid=%d err=%v", cred.UID, cred.PID, err)
		c.Close()
		return
	}
	cn := newConn(c, h.cfg.pendingLimit)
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
	defer h.mu.Unlock()
	old := h.attached
	h.attached = cn
	if old != nil && old != cn {
		old.closeWith(proto.DetachReplaced, false)
	}
	ok := cn.send(proto.KindReplay, h.ring.Snapshot())
	if ok && h.exit != nil {
		ok = cn.sendJSON(proto.KindExit, *h.exit)
	}
	if !ok {
		h.dropSlowLocked(cn)
	}
}

// control applies input, resize, signal or set-meta from the attached client.
func (h *Holder) control(f proto.Frame) *proto.Error {
	switch f.Kind {
	case proto.KindInput:
		if err := h.queueInput(inputItem{data: f.Payload}); err != nil {
			e := errorf(f.Kind, "%v", err)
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
		// Queued behind earlier input, so "input then signal" keeps its order.
		if err := h.queueInput(inputItem{sig: syscall.Signal(s.Signal)}); err != nil {
			e := errorf(f.Kind, "%v", err)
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
