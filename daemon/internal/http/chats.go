package http

// Chat routes: a daemon's Claude and Codex conversations as one list.
// Served by every daemon, station and local alike; the orchestrator and
// the satellite's Orchestrate view read them.

import (
	"errors"
	nethttp "net/http"
	"strconv"
	"strings"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// machineID is this daemon's name in chat ids.
func (s *Server) machineID() string {
	if s.Machine != "" {
		return s.Machine
	}
	return "station"
}

func (s *Server) chatLister() *chats.Lister {
	l := chats.NewManagerLister(s.Manager, s.machineID())
	if s.Summaries != nil {
		l.Summaries = s.Summaries
	}
	return l
}

func parseChatStates(raw string) ([]proto.ChatState, bool) {
	if raw == "" {
		return nil, true
	}
	var out []proto.ChatState
	for _, part := range strings.Split(raw, ",") {
		switch st := proto.ChatState(strings.TrimSpace(part)); st {
		case proto.ChatStateRunning, proto.ChatStateAsleep, proto.ChatStateClosed:
			out = append(out, st)
		default:
			return nil, false
		}
	}
	return out, true
}

// handleChats serves GET /chats?project_id=&state=a,b&awake=1.
func (s *Server) handleChats(w nethttp.ResponseWriter, r *nethttp.Request) {
	q := r.URL.Query()
	states, ok := parseChatStates(q.Get("state"))
	if !ok {
		nethttp.Error(w, "state must be a comma list of running, asleep, closed", nethttp.StatusBadRequest)
		return
	}
	list, err := s.chatLister().List(chats.Filter{
		ProjectID: q.Get("project_id"),
		States:    states,
		AwakeOnly: q.Get("awake") == "1",
	})
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []proto.Chat{}
	}
	s.attachChatArtifacts(list)
	writeJSON(w, proto.ChatsListResponse{Chats: list})
}

// writeChatError maps a chat lookup or delivery error to a response: 404
// unknown chat, 400 malformed id or another machine's chat, 409 for a
// chat that cannot take the action in its current state.
func writeChatError(w nethttp.ResponseWriter, err error) {
	switch {
	case errors.Is(err, chats.ErrNotFound):
		nethttp.Error(w, "chat not found", nethttp.StatusNotFound)
	case errors.Is(err, chats.ErrOtherMachine):
		nethttp.Error(w, "chat belongs to another machine", nethttp.StatusBadRequest)
	case errors.Is(err, chats.ErrChatClosed), errors.Is(err, chats.ErrChatNeedsUser),
		errors.Is(err, chats.ErrCodexBusy), errors.Is(err, chats.ErrChatNotReady),
		errors.Is(err, chats.ErrChatHasDraft), errors.Is(err, chats.ErrNotSubmitted),
		errors.Is(err, chats.ErrChatBusy):
		nethttp.Error(w, err.Error(), nethttp.StatusConflict)
	case errors.Is(err, pty.ErrModelNotChanged):
		nethttp.Error(w, err.Error(), nethttp.StatusConflict)
	case errors.Is(err, chats.ErrBadAnswer), errors.Is(err, chats.ErrBadModel):
		nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
	case errors.Is(err, chats.ErrQuestionChanged), errors.Is(err, chats.ErrPermissionPrompt):
		nethttp.Error(w, err.Error(), nethttp.StatusConflict)
	case errors.Is(err, chats.ErrNoQuestion):
		nethttp.Error(w, err.Error(), nethttp.StatusNotFound)
	case errors.Is(err, chats.ErrAnswerInterrupted), errors.Is(err, chats.ErrAnswerNotConfirmed):
		nethttp.Error(w, err.Error(), nethttp.StatusBadGateway)
	case errors.Is(err, chats.ErrMalformedID):
		nethttp.Error(w, "malformed chat id", nethttp.StatusBadRequest)
	default:
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
	}
}

// handleChatRead serves GET /chats/read?chat=<id>&messages=<n>.
func (s *Server) handleChatRead(w nethttp.ResponseWriter, r *nethttp.Request) {
	q := r.URL.Query()
	n := chats.DefaultReadMessages
	if raw := q.Get("messages"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			nethttp.Error(w, "messages must be a positive integer", nethttp.StatusBadRequest)
			return
		}
		n = min(parsed, chats.MaxReadMessages)
	}
	out, err := chats.Read(s.Manager, s.chatLister(), q.Get("chat"), n)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, out)
}

// handleChatSearch serves GET /chats/search?q=<text>&limit=<n>[&project=<id>...].
// Given projects, only their chats are searched.
func (s *Server) handleChatSearch(w nethttp.ResponseWriter, r *nethttp.Request) {
	q := r.URL.Query()
	limit := 0
	if raw := q.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			nethttp.Error(w, "limit must be a positive integer", nethttp.StatusBadRequest)
			return
		}
		limit = parsed
	}
	if strings.TrimSpace(q.Get("q")) == "" {
		nethttp.Error(w, "q is required", nethttp.StatusBadRequest)
		return
	}
	var projects []string
	if ids, ok := q["project"]; ok {
		if len(ids) > orchestrator.MaxPermissionProjects {
			nethttp.Error(w, "too many projects", nethttp.StatusBadRequest)
			return
		}
		for _, id := range ids {
			if config.ValidateProjectID(id) != nil {
				nethttp.Error(w, "invalid project id", nethttp.StatusBadRequest)
				return
			}
		}
		projects = ids
	}
	hits, truncated, err := s.chatLister().SearchIn(r.Context(), q.Get("q"), limit, projects)
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusInternalServerError)
		return
	}
	writeJSON(w, proto.ChatSearchResponse{Hits: hits, Truncated: truncated})
}

