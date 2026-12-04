package orchestrator

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/proto"
)

// ErrPeerUnavailable means no connected satellite can reach the machine,
// or the one that could went away mid-call.
var ErrPeerUnavailable = errors.New("machine not connected")

const (
	// BridgeTimeout bounds one operation run through a satellite.
	BridgeTimeout = 15 * time.Second
	// peerPingInterval is how often a satellite must prove it is alive.
	peerPingInterval = 10 * time.Second
	// peerReadLimit bounds one message from a satellite; bridge results
	// carry chat lists and transcript excerpts.
	peerReadLimit = 4 << 20
	peerSendQueue = 64
)

type peer struct {
	conn    *websocket.Conn
	send    chan []byte
	done    chan struct{} // closed when the peer is gone
	machine string        // guarded by Peers.mu
	pending map[string]chan proto.OrchBridgeResponse
	last    []byte // last view message queued, guarded by Peers.mu
}

// Peers are the satellites connected to this daemon's orchestrator
// channel. Through them the daemon pushes the view and reaches the other
// machine's daemon.
type Peers struct {
	snapshot func() proto.OrchViewMessage

	// PingInterval and CallTimeout are fixed in production; tests shorten them.
	PingInterval time.Duration
	CallTimeout  time.Duration

	mu        sync.Mutex
	peers     []*peer  // connection order
	known     []string // every machine id announced since the daemon started
	onReports []func(machine string, reports []proto.ChatReport)
	// senders: which orchestrator last sent into each chat over the
	// bridge, for reports from daemons that do not say.
	senders map[string]string
}

// maxSenders bounds senders; past it the oldest knowledge is dropped.
const maxSenders = 4096

// noteSender records that orchestrator orch sent into chatID over the
// bridge.
func (p *Peers) noteSender(chatID, orch string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.senders == nil || len(p.senders) >= maxSenders {
		p.senders = map[string]string{}
	}
	p.senders[chatID] = orch
}

// lastSender is the orchestrator that last sent into chatID over the
// bridge.
func (p *Peers) lastSender(chatID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	orch, ok := p.senders[chatID]
	return orch, ok
}

// NewPeers builds the registry. snapshot returns the current view message.
func NewPeers(snapshot func() proto.OrchViewMessage) *Peers {
	return &Peers{snapshot: snapshot, PingInterval: peerPingInterval, CallTimeout: BridgeTimeout}
}

// Count is the number of connected satellites.
func (p *Peers) Count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.peers)
}

// Machines lists the machine ids reachable through connected satellites.
func (p *Peers) Machines() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, pr := range p.peers {
		if pr.machine != "" && !contains(out, pr.machine) {
			out = append(out, pr.machine)
		}
	}
	return out
}

// Known lists every machine id a satellite has announced since the daemon
// started, connected now or not.
func (p *Peers) Known() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, len(p.known))
	copy(out, p.known)
	return out
}

// OnReports registers a consumer of reports relayed by satellites.
func (p *Peers) OnReports(cb func(machine string, reports []proto.ChatReport)) {
	p.mu.Lock()
	p.onReports = append(p.onReports, cb)
	p.mu.Unlock()
}

// queue hands a message to the peer's writer. A peer whose queue is full
// is not keeping up and is dropped.
func (pr *peer) queue(data []byte) {
	select {
	case pr.send <- data:
	case <-pr.done:
	default:
		_ = pr.conn.CloseNow()
	}
}

// Broadcast sends the current view to every satellite that has not
// already been sent exactly that.
func (p *Peers) Broadcast() {
	data, err := json.Marshal(p.snapshot())
	if err != nil {
		return
	}
	p.mu.Lock()
	var targets []*peer
	for _, pr := range p.peers {
		if !bytes.Equal(pr.last, data) {
			pr.last = data
			targets = append(targets, pr)
		}
	}
	p.mu.Unlock()
	for _, pr := range targets {
		pr.queue(data)
	}
}

