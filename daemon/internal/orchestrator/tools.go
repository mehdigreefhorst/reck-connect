package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"sort"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Backend is one machine's daemon, as the tools use it. LocalBackend is
// this daemon; PeerBackend is the other machine's, reached through a
// satellite.
type Backend interface {
	Machine() string
	ListChats(ctx context.Context, f chats.Filter) ([]proto.Chat, error)
	// SearchChats searches the chats of projects only; nil is every project.
	SearchChats(ctx context.Context, q string, limit int, projects []string) (hits []proto.ChatSearchHit, truncated bool, err error)
	ReadChat(ctx context.Context, chatID string, messages int) (proto.ChatReadResponse, error)
	ListProjects(ctx context.Context) ([]proto.Project, error)
	// CreatePane opens a new Claude chat in the project.
	// CreatePane starts a Claude chat launched under name (its title).
	CreatePane(ctx context.Context, projectID, name string, start *proto.ChatStart) (paneID string, err error)
	// ResumeChat brings a closed chat back as a pane.
	ResumeChat(ctx context.Context, chatID string) (paneID string, err error)
	ClosePane(ctx context.Context, projectID, paneID string) error
	// Send types and submits text as orchestrator orch, so the turn is
	// reported back to it; queued means the chat was mid-turn. interrupt
	// stops a running turn first, as Esc does (#363).
	Send(ctx context.Context, chatID, text, orch string, interrupt bool) (queued bool, err error)
	// Attach makes orch the chat's orchestrator without a message (#363).
	Attach(ctx context.Context, chatID, orch string) error
	UnarchiveProject(ctx context.Context, projectID string) error
	// Answer answers the chat's open AskUserQuestion and returns the
	// answers Claude Code recorded (chats.AnswerQuestion).
	Answer(ctx context.Context, req proto.ChatAnswerRequest) (map[string]string, error)
	// SetModel changes an existing chat's model and effort (chats.SetModel).
	SetModel(ctx context.Context, req proto.ChatModelRequest) (proto.ChatModelResponse, error)
}

const (
	maxListLines        = 50
	maxSearchLines      = 20
	defaultReadMessages = 20
	maxReadMessages     = 100
	maxMessageRunes     = 2000
	terminalTailLines   = 30
)

// Tools are the orchestrator's abilities. Every method returns the text
// the model reads; an error is also shown to the model, as a failed call.
type Tools struct {
	// Local is this daemon.
	Local Backend
	View  *View
	// Remote returns the other machines reachable right now, and the ids
	// of machines that have been seen but are not connected.
	Remote func() (live []Backend, missing []string)
	// Orchestrator is the id of the orchestrator these tools act for,
	// fixed when they are made; the turns they start are reported to it.
	Orchestrator string
	// Perms returns the permissions these tools act under, read on every
	// call; nil allows everything.
	Perms func() Permissions
	// Inbox is this daemon's inbox store; nil where there is none.
	Inbox *inbox.Store
	// Self returns this orchestrator's own chat id, "" before its first
	// start.
	Self func() string
	// Orchestrators are this daemon's orchestrators (tools_orch.go).
	Orchestrators orchestratorAdmin
	// ChatStart returns the start configuration for new chats; nil
	// gives the built-in default.
	ChatStart func() *proto.ChatStartSettings
}

func (t *Tools) remotes() ([]Backend, []string) {
	if t.Remote == nil {
		return nil, nil
	}
	return t.Remote()
}

func notConnected(machine string) error {
	return fmt.Errorf("%s is not connected, so its chats cannot be reached right now", machine)
}

func (t *Tools) backendFor(machine string) (Backend, error) {
	if machine == t.Local.Machine() {
		return t.Local, nil
	}
	live, _ := t.remotes()
	for _, b := range live {
		if b.Machine() == machine {
			return b, nil
		}
	}
	return nil, notConnected(machine)
}

func hidden(projectID string) bool { return strings.HasPrefix(projectID, "__") }

