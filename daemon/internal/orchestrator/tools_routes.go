package orchestrator

// Which orchestrator gets which named inbox (#339): shown per
// orchestrator in list_orchestrators, and orchestrator subscribers named
// in list_inboxes. Main sees every orchestrator's; the others their own.

import (
	"slices"
	"strings"
)

// inboxRoutes lists the named inboxes orchestrator id gets: those its chat
// subscribes to, and, while main is hidden, main's as its stand-in.
func (t *Tools) inboxRoutes(id string) string {
	if t.Inbox == nil || t.Orchestrators == nil || (!t.isMain() && id != t.orchestratorID()) {
		return ""
	}
	chat := t.Orchestrators.ChatIDOf(id)
	if chat == "" {
		return ""
	}
	mainChat := t.Orchestrators.ChatIDOf(FirstID)
	standIns := t.Orchestrators.InboxStandIns(mainChat)
	handedOn := standIns != nil && !slices.Contains(standIns, mainChat)
	var out []string
	for _, n := range t.Inbox.Names() {
		in := t.Inbox.Inbox(n)
		if in == nil {
			continue
		}
		mine, mains := slices.Contains(in.Subscribers, chat), slices.Contains(in.Subscribers, mainChat)
		switch {
		case mine && id == FirstID && handedOn:
			out = append(out, n+" (to the visible orchestrators while you are hidden)")
		case mine:
			out = append(out, n)
		case id != FirstID && mains && slices.Contains(standIns, chat):
			out = append(out, n+" (for main, while it is hidden)")
		}
	}
	if len(out) == 0 {
		return ""
	}
	return "; inboxes: " + strings.Join(out, ", ")
}

// orchestratorChats names, for main, each orchestrator's chat as
// "orchestrator <name> (<id>)"; empty for the others.
func (t *Tools) orchestratorChats() map[string]string {
	out := map[string]string{}
	if !t.isMain() || t.Orchestrators == nil {
		return out
	}
	for _, o := range t.Orchestrators.List() {
		if c := t.Orchestrators.ChatIDOf(o.ID); c != "" {
			out[c] = "orchestrator " + o.Name + " (" + o.ID + ")"
		}
	}
	return out
}