// Serve runs one satellite connection until it ends. It sends the view,
// then relays view changes, pings, and handles what the satellite sends.
func (p *Peers) Serve(ctx context.Context, conn *websocket.Conn) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	conn.SetReadLimit(peerReadLimit)
	pr := &peer{
		conn:    conn,
		send:    make(chan []byte, peerSendQueue),
		done:    make(chan struct{}),
		pending: map[string]chan proto.OrchBridgeResponse{},
	}
	first, err := json.Marshal(p.snapshot())
	if err != nil {
		return err
	}
	pr.last = first
	pr.send <- first
	p.mu.Lock()
	p.peers = append(p.peers, pr)
	p.mu.Unlock()

	defer func() {
		p.mu.Lock()
		for i, x := range p.peers {
			if x == pr {
				p.peers = append(p.peers[:i:i], p.peers[i+1:]...)
				break
			}
		}
		p.mu.Unlock()
		close(pr.done) // fails calls in flight
		// CloseNow: a graceful close waits seconds for a peer that is,
		// by the time we get here, usually gone.
		_ = conn.CloseNow()
	}()

	go func() { // the one writer, and the pinger
		tick := time.NewTicker(p.PingInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case data := <-pr.send:
				wctx, wcancel := context.WithTimeout(ctx, p.PingInterval)
				err := conn.Write(wctx, websocket.MessageText, data)
				wcancel()
				if err != nil {
					cancel()
					return
				}
			case <-tick.C:
				pctx, pcancel := context.WithTimeout(ctx, p.PingInterval)
				err := conn.Ping(pctx)
				pcancel()
				if err != nil {
					cancel() // a satellite that cannot answer a ping is gone
					return
				}
			}
		}
	}()

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return err
		}
		p.handle(pr, data)
	}
}

func (p *Peers) handle(pr *peer, data []byte) {
	var head struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(data, &head) != nil {
		return
	}
	switch head.Type {
	case "hello":
		var m proto.OrchHello
		if json.Unmarshal(data, &m) == nil {
			p.mu.Lock()
			pr.machine = m.Machine
			if m.Machine != "" && !contains(p.known, m.Machine) {
				p.known = append(p.known, m.Machine)
			}
			p.mu.Unlock()
		}
	case "bridge_response":
		var m proto.OrchBridgeResponse
		if json.Unmarshal(data, &m) != nil {
			return
		}
		p.mu.Lock()
		ch := pr.pending[m.ID]
		delete(pr.pending, m.ID)
		p.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	case "reports":
		var m proto.OrchReports
		if json.Unmarshal(data, &m) != nil || len(m.Reports) == 0 {
			return
		}
		p.mu.Lock()
		machine := pr.machine
		cbs := make([]func(string, []proto.ChatReport), len(p.onReports))
		copy(cbs, p.onReports)
		p.mu.Unlock()
		for _, cb := range cbs {
			cb(machine, m.Reports)
		}
	}
}

// Call runs one operation on machine's daemon through the satellite that
// announced it, and decodes the result into out (which may be nil).
func (p *Peers) Call(ctx context.Context, machine, op string, args any, out any) error {
	var rawArgs json.RawMessage
	if args != nil {
		b, err := json.Marshal(args)
		if err != nil {
			return err
		}
		rawArgs = b
	}
	var idBytes [12]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return err
	}
	id := hex.EncodeToString(idBytes[:])
	ch := make(chan proto.OrchBridgeResponse, 1)

	p.mu.Lock()
	var pr *peer
	for i := len(p.peers) - 1; i >= 0; i-- { // the most recent connection wins
		if machine != "" && p.peers[i].machine == machine {
			pr = p.peers[i]
			break
		}
	}
	if pr == nil {
		p.mu.Unlock()
		return ErrPeerUnavailable
	}
	pr.pending[id] = ch
	timeout := p.CallTimeout
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(pr.pending, id)
		p.mu.Unlock()
	}()

	req, err := json.Marshal(proto.OrchBridgeRequest{Type: "bridge_request", ID: id, Op: op, Args: rawArgs})
	if err != nil {
		return err
	}
	pr.queue(req)

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	select {
	case resp := <-ch:
		if !resp.OK {
			if resp.Error == "" {
				resp.Error = "the other machine refused the request"
			}
			return errors.New(resp.Error)
		}
		if out != nil && len(resp.Result) > 0 {
			return json.Unmarshal(resp.Result, out)
		}
		return nil
	case <-pr.done:
		return ErrPeerUnavailable
	case <-ctx.Done():
		return ctx.Err()
	}
}