// findChat resolves a chat id to its machine and current state.
func (t *Tools) findChat(ctx context.Context, chatID string) (Backend, proto.Chat, error) {
	machine, projectID, _, _, err := chats.ParseID(strings.TrimSpace(chatID))
	if err != nil {
		return nil, proto.Chat{}, errors.New("that is not a chat id; take one from list_chats or search_chats")
	}
	if hidden(projectID) {
		return nil, proto.Chat{}, errors.New("that project is internal and cannot be used")
	}
	if !t.allowedProject(machine, projectID) {
		return nil, proto.Chat{}, errProjectNotAllowed
	}
	b, err := t.backendFor(machine)
	if err != nil {
		return nil, proto.Chat{}, err
	}
	list, err := b.ListChats(ctx, chats.Filter{ProjectID: projectID})
	if err != nil {
		return nil, proto.Chat{}, t.peerErr(b, err)
	}
	for _, c := range list {
		if c.ID == strings.TrimSpace(chatID) {
			return b, c, nil
		}
	}
	return nil, proto.Chat{}, errors.New("no chat has that id; take one from list_chats or search_chats")
}

// peerErr turns a transport failure on another machine into a sentence.
func (t *Tools) peerErr(b Backend, err error) error {
	if b.Machine() == t.Local.Machine() {
		return err
	}
	switch {
	case errors.Is(err, ErrPeerUnavailable):
		return notConnected(b.Machine())
	case errors.Is(err, context.DeadlineExceeded):
		// Slow is not gone, and what was asked may have happened anyway.
		return fmt.Errorf("%s did not answer in time. The request may still have gone through: check before repeating it", b.Machine())
	}
	return err
}

func age(at string, now time.Time) string {
	ts, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return "unknown"
	}
	d := now.Sub(ts)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

func (t *Tools) where(machine string) string {
	switch {
	case machine == t.Local.Machine():
		return ""
	case machine == "station":
		return " · on the station"
	}
	return " · on the Mac"
}

// chatLine is how every tool names a chat: project, name, state, age, id.
func (t *Tools) chatLine(c proto.Chat) string {
	state := string(c.State)
	switch c.AgentState {
	case proto.AgentStateWorking:
		state += ", working"
	case proto.AgentStateAttention:
		state += ", needs you"
	}
	name := c.Name
	if name == "" {
		name = "(unnamed)"
	}
	archived := ""
	if c.Archived {
		archived = " · (archived project)"
	}
	return fmt.Sprintf("%s / %s · %s · %s%s%s · id: %s",
		c.ProjectName, name, state, age(c.LastActiveAt, time.Now()), t.where(c.Machine), archived, c.ID)
}

func sortByActivity(list []proto.Chat) {
	sort.SliceStable(list, func(i, j int) bool { return list[i].LastActiveAt > list[j].LastActiveAt })
}

func missingNote(machines []string) string {
	var b strings.Builder
	for _, m := range machines {
		fmt.Fprintf(&b, "\nNote: %s is not connected; its chats are not included.", m)
	}
	return b.String()
}

type foundProject struct {
	backend Backend
	project proto.Project
}

// findProjects resolves a project id or name on every reachable machine,
// this daemon first.
func (t *Tools) findProjects(ctx context.Context, query string) ([]foundProject, error) {
	query = strings.TrimSpace(query)
	live, _ := t.remotes()
	var out []foundProject
	for _, b := range append([]Backend{t.Local}, live...) {
		projects, err := b.ListProjects(ctx)
		if err != nil {
			if b == t.Local {
				return nil, err
			}
			continue
		}
		for _, p := range projects {
			if hidden(p.ID) || !t.allowedProject(b.Machine(), p.ID) {
				continue
			}
			if p.ID == query || strings.EqualFold(p.Name, query) || (p.DisplayName != "" && strings.EqualFold(p.DisplayName, query)) {
				out = append(out, foundProject{b, p})
			}
		}
	}
	return out, nil
}

func projectLabel(p proto.Project) string {
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Name
}