// handleChatReports serves GET /chats/reports?after=<seq>.
func (s *Server) handleChatReports(w nethttp.ResponseWriter, r *nethttp.Request) {
	after := uint64(0)
	if raw := r.URL.Query().Get("after"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			nethttp.Error(w, "after must be a non-negative integer", nethttp.StatusBadRequest)
			return
		}
		after = n
	}
	if s.Reports == nil {
		writeJSON(w, proto.ChatReportsResponse{Reports: []proto.ChatReport{}})
		return
	}
	writeJSON(w, proto.ChatReportsResponse{Epoch: s.Reports.Epoch(), Reports: s.Reports.After(after)})
}

// handleChatSend serves POST /chats/send.
func (s *Server) handleChatSend(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ChatSendRequest
	if err := decodeJSONBody(w, r, maxPaneInputBytes, &req); err != nil {
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		nethttp.Error(w, "text is required", nethttp.StatusBadRequest)
		return
	}
	if !orchestrator.ValidID(req.Orchestrator) {
		nethttp.Error(w, "orchestrator is not an orchestrator id", nethttp.StatusBadRequest)
		return
	}
	if !orchestrator.ValidMachine(req.OrchestratorMachine) {
		nethttp.Error(w, "orchestrator_machine is not a machine id", nethttp.StatusBadRequest)
		return
	}
	sender := pty.Sender{ID: req.Orchestrator, Machine: req.OrchestratorMachine}
	queued, err := chats.Send(s.Manager, s.chatLister(), req.ChatID, req.Text, chats.SendOptions{Orchestrator: sender})
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, proto.ChatSendResponse{Queued: queued})
}

// handleChatAnswer serves POST /chats/question/answer: the orchestrator
// answers a chat's open AskUserQuestion (never a permission prompt). See
// chats.AnswerQuestion.
func (s *Server) handleChatAnswer(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ChatAnswerRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if strings.TrimSpace(req.QuestionID) == "" {
		nethttp.Error(w, "question_id is required: read the chat first", nethttp.StatusBadRequest)
		return
	}
	if !orchestrator.ValidID(req.Orchestrator) {
		nethttp.Error(w, "orchestrator is not an orchestrator id", nethttp.StatusBadRequest)
		return
	}
	if !orchestrator.ValidMachine(req.OrchestratorMachine) {
		nethttp.Error(w, "orchestrator_machine is not a machine id", nethttp.StatusBadRequest)
		return
	}
	answers := make([]chats.Answer, len(req.Answers))
	for i, a := range req.Answers {
		answers[i] = chats.Answer{Options: a.Options, Other: a.Other}
	}
	by := pty.Sender{ID: req.Orchestrator, Machine: req.OrchestratorMachine}
	got, err := chats.AnswerQuestion(s.Manager, s.chatLister(), req.ChatID, req.QuestionID, answers, by)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, proto.ChatAnswerResponse{Answers: got})
}

// handleChatModel serves POST /chats/model: change an existing chat's model
// and/or effort. See chats.SetModel.
func (s *Server) handleChatModel(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ChatModelRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	res, err := chats.SetModel(s.Manager, s.chatLister(), req)
	if err != nil {
		writeChatError(w, err)
		return
	}
	writeJSON(w, res)
}

// handleChatOpen serves POST /chats/open.
func (s *Server) handleChatOpen(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ChatOpenRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	if pty.IsHiddenProjectID(req.ProjectID) || !s.Manager.ProjectExists(req.ProjectID) {
		nethttp.Error(w, "project not found", nethttp.StatusNotFound)
		return
	}
	pane, err := s.Manager.OpenClaude(req.ProjectID, req.Name, req.Start)
	if err != nil {
		nethttp.Error(w, err.Error(), nethttp.StatusBadRequest)
		return
	}
	writeJSON(w, proto.CreatePaneResponse{PaneID: pane.ID})
}

// handleChatResume serves POST /chats/resume.
func (s *Server) handleChatResume(w nethttp.ResponseWriter, r *nethttp.Request) {
	var req proto.ChatResumeRequest
	if err := decodeJSONBody(w, r, maxJSONBody, &req); err != nil {
		return
	}
	chat, err := s.chatLister().Find(req.ChatID)
	if err != nil {
		writeChatError(w, err)
		return
	}
	if pty.IsHiddenProjectID(chat.ProjectID) {
		// The orchestrator's chats are addressable, but only its
		// controller opens and resumes them.
		nethttp.Error(w, "the orchestrator's chats are resumed by Reck, not through this route", nethttp.StatusForbidden)
		return
	}
	if chat.State != proto.ChatStateClosed || chat.SessionID == "" {
		nethttp.Error(w, "that chat is already open", nethttp.StatusConflict)
		return
	}
	pane, err := s.Manager.ResumeSession(chat.ProjectID, chat.SessionID)
	if err != nil {
		status := nethttp.StatusBadRequest
		if errors.Is(err, pty.ErrSessionAlreadyLive) || errors.Is(err, pty.ErrResumeWorktreeGone) {
			status = nethttp.StatusConflict
		}
		nethttp.Error(w, err.Error(), status)
		return
	}
	writeJSON(w, proto.CreatePaneResponse{PaneID: pane.ID})
}
