package orchestrator

import (
	"errors"
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/proto"
)

var fruitQuestion = &proto.ChatQuestion{QuestionID: "ev_q1", Questions: []proto.ChatQuestionItem{
	{Question: "Pick a fruit?", Header: "Fruit", Options: []proto.ChatQuestionOption{{Label: "Apple", Description: "red"}, {Label: "Banana", Description: "yellow"}}},
	{Question: "Pick colors?", Header: "Color", MultiSelect: true, Options: []proto.ChatQuestionOption{{Label: "Red"}, {Label: "Green"}}},
}}

func TestReadChat_ShowsTheOpenQuestion(t *testing.T) {
	e := newToolEnv(t)
	e.station.question = fruitQuestion
	out, err := e.tools.ReadChat(ctx, "station|web|s:s-escape-fix", 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Open question (question_id ev_q1), written by the chat",
		"1. [Fruit] Pick a fruit? (one answer)",
		"   1. Apple: red",
		"   Other: free text allowed",
		"2. [Color] Pick colors? (several answers)",
		"   2. Green",
		"answer_question",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.Count(out, "Other: free text") != 1 {
		t.Errorf("free text only for the single-select question:\n%s", out)
	}
}

func TestAnswerQuestion_Tool(t *testing.T) {
	e := newToolEnv(t)
	e.tools.Orchestrator = "main"
	e.station.recorded = map[string]string{"Pick a fruit?": "Banana", "Pick colors?": "Red"}
	out, err := e.tools.AnswerQuestion(ctx, "station|web|s:s-escape-fix", "ev_q1",
		[]proto.ChatAnswer{{Options: []string{"2"}}, {Options: []string{"Red"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"Pick a fruit?" = "Banana"`) || !strings.Contains(out, "/ escape-fix") {
		t.Fatalf("out %q", out)
	}
	if e.station.lastOrch != "main" || len(e.station.calls) == 0 || !strings.HasPrefix(e.station.calls[len(e.station.calls)-1], "answer station|web|s:s-escape-fix ev_q1") {
		t.Fatalf("calls %v orch %q", e.station.calls, e.station.lastOrch)
	}
}

func TestAnswerQuestion_MacChatGoesToTheMac(t *testing.T) {
	e := newToolEnv(t)
	e.local.recorded = map[string]string{"Q?": "A"}
	if _, err := e.tools.AnswerQuestion(ctx, "local:mbp|notes|s:s-mac-chat", "ev_q1", []proto.ChatAnswer{{Options: []string{"1"}}}); err != nil {
		t.Fatal(err)
	}
	if len(e.local.calls) == 0 || !strings.HasPrefix(e.local.calls[len(e.local.calls)-1], "answer local:mbp") {
		t.Fatalf("local calls %v", e.local.calls)
	}
}

func TestAnswerQuestion_OldMacApp(t *testing.T) {
	e := newToolEnv(t)
	e.local.answerErr = errors.New("operation not allowed")
	_, err := e.tools.AnswerQuestion(ctx, "local:mbp|notes|s:s-mac-chat", "ev_q1", []proto.ChatAnswer{{Options: []string{"1"}}})
	if err == nil || !strings.Contains(err.Error(), "update the Reck app") {
		t.Fatalf("got %v", err)
	}
}

func TestAnswerQuestion_PassesRefusalsOn(t *testing.T) {
	e := newToolEnv(t)
	e.station.answerErr = chats.ErrPermissionPrompt
	_, err := e.tools.AnswerQuestion(ctx, "station|web|s:s-escape-fix", "ev_q1", []proto.ChatAnswer{{Options: []string{"1"}}})
	if !errors.Is(err, chats.ErrPermissionPrompt) {
		t.Fatalf("got %v", err)
	}
	if _, err := e.tools.AnswerQuestion(ctx, "station|web|s:s-escape-fix", "", nil); err == nil {
		t.Fatal("question_id and answers are required")
	}
}