// ListProjects lists the projects of every reachable machine.
func (t *Tools) ListProjects(ctx context.Context) (string, error) {
	if err := t.allow(ActionRead); err != nil {
		return "", err
	}
	live, missing := t.remotes()
	type row struct {
		p        proto.Project
		machines []string
	}
	var order []string
	rows := map[string]*row{}
	for _, b := range append([]Backend{t.Local}, live...) {
		projects, err := b.ListProjects(ctx)
		if err != nil {
			if b == t.Local {
				return "", err
			}
			missing = append(missing, b.Machine())
			continue
		}
		for _, p := range projects {
			if hidden(p.ID) || !t.allowedProject(b.Machine(), p.ID) {
				continue
			}
			r, ok := rows[p.ID]
			if !ok {
				r = &row{p: p}
				rows[p.ID] = r
				order = append(order, p.ID)
			} else if b.Machine() == "station" || projectLabel(r.p) == r.p.ID {
				// A local daemon mirrors station projects under their
				// id; the station knows the real name.
				archived := r.p.Archived || p.Archived
				r.p = p
				r.p.Archived = archived
			}
			r.machines = append(r.machines, b.Machine())
		}
	}
	if len(order) == 0 {
		return "No projects." + missingNote(missing), nil
	}
	var b strings.Builder
	for _, id := range order {
		r := rows[id]
		archived := ""
		if r.p.Archived {
			archived = " · archived"
		}
		fmt.Fprintf(&b, "%s%s · on %s · id: %s\n", projectLabel(r.p), archived, strings.Join(r.machines, " and "), id)
	}
	return strings.TrimRight(b.String(), "\n") + missingNote(missing), nil
}

func parseStates(states []string) ([]proto.ChatState, error) {
	var out []proto.ChatState
	for _, s := range states {
		switch st := proto.ChatState(strings.ToLower(strings.TrimSpace(s))); st {
		case proto.ChatStateRunning, proto.ChatStateAsleep, proto.ChatStateClosed:
			out = append(out, st)
		case "":
		default:
			return nil, fmt.Errorf("unknown state %q; use running, asleep or closed", s)
		}
	}
	return out, nil
}

// ListChats lists chats on every reachable machine, newest activity first.
func (t *Tools) ListChats(ctx context.Context, project string, states []string) (string, error) {
	if err := t.allow(ActionRead); err != nil {
		return "", err
	}
	want, err := parseStates(states)
	if err != nil {
		return "", err
	}
	live, missing := t.remotes()
	var projectIDs map[string]bool
	if strings.TrimSpace(project) != "" {
		found, err := t.findProjects(ctx, project)
		if err != nil {
			return "", err
		}
		projectIDs = map[string]bool{strings.TrimSpace(project): true}
		for _, f := range found {
			projectIDs[f.project.ID] = true
		}
	}
	var all []proto.Chat
	for _, b := range append([]Backend{t.Local}, live...) {
		list, err := b.ListChats(ctx, chats.Filter{States: want})
		if err != nil {
			if b == t.Local {
				return "", err
			}
			missing = append(missing, b.Machine())
			continue
		}
		for _, c := range list {
			if hidden(c.ProjectID) || !t.allowedProject(b.Machine(), c.ProjectID) || (projectIDs != nil && !projectIDs[c.ProjectID]) {
				continue
			}
			all = append(all, c)
		}
	}
	if len(all) == 0 {
		return "No chats match." + missingNote(missing), nil
	}
	sortByActivity(all)
	var b strings.Builder
	for i, c := range all {
		if i == maxListLines {
			fmt.Fprintf(&b, "…and %d more. Narrow it with a project or a state, or use search_chats.\n", len(all)-maxListLines)
			break
		}
		b.WriteString(t.chatLine(c) + "\n")
		if c.LatestSummary != nil {
			fmt.Fprintf(&b, "    latest summary (%s): %q\n", age(c.LatestSummary.At, time.Now()), clip(flatten(c.LatestSummary.Text), maxListSummaryRunes))
		}
	}
	return strings.TrimRight(b.String(), "\n") + missingNote(missing), nil
}

