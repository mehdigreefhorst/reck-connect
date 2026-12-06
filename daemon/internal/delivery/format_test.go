package delivery

import (
	"strings"
	"testing"

	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
)

// The app matches a notice line to its message by the id at its start
// (issue #281). Everything after the id is the text it always was.

func TestNotice_OneMessage_StartsWithItsID(t *testing.T) {
	n := notice([]inbox.Message{issue("inb-412", "Fix login")}, inbox.PermissionAsk)
	want := "inb-412 · git-hub: Fix login. 1 new: 1 in issues. Read them with read_inbox. " + askLine
	if n.Content != want {
		t.Errorf("notice:\n got %q\nwant %q", n.Content, want)
	}
}

func TestNotice_OneReport_StartsWithItsID(t *testing.T) {
	n := notice([]inbox.Message{report("inb-7", "station|web|s:x", "finished")}, inbox.PermissionAsk)
	want := "inb-7 · web / fix-login: finished: tests pass. 1 new: 1 report. Read them with read_inbox."
	if n.Content != want {
		t.Errorf("notice:\n got %q\nwant %q", n.Content, want)
	}
}

func TestNotice_Several_ListsTheIDsCompactlyInOrder(t *testing.T) {
	ms := []inbox.Message{issue("inb-411", "two"), issue("inb-9", "one"), report("inb-412", "station|web|s:x", "finished")}
	n := notice(ms, inbox.PermissionAct)
	want := "inb-9,411,412 · 3 new: 2 in issues, 1 report. Read them with read_inbox. " + actLine
	if n.Content != want {
		t.Errorf("notice:\n got %q\nwant %q", n.Content, want)
	}
}

func TestNotice_MetaUnchanged(t *testing.T) {
	ms := []inbox.Message{issue("inb-1", "one"), report("inb-2", "station|web|s:x", "finished")}
	n := notice(ms, inbox.PermissionAsk)
	want := map[string]string{"count": "2", "ids": "inb-1,inb-2", "inbox": "issues,report", "permission": "ask"}
	if len(n.Meta) != len(want) {
		t.Fatalf("meta: %v", n.Meta)
	}
	for k, v := range want {
		if n.Meta[k] != v {
			t.Errorf("meta[%s] = %q, want %q", k, n.Meta[k], v)
		}
	}
}

func TestTypedText_LinesStartWithIDs(t *testing.T) {
	ms := []inbox.Message{issue("inb-1", "Fix login"), report("inb-2", "station|web|s:x", "finished")}
	got := typedText(ms, inbox.PermissionAsk)
	want := strings.Join([]string{
		"[reck inbox] inb-1,2 · 2 new: 1 in issues, 1 report. " + askLine,
		"[reck inbox] inb-1 · issues from git-hub: Fix login — http://127.0.0.1:3000/i/1 (inb-1)",
		"body of Fix login",
		"[reck report] inb-2 · web / fix-login: finished: tests pass",
	}, "\n")
	if got != want {
		t.Errorf("typed text:\n got %q\nwant %q", got, want)
	}
}

func TestIDPrefix(t *testing.T) {
	for _, tc := range []struct {
		ids  []string
		want string
	}{
		{[]string{"inb-5"}, "inb-5"},
		{[]string{"inb-12", "inb-3"}, "inb-3,12"},
		{[]string{"inb-3", "inb-3"}, "inb-3"},
	} {
		ms := make([]inbox.Message, len(tc.ids))
		for i, id := range tc.ids {
			ms[i] = inbox.Message{ID: id}
		}
		if got := idPrefix(ms); got != tc.want {
			t.Errorf("idPrefix(%v) = %q, want %q", tc.ids, got, tc.want)
		}
	}
}
