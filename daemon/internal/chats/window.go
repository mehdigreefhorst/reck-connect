package chats

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// MaxWindowEntries caps the messages (and the sends) one window returns.
const MaxWindowEntries = 400

var sendMarker = []byte(`__send_message"`)

// isSendTool is the orchestrator's send_message tool as Claude Code names
// it: mcp__<server>__send_message, the server being Reck's ("reck").
func isSendTool(name string) bool {
	return strings.HasPrefix(name, "mcp__reck") && strings.HasSuffix(name, "__send_message")
}

// sendCalls returns the send_message calls on one transcript line.
func sendCalls(raw []byte) []proto.ChatSendCall {
	if !bytes.Contains(raw, sendMarker) {
		return nil
	}
	var ln struct {
		Type        string `json:"type"`
		IsSidechain bool   `json:"isSidechain"`
		Timestamp   string `json:"timestamp"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(raw, &ln) != nil || ln.Type != "assistant" || ln.IsSidechain {
		return nil
	}
	var blocks []struct {
		Type  string `json:"type"`
		Name  string `json:"name"`
		Input struct {
			Chat string `json:"chat"`
			Text string `json:"text"`
		} `json:"input"`
	}
	if json.Unmarshal(ln.Message.Content, &blocks) != nil {
		return nil
	}
	var out []proto.ChatSendCall
	for _, b := range blocks {
		if b.Type == "tool_use" && isSendTool(b.Name) {
			out = append(out, proto.ChatSendCall{Chat: b.Input.Chat, Text: b.Input.Text, At: ln.Timestamp})
		}
	}
	return out
}

// inWindow reports whether a line's timestamp is within [since, until]; a
// zero bound is open. A line without a readable time is left out of a
// bounded window.
func inWindow(at string, since, until time.Time) bool {
	if since.IsZero() && until.IsZero() {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	if err != nil {
		return false
	}
	return (since.IsZero() || !t.Before(since)) && (until.IsZero() || !t.After(until))
}

// keepLast appends v, dropping the oldest past max.
func keepLast[T any](s []T, v T, max int) ([]T, bool) {
	s = append(s, v)
	if len(s) > max {
		return s[1:], true
	}
	return s, false
}

// ReadWindow returns a transcript's text messages and send_message calls
// timed within [since, until], oldest first; past max of either, the
// latest are kept and Truncated is set.
func ReadWindow(path string, since, until time.Time, max int) (proto.ChatWindowResponse, error) {
	out := proto.ChatWindowResponse{Messages: []proto.ChatMessage{}, Sends: []proto.ChatSendCall{}}
	f, err := os.Open(path)
	if err != nil {
		return out, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 256*1024)
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			if role, text, at := messageText(line); text != "" && inWindow(at, since, until) {
				var cut bool
				out.Messages, cut = keepLast(out.Messages, proto.ChatMessage{Role: role, Text: text, At: at}, max)
				out.Truncated = out.Truncated || cut
			}
			for _, c := range sendCalls(line) {
				if inWindow(c.At, since, until) {
					var cut bool
					out.Sends, cut = keepLast(out.Sends, c, max)
					out.Truncated = out.Truncated || cut
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
	}
}
