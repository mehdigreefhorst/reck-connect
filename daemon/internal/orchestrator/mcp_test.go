package orchestrator

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

const testOrchToken = "orch-token-0123456789abcdef0123456789abcdef"

func rpc(t *testing.T, url, token, method string, params any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, _ := http.NewRequest("POST", url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if resp.StatusCode == 200 {
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("%s: responses must be plain JSON, not a stream (got %q): %s", method, ct, raw)
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s: %v: %s", method, err, raw)
		}
	}
	return resp.StatusCode, out
}

func newMCP(t *testing.T) (*toolEnv, string) {
	t.Helper()
	e := newToolEnv(t)
	srv := httptest.NewServer(NewMCPHandler(e.tools, func() string { return testOrchToken }))
	t.Cleanup(srv.Close)
	return e, srv.URL
}

var initParams = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "0"}}

func TestMCP_AuthAndToolList(t *testing.T) {
	_, url := newMCP(t)
	for name, tok := range map[string]string{"no token": "", "wrong token": "nope", "prefix of the token": testOrchToken[:20]} {
		if code, _ := rpc(t, url, tok, "tools/list", map[string]any{}); code != 401 {
			t.Errorf("%s: want 401, got %d", name, code)
		}
	}
	code, init := rpc(t, url, testOrchToken, "initialize", initParams)
	if code != 200 {
		t.Fatalf("initialize: %d %v", code, init)
	}
	if info, _ := init["result"].(map[string]any)["serverInfo"].(map[string]any); info["name"] != "reck" {
		t.Fatalf("server name must be reck: %v", init)
	}
	code, list := rpc(t, url, testOrchToken, "tools/list", map[string]any{})
	if code != 200 {
		t.Fatalf("tools/list: %d", code)
	}
	var names []string
	for _, tool := range list["result"].(map[string]any)["tools"].([]any) {
		m := tool.(map[string]any)
		names = append(names, m["name"].(string))
		if d, _ := m["description"].(string); len(d) < 20 {
			t.Errorf("tool %s needs a real description", m["name"])
		}
	}
	sort.Strings(names)
	want := []string{"add_sender", "answer_question", "attach_chat", "close_chat", "create_inbox", "inbox_log", "list_chats", "list_inboxes", "list_orchestrators", "list_projects",
		"open_chat", "pause_inbox", "place_chat", "read_chat", "remove_chat", "resume_chat", "revoke_sender", "search_chats",
		"send_message", "set_chat_model", "set_inbox_permission", "set_inbox_wait", "show_chat", "subscribe_chat", "unarchive_project", "unsubscribe_chat"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("tools:\n got %v\nwant %v", names, want)
	}
}

func toolText(t *testing.T, resp map[string]any) (string, bool) {
	t.Helper()
	result, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", resp)
	}
	content := result["content"].([]any)
	isErr, _ := result["isError"].(bool)
	return content[0].(map[string]any)["text"].(string), isErr
}

func TestMCP_CallSearch(t *testing.T) {
	e, url := newMCP(t)
	e.station.hits = []proto.ChatSearchHit{{Chat: e.station.chats[0], Snippet: "the Escape key"}}
	_, resp := rpc(t, url, testOrchToken, "tools/call", map[string]any{"name": "search_chats", "arguments": map[string]any{"query": "escape"}})
	text, isErr := toolText(t, resp)
	want, _ := e.tools.SearchChats(ctx, "escape")
	if isErr || text != want {
		t.Fatalf("got %q (isError=%v), want %q", text, isErr, want)
	}
}

func TestMCP_ToolErrorIsReadable(t *testing.T) {
	_, url := newMCP(t)
	_, resp := rpc(t, url, testOrchToken, "tools/call", map[string]any{"name": "send_message",
		"arguments": map[string]any{"chat": "station|web|s:s-old-work", "text": "hi"}})
	text, isErr := toolText(t, resp)
	if !isErr || !strings.Contains(text, "resume_chat") {
		t.Fatalf("a refused call must come back as a readable tool error: %q isError=%v", text, isErr)
	}
}

func TestMCP_CallWithArguments(t *testing.T) {
	e, url := newMCP(t)
	_, resp := rpc(t, url, testOrchToken, "tools/call", map[string]any{"name": "send_message",
		"arguments": map[string]any{"chat": "station|web|s:s-escape-fix", "text": "hi"}})
	if text, isErr := toolText(t, resp); isErr {
		t.Fatalf("got %q isError=%v", text, isErr)
	}
	_, resp = rpc(t, url, testOrchToken, "tools/call", map[string]any{"name": "list_chats",
		"arguments": map[string]any{"project": "web", "states": []string{"closed"}}})
	if text, _ := toolText(t, resp); !strings.Contains(text, "old-work") || strings.Contains(text, "escape-fix") {
		t.Fatalf("list_chats arguments not applied: %q", text)
	}
	if e.station.calls[0] != `send station|web|s:s-escape-fix "hi"` {
		t.Fatalf("calls: %v", e.station.calls)
	}
}

// #363: action false is a note, so nothing is typed; interrupt reaches the
// backend.
func TestMCP_SendMessageActionAndInterrupt(t *testing.T) {
	e, url := newMCP(t)
	_, resp := rpc(t, url, testOrchToken, "tools/call", map[string]any{"name": "send_message",
		"arguments": map[string]any{"chat": "station|web|s:s-escape-fix", "text": "fyi", "action": false}})
	if text, _ := toolText(t, resp); len(e.station.calls) != 0 {
		t.Fatalf("a note types nothing: %v (%q)", e.station.calls, text)
	}
	_, resp = rpc(t, url, testOrchToken, "tools/call", map[string]any{"name": "send_message",
		"arguments": map[string]any{"chat": "station|web|s:s-escape-fix", "text": "now", "interrupt": true}})
	if text, isErr := toolText(t, resp); isErr || len(e.station.calls) != 1 || e.station.calls[0] != `send! station|web|s:s-escape-fix "now"` {
		t.Fatalf("interrupt: %v (%q)", e.station.calls, text)
	}
}
