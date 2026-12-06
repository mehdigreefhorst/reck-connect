package http

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

const askInput = `{"questions":[{"question":"Pick a fruit?","header":"Fruit","multiSelect":false,"options":[{"label":"Apple","description":"red"},{"label":"Banana","description":"yellow"}]}]}`

func TestChatsQuestionRoutes(t *testing.T) {
	s, pane := newServerWithReporting(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	sid, _ := pane.CurrentSession()
	chatID := "station|p1|s:" + sid
	hook := func(kind, body string) {
		t.Helper()
		if code := postAgentEvent(t, srv.URL, pane, "?kind="+kind+"&agent=claude-code", []byte(body)); code != 200 {
			t.Fatalf("%s: %d", kind, code)
		}
	}
	hook("session_start", `{"project_id":"p1"}`)

	// A permission prompt: no question to read, and an answer is refused.
	hook("permission_request", `{"project_id":"p1","tool_name":"Bash","tool_input":{"command":"ls"}}`)
	var read proto.ChatReadResponse
	getJSON(t, srv.URL+"/chats/read?chat="+chatID, &read)
	if read.Question != nil {
		t.Fatalf("a permission prompt is not a question: %+v", read.Question)
	}
	if code, body := postJSONStatus(t, srv.URL+"/chats/question/answer",
		`{"chat_id":"`+chatID+`","question_id":"ev_x","answers":[{"options":["1"]}]}`); code != 409 || !strings.Contains(body, "permission prompt") {
		t.Fatalf("permission prompt: %d %s", code, body)
	}
	hook("stop", `{"project_id":"p1"}`)

	// A question.
	hook("pre_tool", `{"project_id":"p1","tool_name":"AskUserQuestion","tool_use_id":"toolu_9","tool_input":`+askInput+`}`)
	hook("permission_request", `{"project_id":"p1","tool_name":"AskUserQuestion","tool_input":`+askInput+`}`)
	getJSON(t, srv.URL+"/chats/read?chat="+chatID, &read)
	q := read.Question
	if q == nil || q.QuestionID == "" || len(q.Questions) != 1 || q.Questions[0].Options[1].Label != "Banana" {
		t.Fatalf("question: %+v", q)
	}

	for body, want := range map[string]int{
		`{"chat_id":"` + chatID + `","question_id":"ev_old","answers":[{"options":["1"]}]}`:          409,
		`{"chat_id":"` + chatID + `","question_id":"` + q.QuestionID + `","answers":[{"options":["Mango"]}]}`: 400,
		`{"chat_id":"` + chatID + `","question_id":"` + q.QuestionID + `","answers":[]}`:                      400,
		`{"chat_id":"` + chatID + `","answers":[{"options":["1"]}]}`:                                         400,
		`{"chat_id":"station|p1|s:33333333-3333-4333-8333-333333333333","question_id":"x","answers":[{"options":["1"]}]}`: 404,
		`{"chat_id":"` + chatID + `","question_id":"x","answers":[{"options":["1"]}],"orchestrator":"evil"}`: 400,
	} {
		if code, raw := postJSONStatus(t, srv.URL+"/chats/question/answer", body); code != want {
			t.Errorf("%s: want %d, got %d %s", body, want, code, raw)
		}
	}

	// The answer: Claude Code records it once the key is typed.
	go func() {
		time.Sleep(300 * time.Millisecond)
		postAgentEvent(t, srv.URL, pane, "?kind=post_tool&agent=claude-code",
			[]byte(`{"project_id":"p1","tool_name":"AskUserQuestion","tool_use_id":"toolu_9","tool_input":`+askInput+`,"tool_response":{"answers":{"Pick a fruit?":"Banana"}}}`))
	}()
	code, body := postJSONStatus(t, srv.URL+"/chats/question/answer",
		`{"chat_id":"`+chatID+`","question_id":"`+q.QuestionID+`","answers":[{"options":["banana"]}],"orchestrator":"main","orchestrator_machine":"station"}`)
	if code != 200 || !strings.Contains(body, `"Pick a fruit?":"Banana"`) {
		t.Fatalf("answer: %d %s", code, body)
	}
}