// SearchChats searches chat names and message text on every reachable
// machine, archived projects included.
func (t *Tools) SearchChats(ctx context.Context, query string) (string, error) {
	if err := t.allow(ActionRead); err != nil {
		return "", err
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("give some text to search for")
	}
	live, missing := t.remotes()
	var hits []proto.ChatSearchHit
	more := false
	for _, b := range append([]Backend{t.Local}, live...) {
		projects, none := t.searchScope(b.Machine())
		if none {
			continue
		}
		got, truncated, err := b.SearchChats(ctx, query, maxSearchLines, projects)
		if err != nil {
			if b == t.Local {
				return "", err
			}
			missing = append(missing, b.Machine())
			continue
		}
		more = more || truncated
		for _, h := range got {
			if !hidden(h.Chat.ProjectID) && t.allowedProject(b.Machine(), h.Chat.ProjectID) {
				hits = append(hits, h)
			}
		}
	}
	if len(hits) == 0 {
		return fmt.Sprintf("No chats match %q.", query) + missingNote(missing), nil
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].MatchedName != hits[j].MatchedName {
			return hits[i].MatchedName
		}
		return hits[i].Chat.LastActiveAt > hits[j].Chat.LastActiveAt
	})
	if len(hits) > maxSearchLines {
		hits, more = hits[:maxSearchLines], true
	}
	var b strings.Builder
	for _, h := range hits {
		b.WriteString(t.chatLine(h.Chat))
		if h.Snippet != "" {
			from := ""
			if h.Source == "summary" {
				from = "in a summary: "
			}
			fmt.Fprintf(&b, "\n    %s%q", from, h.Snippet)
		}
		b.WriteString("\n")
	}
	if more {
		b.WriteString("…more matched than are shown; refine the query to see the rest.\n")
	}
	return strings.TrimRight(b.String(), "\n") + missingNote(missing), nil
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

// ReadChat returns a chat's last messages and, when it is running, the
// tail of its terminal.
func (t *Tools) ReadChat(ctx context.Context, chatID string, messages int) (string, error) {
	if err := t.allow(ActionRead); err != nil {
		return "", err
	}
	b, _, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	switch {
	case messages <= 0:
		messages = defaultReadMessages
	case messages > maxReadMessages:
		messages = maxReadMessages
	}
	resp, err := b.ReadChat(ctx, strings.TrimSpace(chatID), messages)
	if err != nil {
		return "", t.peerErr(b, err)
	}
	var out strings.Builder
	out.WriteString(t.chatLine(resp.Chat) + "\n")
	for i, s := range resp.Summaries {
		if i == 0 {
			out.WriteString("\nSummaries, newest first (written by the chat itself):\n")
		}
		label := "summary"
		if s.Kind == "excerpt" {
			label = "excerpt of the last reply (no summary could be written)"
		}
		fmt.Fprintf(&out, "\n[%s, %s]\n%s\n", label, age(s.At, time.Now()), clip(s.Text, maxMessageRunes))
	}
	if len(resp.Summaries) > 0 {
		out.WriteString("\nLatest messages:\n")
	}
	if len(resp.Messages) == 0 {
		out.WriteString("(no messages to show)\n")
	}
	for _, m := range resp.Messages {
		fmt.Fprintf(&out, "\n%s: %s\n", m.Role, clip(m.Text, maxMessageRunes))
	}
	if strings.TrimSpace(resp.Terminal) != "" {
		fmt.Fprintf(&out, "\nTerminal (latest output):\n%s\n", lastLines(resp.Terminal, terminalTailLines))
	}
	if resp.Question != nil {
		writeQuestion(&out, resp.Question)
	}
	return strings.TrimRight(out.String(), "\n"), nil
}

// writeQuestion shows a chat's open question so the orchestrator can match
// what the user said to an option.
func writeQuestion(out *strings.Builder, q *proto.ChatQuestion) {
	fmt.Fprintf(out, "\nOpen question (question_id %s), written by the chat. Answer it with answer_question, only with what the user said:\n", q.QuestionID)
	for i, it := range q.Questions {
		kind := "one answer"
		if it.MultiSelect {
			kind = "several answers"
		}
		fmt.Fprintf(out, "%d. [%s] %s (%s)\n", i+1, it.Header, it.Question, kind)
		for j, o := range it.Options {
			if o.Description != "" {
				fmt.Fprintf(out, "   %d. %s: %s\n", j+1, o.Label, o.Description)
			} else {
				fmt.Fprintf(out, "   %d. %s\n", j+1, o.Label)
			}
		}
		if !it.MultiSelect {
			out.WriteString("   Other: free text allowed\n")
		}
	}
}

