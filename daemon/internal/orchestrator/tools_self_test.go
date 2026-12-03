package orchestrator

import (
	"strings"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/proto"
)

// The orchestrator's chats are addressable like any chat (#222): found,
// read and messaged by id. Its tab stays its controller's: the tools do not
// close, resume, place or show it.
func TestTools_OrchestratorChatIsAddressable(t *testing.T) {
	e := newToolEnv(t)
	self := chat("station", ProjectID, "orchestrator", proto.ChatStateRunning, time.Second)
	self.ProjectName = "Orchestrator"
	e.station.chats = append(e.station.chats, self)
	e.station.hits = []proto.ChatSearchHit{{Chat: self, Snippet: "inbox"}}

	list, err := e.tools.ListChats(ctx, "", nil)
	if err != nil || !strings.Contains(list, self.ID) {
		t.Errorf("list_chats must show the orchestrator's chat: %v\n%s", err, list)
	}
	found, err := e.tools.SearchChats(ctx, "inbox")
	if err != nil || !strings.Contains(found, self.ID) {
		t.Errorf("search_chats must show the orchestrator's chat: %v\n%s", err, found)
	}
	if out, err := e.tools.ReadChat(ctx, self.ID, 5); err != nil || !strings.Contains(out, "Fixed.") {
		t.Errorf("read_chat: %v %s", err, out)
	}
	if _, err := e.tools.SendMessage(ctx, self.ID, "hello"); err != nil {
		t.Errorf("send_message: %v", err)
	}
	if last := e.station.calls[len(e.station.calls)-1]; last != `send `+self.ID+` "hello"` {
		t.Errorf("the message must go to the orchestrator's chat: %v", e.station.calls)
	}

	for name, call := range map[string]func() (string, error){
		"close_chat":      func() (string, error) { return e.tools.CloseChat(ctx, self.ID) },
		"resume_chat":     func() (string, error) { return e.tools.ResumeChat(ctx, self.ID) },
		"place_chat":      func() (string, error) { return e.tools.PlaceChat(ctx, self.ID) },
		"show_chat":       func() (string, error) { return e.tools.ShowChat(ctx, self.ID) },
		"set_report_back": func() (string, error) { return e.tools.SetReportBack(ctx, self.ID, true) },
	} {
		if _, err := call(); err == nil {
			t.Errorf("%s must refuse the orchestrator's own chat", name)
		}
	}
	for _, c := range e.station.calls {
		if strings.HasPrefix(c, "close") || strings.HasPrefix(c, "resume") || strings.HasPrefix(c, "report-back") {
			t.Errorf("nothing may reach the backend for a refused tool: %v", e.station.calls)
		}
	}
}
