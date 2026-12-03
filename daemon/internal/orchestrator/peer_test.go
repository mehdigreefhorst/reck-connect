package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nhooyr.io/websocket"

	"github.com/rudie-verweij/reck-connect/proto"
)

type peerEnv struct {
	view  *View
	peers *Peers
	url   string
}

func newPeerEnv(t *testing.T) *peerEnv {
	t.Helper()
	v, err := NewView(filepath.Join(t.TempDir(), "view.json"))
	if err != nil {
		t.Fatal(err)
	}
	p := NewPeers(func() proto.OrchViewMessage {
		return proto.OrchViewMessage{Type: "view", Machine: "station", PaneID: "pane-1", Stoplight: proto.StoplightGreen, Placed: v.Placed(), Show: v.LastShow()}
	})
	v.OnChange(p.Broadcast)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		_ = p.Serve(r.Context(), conn)
	}))
	t.Cleanup(srv.Close)
	return &peerEnv{view: v, peers: p, url: strings.Replace(srv.URL, "http", "ws", 1)}
}

func (e *peerEnv) dial(t *testing.T) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, e.url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(websocket.StatusNormalClosure, "") })
	return c
}

func readMsg(t *testing.T, c *websocket.Conn, into any) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
}

func send(t *testing.T, c *websocket.Conn, v any) {
	t.Helper()
	data, _ := json.Marshal(v)
	if err := c.Write(context.Background(), websocket.MessageText, data); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func (e *peerEnv) hello(t *testing.T, machine string) *websocket.Conn {
	t.Helper()
	c := e.dial(t)
	var first proto.OrchViewMessage
	readMsg(t, c, &first)
	send(t, c, proto.OrchHello{Type: "hello", Machine: machine})
	waitFor(t, "hello "+machine, func() bool {
		for _, m := range e.peers.Machines() {
			if m == machine {
				return true
			}
		}
		return false
	})
	return c
}

func TestPeer_ReceivesViewOnConnectAndOnChange(t *testing.T) {
	e := newPeerEnv(t)
	e.view.Place("before")
	c := e.dial(t)
	var m proto.OrchViewMessage
	readMsg(t, c, &m)
	if m.Type != "view" || m.Machine != "station" || m.PaneID != "pane-1" || m.Stoplight != proto.StoplightGreen || len(m.Placed) != 1 || m.Show != nil {
		t.Fatalf("first message: %+v", m)
	}
	waitFor(t, "peer registered", func() bool { return e.peers.Count() == 1 })
	e.view.Place("chat-2")
	readMsg(t, c, &m)
	if len(m.Placed) != 2 || m.Placed[1] != "chat-2" {
		t.Fatalf("after Place: %+v", m)
	}
}

func TestPeer_ShowReachesEveryPeer(t *testing.T) {
	e := newPeerEnv(t)
	a, b := e.dial(t), e.dial(t)
	var m proto.OrchViewMessage
	readMsg(t, a, &m)
	readMsg(t, b, &m)
	waitFor(t, "two peers", func() bool { return e.peers.Count() == 2 })
	e.view.Show("chat-9")
	for _, c := range []*websocket.Conn{a, b} {
		readMsg(t, c, &m)
		if m.Show == nil || m.Show.ChatID != "chat-9" || m.Show.Seq != 1 {
			t.Fatalf("show: %+v", m)
		}
	}
}

func TestPeer_UnchangedSnapshotNotResent(t *testing.T) {
	e := newPeerEnv(t)
	c := e.dial(t)
	var m proto.OrchViewMessage
	readMsg(t, c, &m)
	waitFor(t, "peer", func() bool { return e.peers.Count() == 1 })
	e.peers.Broadcast()
	e.peers.Broadcast()
	e.view.Place("z")
	readMsg(t, c, &m)
	if len(m.Placed) != 1 {
		t.Fatalf("the next message must be the real change, got %+v", m)
	}
}

func TestPeer_CallRoundTrip(t *testing.T) {
	e := newPeerEnv(t)
	c := e.hello(t, "local:mbp")
	go func() {
		var req proto.OrchBridgeRequest
		readMsg(t, c, &req)
		if req.Type != "bridge_request" || req.Op != "chats.list" || string(req.Args) != `{"project_id":"p1"}` || req.ID == "" {
			t.Errorf("request: %+v", req)
		}
		send(t, c, proto.OrchBridgeResponse{Type: "bridge_response", ID: "someone-else", OK: true}) // ignored
		send(t, c, proto.OrchBridgeResponse{Type: "bridge_response", ID: req.ID, OK: true, Result: json.RawMessage(`{"n":7}`)})
	}()
	var out struct{ N int }
	if err := e.peers.Call(context.Background(), "local:mbp", "chats.list", map[string]string{"project_id": "p1"}, &out); err != nil {
		t.Fatal(err)
	}
	if out.N != 7 {
		t.Fatalf("result: %+v", out)
	}

	go func() {
		var req proto.OrchBridgeRequest
		readMsg(t, c, &req)
		send(t, c, proto.OrchBridgeResponse{Type: "bridge_response", ID: req.ID, OK: false, Error: "chat not found"})
	}()
	err := e.peers.Call(context.Background(), "local:mbp", "chats.read", nil, nil)
	if err == nil || err.Error() != "chat not found" || errors.Is(err, ErrPeerUnavailable) {
		t.Fatalf("a failed op must carry the peer's message, got %v", err)
	}
}

func TestPeer_CallUnknownMachine(t *testing.T) {
	e := newPeerEnv(t)
	e.hello(t, "local:mbp")
	start := time.Now()
	err := e.peers.Call(context.Background(), "local:other", "chats.list", nil, nil)
	if !errors.Is(err, ErrPeerUnavailable) || time.Since(start) > time.Second {
		t.Fatalf("want ErrPeerUnavailable at once, got %v after %v", err, time.Since(start))
	}
}

func TestPeer_CallTimesOutAndDisconnectFails(t *testing.T) {
	e := newPeerEnv(t)
	e.peers.CallTimeout = 50 * time.Millisecond
	c := e.hello(t, "local:mbp")
	go func() { // keep reading so the connection stays healthy, never answer
		for {
			if _, _, err := c.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	err := e.peers.Call(context.Background(), "local:mbp", "chats.list", nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want deadline exceeded, got %v", err)
	}

	e.peers.CallTimeout = 10 * time.Second
	done := make(chan error, 1)
	go func() { done <- e.peers.Call(context.Background(), "local:mbp", "chats.list", nil, nil) }()
	time.Sleep(50 * time.Millisecond)
	_ = c.Close(websocket.StatusNormalClosure, "")
	select {
	case err := <-done:
		if !errors.Is(err, ErrPeerUnavailable) {
			t.Fatalf("want ErrPeerUnavailable on disconnect, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a call in flight must fail as soon as the peer disconnects")
	}
	waitFor(t, "peer removed", func() bool { return len(e.peers.Machines()) == 0 })
}

func TestPeer_DroppedAfterMissedPing(t *testing.T) {
	e := newPeerEnv(t)
	e.peers.PingInterval = 40 * time.Millisecond
	e.hello(t, "local:mbp") // after hello the client never reads, so it never answers a ping
	done := make(chan error, 1)
	go func() { done <- e.peers.Call(context.Background(), "local:mbp", "chats.list", nil, nil) }()
	select {
	case err := <-done:
		if !errors.Is(err, ErrPeerUnavailable) {
			t.Fatalf("want ErrPeerUnavailable, got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("a silent peer must be dropped and its calls failed")
	}
	waitFor(t, "peer removed", func() bool { return e.peers.Count() == 0 })
}

func TestPeer_ReportsDelivered(t *testing.T) {
	e := newPeerEnv(t)
	got := make(chan []proto.ChatReport, 1)
	e.peers.OnReports(func(machine string, rs []proto.ChatReport) {
		if machine == "local:mbp" {
			got <- rs
		}
	})
	c := e.hello(t, "local:mbp")
	send(t, c, map[string]any{"type": "something-new"}) // unknown types are ignored
	send(t, c, proto.OrchReports{Type: "reports", Reports: []proto.ChatReport{{Seq: 3, ChatID: "local:mbp|p|s:1", Outcome: "finished"}}})
	select {
	case rs := <-got:
		if len(rs) != 1 || rs[0].Seq != 3 {
			t.Fatalf("reports: %+v", rs)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("reports never delivered")
	}
}
