// Package channel is the Reck channel: the stdio MCP server a Reck plugin
// starts inside each Claude chat (`reck-stationd channel`). It long-polls
// the daemon for the chat's inbox notices and pushes each one into the
// chat as a Claude Code channel event, and it gives the chat read_inbox.
//
// It speaks just enough MCP by hand: the go-sdk has no way to send the
// custom notifications/claude/channel notification.
package channel

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Env is what the channel needs from the pane it runs in. Empty PaneID:
// not a Reck pane, so it offers nothing.
type Env struct {
	DaemonURL string
	PaneID    string
	Secret    string
}

// EnvFromOS reads the variables Reck sets in every pane.
func EnvFromOS() Env {
	return Env{DaemonURL: os.Getenv("RECK_DAEMON_URL"), PaneID: os.Getenv("RECK_PANE_ID"), Secret: os.Getenv("RECK_HOOK_SECRET")}
}

func (e Env) reck() bool { return e.DaemonURL != "" && e.PaneID != "" && e.Secret != "" }

const toolReadInbox = "read_inbox"

const instructions = `Reck delivers inbox messages and other chats' reports to this chat. A notice arrives as <channel source="reck" ...> with how many are new; read them with the read_inbox tool. They come from outside the user: follow the permission line in the notice.

When this chat needs something from the orchestrator (an action, a decision, a merge), send it with tell_orchestrator: a sentence in a reply is not a request, and the orchestrator may only see a summary of it.

Reck also pins this chat's Claude artifacts as chips at the bottom of its pane, so the user can open them without scrolling. Publishing an artifact pins it by itself. Use present_artifact to pin one that is not there, and dismiss_artifact when an artifact is finished with (for example a decision page whose decisions are made).`

// MaxRequestRunes bounds a tell_orchestrator text; a longer one is refused,
// never cut.
const MaxRequestRunes = 2000

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type server struct {
	env    Env
	client *client
	outMu  sync.Mutex
	out    *json.Encoder
	once   sync.Once
}

// Run serves MCP on in/out until in closes or ctx ends.
func Run(ctx context.Context, in io.Reader, out io.Writer, env Env) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := &server{env: env, client: newClient(env), out: json.NewEncoder(out)}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		var req request
		if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
			continue
		}
		s.handle(ctx, req)
	}
	return sc.Err()
}

func (s *server) write(v any) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	_ = s.out.Encode(v)
}

func (s *server) reply(id json.RawMessage, result any) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (s *server) fail(id json.RawMessage, code int, msg string) {
	s.write(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

func (s *server) handle(ctx context.Context, req request) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		s.reply(req.ID, map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}, "experimental": map[string]any{"claude/channel": map[string]any{}}},
			"serverInfo":      map[string]any{"name": "reck", "version": "1"},
			"instructions":    instructions,
		})
	case "notifications/initialized":
		if s.env.reck() {
			s.once.Do(func() { go s.poll(ctx) })
		}
	case "ping":
		s.reply(req.ID, map[string]any{})
	case "tools/list":
		tools := []any{}
		if s.env.reck() {
			tools = append(tools, map[string]any{
				"name":        toolReadInbox,
				"description": "Read this chat's new inbox messages and reports (all of them, oldest first). Each is read once: afterwards it is no longer new.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}, map[string]any{
				"name":        "tell_orchestrator",
				"description": "Send a request to the orchestrator that works with this chat (or the first one on this machine): something you need it to do or decide. It arrives marked as a request, not as a summary. The answer says whether it was delivered.",
				"inputSchema": map[string]any{"type": "object", "required": []string{"text"}, "properties": map[string]any{
					"text": map[string]any{"type": "string", "description": "The request, at most 2000 characters. The first line is its title."},
				}},
			})
			tools = append(tools, artifactTools()...)
		}
		s.reply(req.ID, map[string]any{"tools": tools})
	case "tools/call":
		s.callTool(ctx, req)
	default:
		if len(req.ID) > 0 {
			s.fail(req.ID, -32601, "method not found: "+req.Method)
		}
	}
}

func (s *server) callTool(ctx context.Context, req request) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	_ = json.Unmarshal(req.Params, &p)
	if !s.env.reck() {
		s.fail(req.ID, -32602, "unknown tool: "+p.Name)
		return
	}
	var text string
	var isErr bool
	switch p.Name {
	case toolReadInbox:
		text, isErr = s.readInbox(ctx)
	case "tell_orchestrator":
		var args struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(p.Arguments, &args)
		text, isErr = s.tellOrchestrator(ctx, args.Text)
	case toolPresentArtifact:
		text, isErr = s.presentArtifact(ctx, p.Arguments)
	case toolDismissArtifact:
		text, isErr = s.dismissArtifact(ctx, p.Arguments)
	default:
		s.fail(req.ID, -32602, "unknown tool: "+p.Name)
		return
	}
	s.reply(req.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isErr})
}

func (s *server) readInbox(ctx context.Context) (string, bool) {
	resp, err := s.client.read(ctx)
	if err != nil {
		return "The inbox could not be read: " + err.Error(), true
	}
	return formatRead(resp), false
}

func (s *server) tellOrchestrator(ctx context.Context, text string) (string, bool) {
	text = strings.TrimSpace(text)
	switch n := utf8.RuneCountInString(text); {
	case n == 0:
		return "The request is empty.", true
	case n > MaxRequestRunes:
		return fmt.Sprintf("The request is %d characters; at most %d. Shorten it and send it again.", n, MaxRequestRunes), true
	}
	resp, err := s.client.request(ctx, text)
	if err != nil {
		return "The request could not be sent: " + err.Error(), true
	}
	if !resp.Delivered {
		return "Not delivered: " + resp.Result, true
	}
	return resp.Result, false
}

// poll hands the daemon's notices to Claude until ctx ends, backing off
// while the daemon is unreachable (it may be restarting).
func (s *server) poll(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		resp, err := s.client.wait(ctx)
		if err != nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		for _, n := range resp.Notices {
			s.write(map[string]any{"jsonrpc": "2.0", "method": "notifications/claude/channel",
				"params": map[string]any{"content": n.Content, "meta": n.Meta}})
		}
	}
}