// AnswerQuestion answers a chat's open AskUserQuestion with what the user
// said. A permission prompt is never answered: the daemon refuses it.
func (t *Tools) AnswerQuestion(ctx context.Context, chatID, questionID string, answers []proto.ChatAnswer) (string, error) {
	if err := t.allow(ActionSend); err != nil {
		return "", err
	}
	if strings.TrimSpace(questionID) == "" || len(answers) == 0 {
		return "", errors.New("question_id and one answer per question are required: read_chat shows the open question")
	}
	b, c, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	got, err := b.Answer(ctx, proto.ChatAnswerRequest{
		ChatID: c.ID, QuestionID: strings.TrimSpace(questionID), Answers: answers,
		Orchestrator: t.Orchestrator, OrchestratorMachine: t.Local.Machine(),
	})
	if err != nil {
		if b.Machine() != t.Local.Machine() && strings.Contains(err.Error(), "operation not allowed") {
			return "", fmt.Errorf("the Reck app on %s cannot answer questions yet: update the Reck app on that Mac", b.Machine())
		}
		return "", t.peerErr(b, err)
	}
	keys := make([]string, 0, len(got))
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out strings.Builder
	fmt.Fprintf(&out, "Answered the question in %s / %s. Claude Code recorded:", c.ProjectName, c.Name)
	for _, k := range keys {
		fmt.Fprintf(&out, "\n- %q = %q", k, got[k])
	}
	out.WriteString("\nIf the user added notes, send them now with send_message.")
	return out.String(), nil
}

// OpenChat starts a new Claude chat in a project, optionally with a first
// message, and puts it in the Orchestrate view.
func (t *Tools) OpenChat(ctx context.Context, machine, project, name, firstMessage string, start proto.ChatStart) (string, error) {
	if err := t.allow(ActionOpen); err != nil {
		return "", err
	}
	name = agent.CleanSessionName(name)
	if name == "" {
		return "", errors.New("give the chat a name: 1 to 3 words in kebab-case saying what it is for, such as login-timeout")
	}
	found, err := t.findProjects(ctx, project)
	if err != nil {
		return "", err
	}
	machine = strings.TrimSpace(machine)
	var pick *foundProject
	for i := range found {
		if machine == "" || found[i].backend.Machine() == machine {
			pick = &found[i]
			break
		}
	}
	if pick == nil {
		if machine != "" {
			if _, err := t.backendFor(machine); err != nil {
				return "", err
			}
		}
		return "", fmt.Errorf("no project called %q; see list_projects", project)
	}
	if pick.project.Archived {
		return "", fmt.Errorf("%s is archived. If the user asked for it to be brought back, call unarchive_project first", projectLabel(pick.project))
	}
	var cfg *proto.ChatStartSettings
	if t.ChatStart != nil {
		cfg = t.ChatStart()
	}
	resolved := ResolveChatStart(cfg, pick.project.ID, start)
	paneID, err := pick.backend.CreatePane(ctx, pick.project.ID, name, &resolved)
	if err != nil {
		return "", t.peerErr(pick.backend, err)
	}
	list, err := pick.backend.ListChats(ctx, chats.Filter{ProjectID: pick.project.ID})
	if err != nil {
		return "", t.peerErr(pick.backend, err)
	}
	var created *proto.Chat
	for i := range list {
		if list[i].PaneID == paneID {
			created = &list[i]
			break
		}
	}
	if created == nil {
		return "", errors.New("the chat was started but could not be found afterwards; check list_chats")
	}
	t.View.Place(created.ID)
	text := "Opened a new chat: " + t.chatLine(*created)
	if strings.TrimSpace(firstMessage) == "" {
		return text, nil
	}
	if _, err := pick.backend.Send(ctx, created.ID, firstMessage, t.Orchestrator, false); err != nil {
		if errors.Is(err, chats.ErrNotSubmitted) {
			return text + "\nThe first message was typed but not submitted. " + err.Error(), nil
		}
		return text + "\nThe first message was not sent: " + t.peerErr(pick.backend, err).Error(), nil
	}
	return text + "\nThe first message was sent.", nil
}

