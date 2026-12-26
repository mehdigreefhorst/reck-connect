package channel

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

const secret = "s3cret"

// daemon is a stand-in for the daemon's channel routes.
type daemon struct {
	mu       sync.Mutex
	notices  chan proto.InboxNotice
	badSig   int
	requests []string
	// presented are the bodies the present route received.
	presented []proto.ArtifactPresentRequest
}

func (d *daemon) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(r.Method + "\n" + r.URL.Path + "\n" + string(body)))
		if r.Header.Get("X-Reck-Hook-Sig") != hex.EncodeToString(mac.Sum(nil)) || r.Header.Get("X-Reck-Hook-Nonce") == "" || r.Header.Get("X-Reck-Hook-Ts") == "" {
			d.mu.Lock()
			d.badSig++
			d.mu.Unlock()
			http.Error(w, "bad signature", 401)
			return
		}
		switch r.URL.Path {
		case "/panes/p1/inbox/wait":
			resp := proto.InboxWaitResponse{Notices: []proto.InboxNotice{}}
			select {
			case n := <-d.notices:
				resp.Notices = append(resp.Notices, n)
			case <-time.After(50 * time.Millisecond):
			case <-r.Context().Done():
			}
			_ = json.NewEncoder(w).Encode(resp)
		case "/panes/p1/inbox/read":
			_ = json.NewEncoder(w).Encode(proto.InboxReadResponse{Permission: "ask", Messages: []proto.InboxMessage{
				{ID: "inb-1", Inbox: "issues", From: "git-hub", Title: "Fix login", Body: "the body", URL: "http://x/1"},
				{ID: "inb-2", Inbox: "report", From: "web / fix", Title: "finished: tests pass", SenderChat: "station|web|s:x", Status: "finished"},
			}})
		case "/panes/p1/inbox/request":
			var req proto.InboxRequestRequest
			_ = json.Unmarshal(body, &req)
			d.mu.Lock()
			d.requests = append(d.requests, req.Text)
			d.mu.Unlock()
			_ = json.NewEncoder(w).Encode(proto.InboxRequestResponse{Delivered: true, Result: "delivered to Orchestrator"})
		case "/panes/p1/artifacts/present":
			var req proto.ArtifactPresentRequest
			_ = json.Unmarshal(body, &req)
			d.mu.Lock()
			d.presented = append(d.presented, req)
			d.mu.Unlock()
			if !strings.HasPrefix(req.URL, "https://claude.ai/artifact/") {
				http.Error(w, "url must be an artifact link", 400)
				return
			}
			_ = json.NewEncoder(w).Encode(proto.ArtifactsResponse{Artifacts: []proto.PaneArtifact{{URL: req.URL, Title: req.Title}}})
		case "/panes/p1/artifacts/dismiss":
			var req proto.ArtifactRef
			_ = json.Unmarshal(body, &req)
			_ = json.NewEncoder(w).Encode(proto.ArtifactsResponse{Artifacts: []proto.PaneArtifact{}, Removed: req.Artifact == "known"})
		default:
			http.NotFound(w, r)
		}
	})
}

// session runs the channel server against srv and returns a way to send
// it a line and to read what it writes.
func session(t *testing.T, env Env) (send func(string), next func() map[string]any) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = Run(ctx, inR, outW, env); close(done) }()
	t.Cleanup(func() { cancel(); _ = inW.Close(); <-done })
	sc := bufio.NewScanner(outR)
	lines := make(chan map[string]any, 16)
	go func() {
		for sc.Scan() {
			var m map[string]any
			if json.Unmarshal(sc.Bytes(), &m) == nil {
				lines <- m
			}
		}
	}()
	send = func(s string) { _, _ = inW.Write([]byte(s + "\n")) }
	next = func() map[string]any {
		select {
		case m := <-lines:
			return m
		case <-time.After(3 * time.Second):
			t.Fatal("the channel server wrote nothing")
			return nil
		}
	}
	return send, next
}

