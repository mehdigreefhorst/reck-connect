package http

import (
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

func TestInboxWait_SetAndList(t *testing.T) {
	s, srv, _ := adminServer(t)
	_ = s.Inbox.CreateInboxFor("decision-pages", "main")
	_, direct, _ := s.Inbox.AddSender("direct", []string{inbox.PersonalAny})

	// The user may set a named inbox's wait and any key's, their own included.
	for body, want := range map[string]int{
		`{"inbox":"decision-pages","seconds":1}`:                              204,
		`{"sender":"` + direct.ID + `","seconds":1}`:                          204,
		`{"inbox":"decision-pages","seconds":0}`:                              204, // back to the default
		`{"inbox":"decision-pages","seconds":301}`:                            400,
		`{"inbox":"decision-pages","seconds":-1}`:                             400,
		`{"inbox":"nope","seconds":5}`:                                        404,
		`{"sender":"snd-nope","seconds":5}`:                                   404,
		`{"seconds":5}`:                                                       400,
		`{"inbox":"decision-pages","sender":"` + direct.ID + `","seconds":5}`: 400,
	} {
		if code := doJSON(t, "POST", srv.URL+"/inboxes/wait", body, nil); code != want {
			t.Errorf("%s: want %d, got %d", body, want, code)
		}
	}
	_ = s.Inbox.SetInboxWait("decision-pages", secsPtr(2))

	var list proto.InboxesResponse
	if code := doJSON(t, "GET", srv.URL+"/inboxes", "", &list); code != 200 {
		t.Fatal(code)
	}
	if w := list.Inboxes[0].WaitSeconds; w == nil || *w != 2 {
		t.Errorf("inbox wait: %v", w)
	}
	if list.DefaultWaitSeconds != 10 || len(list.Senders) != 1 || list.Senders[0].ID != direct.ID ||
		list.Senders[0].Label != "direct" || list.Senders[0].WaitSeconds == nil || *list.Senders[0].WaitSeconds != 1 {
		t.Errorf("senders: %+v", list)
	}
}

func secsPtr(n int) *int { return &n }
