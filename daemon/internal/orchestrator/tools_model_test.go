package orchestrator

import (
	"errors"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/proto"
)

func TestSetChatModel_Tool(t *testing.T) {
	const id = "station|web|s:s-escape-fix"
	was, is := proto.ChatModel{Model: "opus"}, proto.ChatModel{Model: "sonnet", Effort: "high"}
	for _, c := range []struct {
		res  proto.ChatModelResponse
		want string
	}{
		{proto.ChatModelResponse{Status: proto.ChatModelApplied, Before: was, After: is, Ready: true}, "was restarted"},
		{proto.ChatModelResponse{Status: proto.ChatModelApplied, Before: was, After: is}, "still starting"},
		{proto.ChatModelResponse{Status: proto.ChatModelNextStart, Before: was, After: is}, "when it next starts"},
	} {
		e := newToolEnv(t)
		e.station.modelRes = c.res
		out, err := e.tools.SetChatModel(ctx, id, "sonnet", "high", true)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "model sonnet, effort high, was model opus, effort Claude Code's default") || !strings.Contains(out, c.want) {
			t.Errorf("out %q, want %q", out, c.want)
		}
		if got := e.station.calls[len(e.station.calls)-1]; got != `model `+id+` "sonnet" "high" true` {
			t.Errorf("call %q", got)
		}
	}
	e := newToolEnv(t)
	e.station.modelRes = proto.ChatModelResponse{Status: proto.ChatModelUnchanged, Before: is, After: is}
	if out, err := e.tools.SetChatModel(ctx, id, "sonnet", "", false); err != nil || !strings.Contains(out, "Nothing was changed") {
		t.Fatalf("%q %v", out, err)
	}
	if _, err := e.tools.SetChatModel(ctx, id, " ", "", false); err == nil {
		t.Fatal("a call that names nothing must be refused")
	}
}

func TestSetChatModel_MacChat(t *testing.T) {
	const id = "local:mbp|notes|s:s-mac-chat"
	e := newToolEnv(t)
	if _, err := e.tools.SetChatModel(ctx, id, "", "low", false); err != nil {
		t.Fatal(err)
	}
	if len(e.local.calls) == 0 || !strings.HasPrefix(e.local.calls[len(e.local.calls)-1], "model local:mbp") {
		t.Fatalf("local calls %v", e.local.calls)
	}
	e.local.modelErr = errors.New("operation not allowed")
	if _, err := e.tools.SetChatModel(ctx, id, "", "low", false); err == nil || !strings.Contains(err.Error(), "update the Reck app") {
		t.Fatalf("got %v", err)
	}
}