// ResumeChat brings a closed chat back. A chat in an archived project has
// its project unarchived first.
func (t *Tools) ResumeChat(ctx context.Context, chatID string) (string, error) {
	if err := t.allow(ActionOpen); err != nil {
		return "", err
	}
	b, c, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	if c.State != proto.ChatStateClosed {
		t.View.Place(c.ID)
		return "That chat is already open: " + t.chatLine(c), nil
	}
	prefix := ""
	if c.Archived {
		if err := b.UnarchiveProject(ctx, c.ProjectID); err != nil {
			return "", t.peerErr(b, err)
		}
		prefix = fmt.Sprintf("%s was unarchived. ", c.ProjectName)
		// Unarchiving restores the project's chats asleep, which may
		// already have brought this one back.
		if _, again, err := t.findChat(ctx, chatID); err == nil && again.State != proto.ChatStateClosed {
			t.View.Place(again.ID)
			return prefix + "The chat is open again: " + t.chatLine(again), nil
		}
	}
	if _, err := b.ResumeChat(ctx, c.ID); err != nil {
		return "", t.peerErr(b, err)
	}
	t.View.Place(c.ID)
	if _, again, err := t.findChat(ctx, chatID); err == nil {
		c = again
	}
	return prefix + "Resumed: " + t.chatLine(c), nil
}

// CloseChat closes a chat's pane. The conversation stays resumable.
func (t *Tools) CloseChat(ctx context.Context, chatID string) (string, error) {
	if err := t.allow(ActionClose); err != nil {
		return "", err
	}
	b, c, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	if c.State == proto.ChatStateClosed || c.PaneID == "" {
		t.View.Remove(c.ID)
		return "That chat is already closed.", nil
	}
	if err := b.ClosePane(ctx, c.ProjectID, c.PaneID); err != nil {
		return "", t.peerErr(b, err)
	}
	t.View.Remove(c.ID)
	return fmt.Sprintf("Closed %s / %s. It can be brought back with resume_chat.", c.ProjectName, c.Name), nil
}

// SendMessage types a message into a chat and submits it, and places the
// chat in this orchestrator's view.
func (t *Tools) SendMessage(ctx context.Context, chatID, text string) (string, error) {
	return t.SendMessageAs(ctx, chatID, text, SendHow{})
}

// SendHow is how send_message sends (#363).
type SendHow struct {
	// Note: the message needs no action. It is left in the chat's inbox,
	// not typed: the chat is not woken or attached.
	Note bool
	// Interrupt stops the chat's running turn first, as Esc does.
	Interrupt bool
}

// SendMessageAs is SendMessage, sent as how says.
func (t *Tools) SendMessageAs(ctx context.Context, chatID, text string, how SendHow) (string, error) {
	if err := t.allow(ActionSend); err != nil {
		return "", err
	}
	if how.Note && how.Interrupt {
		return "", errors.New("a note needs no action, so it cannot interrupt: send a task instead")
	}
	b, c, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	if (how.Note || how.Interrupt) && b.Machine() != t.Local.Machine() {
		return "", errors.New("notes and interrupts are " + errLocalOnly.Error())
	}
	if how.Note {
		// A closed chat finds it once it is resumed: no need to resume it.
		return t.leaveNote(c, text)
	}
	if c.State == proto.ChatStateClosed {
		return "", errors.New("that chat is closed. Call resume_chat first, then send")
	}
	queued, err := b.Send(ctx, c.ID, text, t.Orchestrator, how.Interrupt)
	if err != nil {
		return "", t.peerErr(b, err)
	}
	// Its requests and hand-backs now come here, so it joins this
	// orchestrator's side panel (#283).
	t.View.Place(c.ID)
	target := fmt.Sprintf("%s / %s", c.ProjectName, c.Name)
	switch {
	case queued:
		return fmt.Sprintf("Sent to %s. The chat is mid-turn; your message will reach it at its next pause.", target), nil
	case c.State == proto.ChatStateAsleep:
		return fmt.Sprintf("Sent to %s. It was asleep; it was woken and took the message.", target), nil
	}
	return fmt.Sprintf("Sent to %s.", target), nil
}

