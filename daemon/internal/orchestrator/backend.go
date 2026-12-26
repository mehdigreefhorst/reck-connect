package orchestrator

import (
	"context"
	"errors"

	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// localBackend is this daemon.
type localBackend struct {
	m *pty.Manager
	l *chats.Lister
}

// NewLocalBackend is the Backend for the daemon the orchestrator runs on.
func NewLocalBackend(m *pty.Manager, l *chats.Lister) Backend { return &localBackend{m: m, l: l} }

func (b *localBackend) Machine() string { return b.l.Machine }

func (b *localBackend) ListChats(_ context.Context, f chats.Filter) ([]proto.Chat, error) {
	return b.l.List(f)
}

func (b *localBackend) SearchChats(ctx context.Context, q string, limit int, projects []string) ([]proto.ChatSearchHit, bool, error) {
	return b.l.SearchIn(ctx, q, limit, projects)
}

func (b *localBackend) ReadChat(_ context.Context, chatID string, n int) (proto.ChatReadResponse, error) {
	return chats.Read(b.m, b.l, chatID, n)
}

func (b *localBackend) ListProjects(context.Context) ([]proto.Project, error) {
	return b.m.Projects(), nil
}

func (b *localBackend) CreatePane(_ context.Context, projectID, name string, start *proto.ChatStart) (string, error) {
	p, err := b.m.OpenClaude(projectID, name, start)
	if err != nil {
		return "", err
	}
	return p.ID, nil
}

func (b *localBackend) ResumeChat(_ context.Context, chatID string) (string, error) {
	machine, projectID, _, sessionID, err := chats.ParseID(chatID)
	if err != nil {
		return "", err
	}
	if machine != b.l.Machine {
		return "", chats.ErrOtherMachine
	}
	if sessionID == "" {
		return "", errors.New("only Claude chats can be resumed")
	}
	p, err := b.m.ResumeSession(projectID, sessionID)
	if err != nil {
		return "", err
	}
	return p.ID, nil
}

func (b *localBackend) ClosePane(_ context.Context, projectID, paneID string) error {
	if pty.IsHiddenProjectID(projectID) {
		return errors.New("internal project")
	}
	return b.m.DeletePane(projectID, paneID)
}

func (b *localBackend) Send(_ context.Context, chatID, text, orch string, interrupt bool) (bool, error) {
	return chats.Send(b.m, b.l, chatID, text, chats.SendOptions{Orchestrator: pty.Sender{ID: orch, Machine: b.l.Machine}, Interrupt: interrupt})
}

func (b *localBackend) Attach(_ context.Context, chatID, orch string) error {
	return chats.Attach(b.m, b.l, chatID, pty.Sender{ID: orch, Machine: b.l.Machine})
}

func (b *localBackend) Answer(_ context.Context, req proto.ChatAnswerRequest) (map[string]string, error) {
	answers := make([]chats.Answer, len(req.Answers))
	for i, a := range req.Answers {
		answers[i] = chats.Answer{Options: a.Options, Other: a.Other}
	}
	return chats.AnswerQuestion(b.m, b.l, req.ChatID, req.QuestionID, answers,
		pty.Sender{ID: req.Orchestrator, Machine: req.OrchestratorMachine})
}

func (b *localBackend) SetModel(_ context.Context, req proto.ChatModelRequest) (proto.ChatModelResponse, error) {
	return chats.SetModel(b.m, b.l, req)
}

func (b *localBackend) UnarchiveProject(_ context.Context, projectID string) error {
	if pty.IsHiddenProjectID(projectID) {
		return errors.New("internal project")
	}
	return b.m.UnarchiveProject(projectID, 0, 0)
}

// peerBackend is the other machine's daemon, reached through the
// satellite that announced it. Every method is one bridge operation.
type peerBackend struct {
	peers   *Peers
	machine string
	// home is this daemon's machine: where the orchestrators sending
	// through this backend run.
	home string
}

// NewPeerBackend is the Backend for a machine reachable through a
// satellite, used by the orchestrators of machine home.
func NewPeerBackend(p *Peers, machine, home string) Backend {
	return &peerBackend{peers: p, machine: machine, home: home}
}

func (b *peerBackend) Machine() string { return b.machine }

func (b *peerBackend) call(ctx context.Context, op string, args, out any) error {
	return b.peers.Call(ctx, b.machine, op, args, out)
}

func (b *peerBackend) ListChats(ctx context.Context, f chats.Filter) ([]proto.Chat, error) {
	var out proto.ChatsListResponse
	err := b.call(ctx, proto.OrchOpChatsList, proto.OrchChatsListArgs{ProjectID: f.ProjectID, States: f.States, AwakeOnly: f.AwakeOnly}, &out)
	return out.Chats, err
}

func (b *peerBackend) SearchChats(ctx context.Context, q string, limit int, projects []string) ([]proto.ChatSearchHit, bool, error) {
	if projects != nil && len(projects) == 0 {
		return []proto.ChatSearchHit{}, false, nil
	}
	var out proto.ChatSearchResponse
	err := b.call(ctx, proto.OrchOpChatsSearch, proto.OrchChatsSearchArgs{Q: q, Limit: limit, Projects: projects}, &out)
	return out.Hits, out.Truncated, err
}

func (b *peerBackend) ReadChat(ctx context.Context, chatID string, n int) (proto.ChatReadResponse, error) {
	var out proto.ChatReadResponse
	err := b.call(ctx, proto.OrchOpChatsRead, proto.OrchChatsReadArgs{ChatID: chatID, Messages: n}, &out)
	return out, err
}

func (b *peerBackend) ListProjects(ctx context.Context) ([]proto.Project, error) {
	var out proto.ProjectsListResponse
	err := b.call(ctx, proto.OrchOpProjectsList, struct{}{}, &out)
	return out.Projects, err
}

func (b *peerBackend) CreatePane(ctx context.Context, projectID, name string, start *proto.ChatStart) (string, error) {
	var out proto.CreatePaneResponse
	err := b.call(ctx, proto.OrchOpPaneCreate, proto.ChatOpenRequest{ProjectID: projectID, Name: name, Start: start}, &out)
	return out.PaneID, err
}

func (b *peerBackend) ResumeChat(ctx context.Context, chatID string) (string, error) {
	var out proto.CreatePaneResponse
	err := b.call(ctx, proto.OrchOpPaneResume, proto.ChatResumeRequest{ChatID: chatID}, &out)
	return out.PaneID, err
}

func (b *peerBackend) ClosePane(ctx context.Context, projectID, paneID string) error {
	return b.call(ctx, proto.OrchOpPaneClose, proto.OrchPaneCloseArgs{ProjectID: projectID, PaneID: paneID}, nil)
}

// errLocalOnly: what the other machine's daemon cannot do yet (#363).
var errLocalOnly = errors.New("only for chats on this machine for now; the other machine's daemon has no such call yet")

func (b *peerBackend) Attach(context.Context, string, string) error { return errLocalOnly }

func (b *peerBackend) Send(ctx context.Context, chatID, text, orch string, interrupt bool) (bool, error) {
	if interrupt {
		return false, errLocalOnly
	}
	var out proto.ChatSendResponse
	b.peers.noteSender(chatID, orch)
	req := proto.ChatSendRequest{ChatID: chatID, Text: text, Orchestrator: orch, OrchestratorMachine: b.home}
	err := b.call(ctx, proto.OrchOpPaneInput, req, &out)
	return out.Queued, err
}

func (b *peerBackend) Answer(ctx context.Context, req proto.ChatAnswerRequest) (map[string]string, error) {
	var out proto.ChatAnswerResponse
	req.OrchestratorMachine = b.home
	err := b.call(ctx, proto.OrchOpQuestionAnswer, req, &out)
	return out.Answers, err
}

func (b *peerBackend) SetModel(ctx context.Context, req proto.ChatModelRequest) (proto.ChatModelResponse, error) {
	var out proto.ChatModelResponse
	err := b.call(ctx, proto.OrchOpChatModel, req, &out)
	return out, err
}

func (b *peerBackend) UnarchiveProject(ctx context.Context, projectID string) error {
	return b.call(ctx, proto.OrchOpProjectUnarchive, proto.OrchProjectArgs{ProjectID: projectID}, nil)
}