func initialize(send func(string), next func() map[string]any) map[string]any {
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"claude-code","version":"2.1.336"}}}`)
	m := next()
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return m
}

func TestChannel_DeclaresItselfAndPushesNotices(t *testing.T) {
	d := &daemon{notices: make(chan proto.InboxNotice, 1)}
	srv := httptest.NewServer(d.handler(t))
	defer srv.Close()
	send, next := session(t, Env{DaemonURL: srv.URL, PaneID: "p1", Secret: secret})
	init := initialize(send, next)
	res, _ := init["result"].(map[string]any)
	caps, _ := res["capabilities"].(map[string]any)
	exp, _ := caps["experimental"].(map[string]any)
	if _, ok := exp["claude/channel"]; !ok || res["protocolVersion"] != "2025-11-25" {
		t.Fatalf("initialize must declare claude/channel and echo the version: %v", init)
	}
	d.notices <- proto.InboxNotice{Content: "3 new: 3 in issues. Read them with read_inbox.", Meta: map[string]string{"count": "3"}}
	m := next()
	params, _ := m["params"].(map[string]any)
	meta, _ := params["meta"].(map[string]any)
	if m["method"] != "notifications/claude/channel" || !strings.HasPrefix(params["content"].(string), "3 new") || meta["count"] != "3" {
		t.Fatalf("a notice becomes a channel event: %v", m)
	}
	if d.badSig != 0 {
		t.Errorf("every request is signed: %d refused", d.badSig)
	}
}

func TestChannel_ReadInboxTool(t *testing.T) {
	d := &daemon{notices: make(chan proto.InboxNotice)}
	srv := httptest.NewServer(d.handler(t))
	defer srv.Close()
	send, next := session(t, Env{DaemonURL: srv.URL, PaneID: "p1", Secret: secret})
	initialize(send, next)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	list := next()
	if !strings.Contains(mustJSON(list), `"read_inbox"`) {
		t.Fatalf("tools/list offers read_inbox: %v", list)
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"read_inbox","arguments":{}}}`)
	got := mustJSON(next())
	for _, want := range []string{"inb-1", "issues from git-hub: Fix login", "the body", "report", "station|web|s:x", "finished", "ask the user before acting"} {
		if !strings.Contains(got, want) {
			t.Errorf("read_inbox result lacks %q: %s", want, got)
		}
	}
}

func TestChannel_TellOrchestratorTool(t *testing.T) {
	d := &daemon{notices: make(chan proto.InboxNotice)}
	srv := httptest.NewServer(d.handler(t))
	defer srv.Close()
	send, next := session(t, Env{DaemonURL: srv.URL, PaneID: "p1", Secret: secret})
	initialize(send, next)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if list := mustJSON(next()); !strings.Contains(list, `"tell_orchestrator"`) || !strings.Contains(list, `"read_inbox"`) {
		t.Fatalf("tools/list offers both tools: %s", list)
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"tell_orchestrator","arguments":{"text":"Please merge #12"}}}`)
	got := mustJSON(next())
	if !strings.Contains(got, "delivered to Orchestrator") || strings.Contains(got, `"isError":true`) {
		t.Fatalf("the daemon's answer comes back: %s", got)
	}
	d.mu.Lock()
	reqs, bad := d.requests, d.badSig
	d.mu.Unlock()
	if len(reqs) != 1 || reqs[0] != "Please merge #12" || bad != 0 {
		t.Fatalf("the text is posted, signed over its body: %v bad=%d", reqs, bad)
	}
	for i, args := range []string{`{"text":"  "}`, `{}`, `{"text":"` + strings.Repeat("x", MaxRequestRunes+1) + `"}`} {
		send(`{"jsonrpc":"2.0","id":` + string(rune('4'+i)) + `,"method":"tools/call","params":{"name":"tell_orchestrator","arguments":` + args + `}}`)
		if got := mustJSON(next()); !strings.Contains(got, `"isError":true`) {
			t.Errorf("%s must be an error: %s", args[:min(len(args), 20)], got)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.requests) != 1 {
		t.Errorf("a refused text is not posted: %v", d.requests)
	}
}

func TestChannel_OutsideAReckPaneOffersNothing(t *testing.T) {
	send, next := session(t, Env{})
	init := initialize(send, next)
	if init["result"] == nil {
		t.Fatalf("it still answers initialize: %v", init)
	}
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if got := mustJSON(next()); strings.Contains(got, "read_inbox") {
		t.Errorf("no tools outside a Reck pane: %s", got)
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"nope"}`)
	if got := mustJSON(next()); !strings.Contains(got, "-32601") {
		t.Errorf("an unknown method is an error: %s", got)
	}
}