// leaveNote leaves text in chat c's inbox as a note from this
// orchestrator (#363).
func (t *Tools) leaveNote(c proto.Chat, text string) (string, error) {
	if t.Inbox == nil {
		return "", errors.New("there is no inbox on this machine")
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("message is empty")
	}
	if _, err := t.Inbox.PostNote(c.ID, t.name(), text); err != nil {
		return "", err
	}
	out := fmt.Sprintf("Left a note for %s / %s. It was not woken or told; it sees the note when it next reads its inbox (read_inbox), or with its next notice.", c.ProjectName, c.Name)
	if c.Kind != proto.PaneKindClaude {
		out += " It is not a Claude chat, so it sees the note only when a later notice is typed in."
	}
	return out, nil
}

// name is this orchestrator's name, for what it leaves in a chat.
func (t *Tools) name() string {
	if t.Orchestrators != nil {
		for _, o := range t.Orchestrators.List() {
			if o.ID == t.Orchestrator && o.Name != "" {
				return "orchestrator " + o.Name
			}
		}
	}
	return "the orchestrator"
}

// AttachChat makes this orchestrator the one a chat reports to and asks,
// without a message (#363).
func (t *Tools) AttachChat(ctx context.Context, chatID string) (string, error) {
	if err := t.allow(ActionSend); err != nil {
		return "", err
	}
	b, c, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	if c.State == proto.ChatStateClosed {
		return "", errors.New("that chat is closed. Call resume_chat first")
	}
	if b.Machine() != t.Local.Machine() {
		return "", errors.New("attach_chat is " + errLocalOnly.Error())
	}
	if err := b.Attach(ctx, c.ID, t.Orchestrator); err != nil {
		return "", err
	}
	t.View.Place(c.ID)
	return fmt.Sprintf("Attached %s / %s: its requests and reports come to you now.", c.ProjectName, c.Name), nil
}

// PlaceChat adds a chat to the Orchestrate view.
func (t *Tools) PlaceChat(ctx context.Context, chatID string) (string, error) {
	if err := t.allow(ActionPlace); err != nil {
		return "", err
	}
	_, c, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	if c.State == proto.ChatStateClosed {
		return "", errors.New("that chat is closed. Call resume_chat first")
	}
	t.View.Place(c.ID)
	return fmt.Sprintf("%s / %s is in the Orchestrate view.", c.ProjectName, c.Name), nil
}

// RemoveChat takes a chat out of the Orchestrate view. The chat itself is
// not touched.
func (t *Tools) RemoveChat(_ context.Context, chatID string) (string, error) {
	if err := t.allow(ActionPlace); err != nil {
		return "", err
	}
	t.View.Remove(strings.TrimSpace(chatID))
	return "Removed from the Orchestrate view. The chat itself is untouched.", nil
}

// ShowChat puts a chat in front of the user on their computer.
func (t *Tools) ShowChat(ctx context.Context, chatID string) (string, error) {
	if err := t.allow(ActionPlace); err != nil {
		return "", err
	}
	_, c, err := t.findChat(ctx, chatID)
	if err != nil {
		return "", err
	}
	if c.State == proto.ChatStateClosed {
		return "", errors.New("that chat is closed. Call resume_chat first, then show it")
	}
	t.View.Show(c.ID)
	return fmt.Sprintf("%s / %s is now in front of the user.", c.ProjectName, c.Name), nil
}

// UnarchiveProject restores an archived project.
func (t *Tools) UnarchiveProject(ctx context.Context, machine, project string) (string, error) {
	if err := t.allow(ActionOpen); err != nil {
		return "", err
	}
	found, err := t.findProjects(ctx, project)
	if err != nil {
		return "", err
	}
	machine = strings.TrimSpace(machine)
	for _, f := range found {
		if machine != "" && f.backend.Machine() != machine {
			continue
		}
		if !f.project.Archived {
			return projectLabel(f.project) + " is not archived.", nil
		}
		if err := f.backend.UnarchiveProject(ctx, f.project.ID); err != nil {
			return "", t.peerErr(f.backend, err)
		}
		return projectLabel(f.project) + " is unarchived. Its chats are back, asleep until used.", nil
	}
	return "", fmt.Errorf("no project called %q; see list_projects", project)
}

// maxListSummaryRunes is how much of a chat's latest summary list_chats shows.
const maxListSummaryRunes = 240
