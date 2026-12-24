package http

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestChatsModelRoute(t *testing.T) {
	s, pane := newServerWithReporting(t)
	srv := httptest.NewServer(newTestHandler(t, s))
	defer srv.Close()
	sid, _ := pane.CurrentSession()
	id := "station|p1|s:" + sid
	postAgentEvent(t, srv.URL, pane, "?kind=session_start&agent=claude-code", []byte(`{"project_id":"p1"}`))
	postAgentEvent(t, srv.URL, pane, "?kind=user_prompt&agent=claude-code", []byte(`{"project_id":"p1"}`))
	for _, c := range []struct {
		body string
		code int
		want string
	}{
		{`{"chat_id":"` + id + `"}`, 400, "name a model"},
		{`{"chat_id":"` + id + `","model":"--evil"}`, 400, "not a model"},
		{`{"chat_id":"` + id + `","effort":"huge"}`, 400, "effort is"},
		{`{"chat_id":"station|p1|s:33333333-3333-4333-8333-333333333333","effort":"low"}`, 404, "not found"},
		{`{"chat_id":"` + id + `","model":"sonnet"}`, 409, "not changed"},
	} {
		if code, body := postJSONStatus(t, srv.URL+"/chats/model", c.body); code != c.code || !strings.Contains(body, c.want) {
			t.Errorf("%s: want %d %q, got %d %s", c.body, c.code, c.want, code, body)
		}
	}
}