func TestChannel_ArtifactTools(t *testing.T) {
	d := &daemon{notices: make(chan proto.InboxNotice)}
	srv := httptest.NewServer(d.handler(t))
	defer srv.Close()
	send, next := session(t, Env{DaemonURL: srv.URL, PaneID: "p1", Secret: secret})
	initialize(send, next)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if list := mustJSON(next()); !strings.Contains(list, `"present_artifact"`) || !strings.Contains(list, `"dismiss_artifact"`) || !strings.Contains(list, `"read_inbox"`) {
		t.Fatalf("tools/list offers the artifact tools next to read_inbox: %s", list)
	}
	call := func(id int, name, args string) string {
		send(`{"jsonrpc":"2.0","id":` + mustJSON(id) + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`)
		return mustJSON(next())
	}
	got := call(3, "present_artifact", `{"url":"https://claude.ai/artifact/E31UVbqKBfY1","title":"Decision page"}`)
	if !strings.Contains(got, "Pinned") || !strings.Contains(got, "Decision page") || strings.Contains(got, `"isError":true`) {
		t.Errorf("present: %s", got)
	}
	d.mu.Lock()
	if len(d.presented) != 1 || d.presented[0].Title != "Decision page" {
		t.Errorf("the daemon got: %+v", d.presented)
	}
	d.mu.Unlock()
	if got := call(4, "present_artifact", `{"url":"https://evil.example/x"}`); !strings.Contains(got, `"isError":true`) || !strings.Contains(got, "artifact link") {
		t.Errorf("a refused link is an error with the daemon's reason: %s", got)
	}
	if got := call(5, "present_artifact", `{}`); !strings.Contains(got, `"isError":true`) || !strings.Contains(got, "url is required") {
		t.Errorf("a missing url: %s", got)
	}
	if got := call(6, "dismiss_artifact", `{"artifact":"known"}`); !strings.Contains(got, "Taken off") || !strings.Contains(got, "now empty") {
		t.Errorf("dismiss: %s", got)
	}
	if got := call(7, "dismiss_artifact", `{"artifact":"other"}`); !strings.Contains(got, "was not on this chat's strip") {
		t.Errorf("dismissing an unknown one: %s", got)
	}
	if got := call(8, "dismiss_artifact", `{}`); !strings.Contains(got, `"isError":true`) {
		t.Errorf("a missing artifact: %s", got)
	}
	if got := call(9, "nope", `{}`); !strings.Contains(got, "-32602") {
		t.Errorf("an unknown tool: %s", got)
	}
	if d.badSig != 0 {
		t.Errorf("every request is signed over its body: %d refused", d.badSig)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestFormatRead_ARequestAsks(t *testing.T) {
	got := formatRead(proto.InboxReadResponse{Permission: "act", Messages: []proto.InboxMessage{
		{ID: "inb-9", Inbox: "request", From: "web / fix", Title: "request: merge #12", Body: "merge #12", SenderChat: "station|web|s:x", Status: "request"},
	}})
	for _, want := range []string{"inb-9 · request from web / fix", "chat: station|web|s:x", askLine} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q: %s", want, got)
		}
	}
}

// #363: a note is the orchestrator's: no permission line, labelled a note.
func TestFormatRead_ANoteNeedsNoLine(t *testing.T) {
	got := formatRead(proto.InboxReadResponse{Permission: "ask", Messages: []proto.InboxMessage{
		{ID: "inb-9", Inbox: "note", From: "Orchestrator", Title: "a note, no action needed", Body: "fyi"}}})
	if strings.Contains(got, "from outside") || !strings.Contains(got, "inb-9 · note from Orchestrator") {
		t.Fatalf("read_inbox for a note:\n%s", got)
	}
}
