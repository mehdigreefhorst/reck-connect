package pty

import (
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Changing a chat's model and effort after it started (issue #347).
//
// Typing /model or /effort into the chat would do it, but Claude Code
// saves both as the default of every new session. So the choice is stored
// with the chat (LaunchSpec.Choice) and an idle chat is restarted in place
// on the same conversation, the way a sleep and wake does. A sleeping or
// closed chat takes the choice on its next start.

const (
	// chatModelBudget bounds one change, inside the 14 s a satellite gives
	// a relayed call: stopping, making room (2 s at most) and starting,
	// with what is left for the agent to report in.
	chatModelBudget      = 12 * time.Second
	chatModelStopTimeout = 5 * time.Second
	// chatModelCheckLimit: checks slower than this leave no time to restart.
	chatModelCheckLimit = 4 * time.Second
	// chatModelDraftWindow: text typed this recently is being written.
	chatModelDraftWindow = 60 * time.Second
	// chatModelQuiet: input this recent may be a prompt whose hook has not
	// arrived yet; output this recent, with the agent's state unknown, may
	// be a turn.
	chatModelQuiet = 5 * time.Second
)

// ErrModelNotChanged wraps every refusal of SetChatModel: the chat is as it
// was, and the message says why.
var ErrModelNotChanged = errors.New("the model and effort were not changed")

func notChanged(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrModelNotChanged}, a...)...)
}

// chatModelPlan is how a chat starts now, and how with the change.
type chatModelPlan struct {
	before, after proto.ChatModel
	// old and choice are the stored choices before and with it; base is
	// the launch record for a row that has none.
	old, choice *sessions.ModelChoice
	base        *sessions.LaunchSpec
	// oldArgv and argv are the command lines before and with it.
	oldArgv, argv []string
	cwd           string
}

// SetChatModel changes the model and/or effort of Claude session sessionID
// of the project. Values must have been validated (ValidateChatStart).
func (m *Manager) SetChatModel(projectID, sessionID string, req proto.ChatModelRequest) (proto.ChatModelResponse, error) {
	deadline := time.Now().Add(chatModelBudget)
	done, ok := m.beginChatModel(sessionID)
	if !ok {
		return proto.ChatModelResponse{}, notChanged("another change to this chat is under way")
	}
	defer done()
	pane, starting := m.paneOfSession(sessionID)
	if starting {
		return proto.ChatModelResponse{}, notChanged("the chat is starting; try again in a moment")
	}
	plan, err := m.planChatModel(projectID, sessionID, req)
	if err != nil {
		return proto.ChatModelResponse{}, err
	}
	res := proto.ChatModelResponse{Before: plan.before, After: plan.after}
	if plan.before == plan.after {
		res.Status = proto.ChatModelUnchanged
		return res, nil
	}
	if pane != nil && pane.State() == proto.PaneStateRunning {
		return m.restartWithModel(pane, sessionID, plan, req.Anyway, deadline, res)
	}
	if err := m.storeChoice(projectID, sessionID, plan.choice, plan.base); err != nil {
		return res, err
	}
	// Started meanwhile, from the row before or after the change: report
	// what it runs instead of promising a next start.
	now, starting := m.paneOfSession(sessionID)
	for starting && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		now, starting = m.paneOfSession(sessionID)
	}
	if now != nil && now.State() == proto.PaneStateRunning {
		return m.confirmModel(now, sessionID, plan, deadline, res)
	}
	res.Status = proto.ChatModelNextStart
	return res, nil
}

// beginChatModel claims the session for one change.
func (m *Manager) beginChatModel(sessionID string) (done func(), ok bool) {
	m.chatModelMu.Lock()
	defer m.chatModelMu.Unlock()
	if m.chatModelBusy[sessionID] {
		return nil, false
	}
	if m.chatModelBusy == nil {
		m.chatModelBusy = map[string]bool{}
	}
	m.chatModelBusy[sessionID] = true
	return func() {
		m.chatModelMu.Lock()
		defer m.chatModelMu.Unlock()
		delete(m.chatModelBusy, sessionID)
	}, true
}

// paneOfSession returns the pane that runs (or sleeps on) the session, nil
// when closed; starting says a resume or a wake is under way.
func (m *Manager) paneOfSession(sessionID string) (pane *Pane, starting bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.byID {
		if id, _ := p.CurrentSession(); p.Kind == proto.PaneKindClaude && id == sessionID {
			return p, p.Waking()
		}
	}
	return nil, m.reservedSlots["session:"+sessionID]
}

// planChatModel works out the chat's settings with and without the change,
// from the very command line it would start with.
func (m *Manager) planChatModel(projectID, sessionID string, req proto.ChatModelRequest) (chatModelPlan, error) {
	if m.sessions == nil {
		return chatModelPlan{}, errors.New("session index unavailable")
	}
	m.mu.RLock()
	proj, ok := m.projects[projectID]
	m.mu.RUnlock()
	if !ok {
		return chatModelPlan{}, errors.New("project not found")
	}
	entry, found, err := m.sessions.Get(projectID, sessionID)
	if err != nil {
		return chatModelPlan{}, fmt.Errorf("sessions lookup: %w", err)
	}
	if !found {
		return chatModelPlan{}, notChanged("the chat has no stored session")
	}
	out := chatModelPlan{base: m.recordedLaunchFor(projectID, proto.PaneKindClaude, &entry)}
	if out.base == nil {
		out.base = &sessions.LaunchSpec{}
	}
	out.old = out.base.Choice
	entry, empty, err := m.resolveClaudeResume(proj.Cwd, entry)
	if err != nil {
		return chatModelPlan{}, notChanged("the chat could not be started again: %v", err)
	}
	now, _, err := m.claudeResumePlan(proj, entry, empty)
	if err != nil {
		return chatModelPlan{}, notChanged("the chat could not be started again: %v", err)
	}
	out.before.Model, out.before.Effort = agent.ModelArgs(now.Argv)

	out.oldArgv = now.Argv
	out.choice = nextChoice(out.old, req, out.before)
	entry.Launch = out.base.Clone()
	entry.Launch.Choice = out.choice
	then, _, err := m.claudeResumePlan(proj, entry, empty)
	if err != nil {
		return chatModelPlan{}, notChanged("the chat could not be started again: %v", err)
	}
	out.after.Model, out.after.Effort = agent.ModelArgs(then.Argv)
	if (req.Model != "" && out.after.Model != req.Model) || (req.Effort != "" && out.after.Effort != req.Effort) {
		return chatModelPlan{}, notChanged("this chat's own launch settings fix them")
	}
	out.argv, out.cwd = then.Argv, then.Cwd
	if out.cwd == "" {
		out.cwd = proj.Cwd
	}
	return out, nil
}

// nextChoice is the choice after req. A field chosen earlier and not asked
// for now keeps the value in force, which a later /model may have changed.
func nextChoice(prev *sessions.ModelChoice, req proto.ChatModelRequest, inForce proto.ChatModel) *sessions.ModelChoice {
	c := &sessions.ModelChoice{Model: req.Model, Effort: req.Effort, At: time.Now().UTC()}
	if prev != nil && c.Model == "" && prev.Model != "" {
		c.Model = inForce.Model
	}
	if prev != nil && c.Effort == "" && prev.Effort != "" {
		c.Effort = inForce.Effort
	}
	return c
}

func (m *Manager) storeChoice(projectID, sessionID string, c *sessions.ModelChoice, base *sessions.LaunchSpec) error {
	if err := m.sessions.SetModelChoice(projectID, sessionID, c, base); err != nil {
		return fmt.Errorf("store the chat's model: %w", err)
	}
	return nil
}

func (m *Manager) takeBackChoice(projectID, sessionID string, plan chatModelPlan) {
	if err := m.storeChoice(projectID, sessionID, plan.old, plan.base); err != nil {
		slog.Warn("chat model: could not take back a choice", "project", projectID, "session", shortSessionID(sessionID), "err", err)
	}
}

// restartWithModel restarts an idle chat in place with plan's settings.
func (m *Manager) restartWithModel(p *Pane, sessionID string, plan chatModelPlan, anyway bool, deadline time.Time, res proto.ChatModelResponse) (proto.ChatModelResponse, error) {
	measured := time.Now()
	if why := m.cannotRestart(p, sessionID, plan, anyway); why != "" {
		return res, notChanged("%s", why)
	}
	if time.Until(deadline) < chatModelBudget-chatModelCheckLimit {
		return res, notChanged("the machine is too busy to restart the chat now; try again")
	}
	// Stored and armed before the stop: input typed during it wakes the
	// chat by itself, and must find both.
	if err := m.storeChoice(p.ProjectID, sessionID, plan.choice, plan.base); err != nil {
		return res, err
	}
	p.setModelFallback(plan.oldArgv)
	defer p.setModelFallback(nil)
	if err := p.hibernateQuietIfQuietSince(chatModelStopTimeout, measured); err != nil {
		if !errors.Is(err, ErrHibernateTimeout) {
			m.takeBackChoice(p.ProjectID, sessionID, plan)
			return res, notChanged("%v", err)
		}
		if !p.giveUpQuietSleep() {
			// It still lands asleep, and then starts with the new choice.
			res.Status = proto.ChatModelNextStart
			return res, nil
		}
	}
	m.markAsleep(p, proto.SleepRecord{SleptAt: time.Now().UTC(), Reason: proto.SleepReasonOther})
	p.mu.Lock()
	p.upgradeWake = proto.SleepReasonOther
	p.mu.Unlock()
	err := m.WakePane(p.ID)
	p.takeUpgradeWake()
	if err != nil {
		return res, fmt.Errorf("the chat is stopped and did not start again; its next input tries once more: %w", err)
	}
	return m.confirmModel(p, sessionID, plan, deadline, res)
}

// confirmModel waits for the restarted chat and checks it runs with plan's
// settings; if not, the choice is taken back.
func (m *Manager) confirmModel(p *Pane, sessionID string, plan chatModelPlan, deadline time.Time, res proto.ChatModelResponse) (proto.ChatModelResponse, error) {
	up, fellBack := m.awaitRestart(p, deadline)
	if fellBack {
		m.takeBackChoice(p.ProjectID, sessionID, plan)
		return res, notChanged("Claude would not start with %s, so the chat was started again as it was", modelWords(plan.after))
	}
	if p.State() != proto.PaneStateRunning {
		m.takeBackChoice(p.ProjectID, sessionID, plan)
		return res, fmt.Errorf("the chat stopped right after it was restarted with %s; resume it to go on as it was", modelWords(plan.after))
	}
	if model, effort := agent.ModelArgs(p.LaunchArgv()); model != plan.after.Model || effort != plan.after.Effort {
		m.takeBackChoice(p.ProjectID, sessionID, plan)
		return res, notChanged("the chat came back with other settings; try again")
	}
	slog.Info("chat model changed", "pane", p.ID, "project", p.ProjectID, "session", shortSessionID(sessionID),
		"model", plan.after.Model, "effort", plan.after.Effort, "from_model", plan.before.Model, "from_effort", plan.before.Effort)
	res.Status, res.Ready = proto.ChatModelApplied, up
	return res, nil
}

func (p *Pane) setModelFallback(argv []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.modelFallback = argv
}

// withModelFallback makes a restart during a model change fall back to how
// the chat started before it, a chat without messages included.
func (p *Pane) withModelFallback(plan agent.SpawnPlan) agent.SpawnPlan {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.modelFallback) == 0 {
		return plan
	}
	plan.FallbackArgv = p.modelFallback
	model, effort := agent.ModelArgs(plan.Argv)
	plan.SessionOverride = []string{modelWords(proto.ChatModel{Model: model, Effort: effort})}
	return plan
}

func modelWords(c proto.ChatModel) string {
	var out []string
	if c.Model != "" {
		out = append(out, "model "+c.Model)
	}
	if c.Effort != "" {
		out = append(out, "effort "+c.Effort)
	}
	return strings.Join(out, ", ")
}

// awaitRestart waits for the restarted agent to report in, bounded.
func (m *Manager) awaitRestart(p *Pane, deadline time.Time) (up, fellBack bool) {
	if m.chatModelWait > 0 {
		deadline = time.Now().Add(m.chatModelWait)
	}
	for ; time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if p.resumeFellBack() {
			return false, true
		}
		if p.State() != proto.PaneStateRunning {
			return false, false
		}
		if p.ReadyForInput() {
			return true, false
		}
	}
	return false, p.resumeFellBack()
}

// cannotRestart says why the chat is not restarted now; "" when it can be.
func (m *Manager) cannotRestart(p *Pane, sessionID string, plan chatModelPlan, anyway bool) string {
	if why := chatIsBusy(p, sessionID); why != "" {
		return why
	}
	if _, ok := sessions.FindTranscript(m.claudeProjectsDirOrDefault(), plan.cwd, sessionID); !ok {
		return "the chat has no messages yet, so it cannot be restarted; open a new chat with the model instead, or try again after its first message"
	}
	if anyway {
		return ""
	}
	if why := m.lostByRestart(p, sessionID, plan); why != "" {
		return "the chat has to restart for this, and that would lose something: " + why + ". Ask the user; with their yes, call again with anyway set"
	}
	return ""
}

// chatIsBusy says why the chat cannot be stopped now; "" when it can.
func chatIsBusy(p *Pane, sessionID string) string {
	if sid, _ := p.CurrentSession(); sid != sessionID {
		return "the chat moved to another conversation; list the chats again"
	}
	if p.HasOpenPrompt() || p.AgentState() == proto.AgentStateAttention {
		return "the chat waits on a question or permission prompt; try again once it is answered"
	}
	if p.AgentState() == proto.AgentStateWorking {
		return "the chat is in the middle of a turn; try again when it has finished"
	}
	if p.Waking() || !p.ReadyForInput() {
		return "the chat is still starting; try again in a moment"
	}
	if in := p.LastInputAt(); !in.IsZero() && time.Since(in) < chatModelQuiet {
		return "the chat was used a moment ago; try again in a few seconds"
	}
	if p.AgentState() == proto.AgentStateUnknown && time.Since(p.LastOutputAt()) < chatModelQuiet {
		return "the chat may be in the middle of a turn; try again in a few seconds"
	}
	if at, typed := p.UnsubmittedInputAt(); typed && time.Since(at) < chatModelDraftWindow {
		return "the user is typing in the chat; try again once they have sent or cleared it"
	}
	return ""
}

// lostByRestart says what a restart would end or reset; "" for nothing.
func (m *Manager) lostByRestart(p *Pane, sessionID string, plan chatModelPlan) string {
	if _, typed := p.UnsubmittedInputAt(); typed {
		return "text typed into it is not sent yet"
	}
	scan, why := m.upgradeSessionScan(upgradeCandidate{pane: p, session: sessionID})
	if why != "" {
		return why
	}
	if why := scan.lost(launchPermissionMode(plan.argv, filepath.Dir(m.claudeProjectsDirOrDefault()), plan.cwd)); why != "" {
		return why
	}
	claude, ok := p.Pid()
	if !ok {
		return ""
	}
	jobs, err := m.runningJobs(p, claude, scan)
	if err != nil {
		return "cannot tell whether something runs in it: " + err.Error()
	}
	if len(jobs) > 0 {
		return "something besides Claude runs in it: " + strings.Join(jobs, ", ")
	}
	return ""
}

// runningJobs names what runs in the chat besides Claude and its helpers.
// Without Linux's process details, that is every shell right below Claude
// (its Bash tool, a background command).
func (m *Manager) runningJobs(p *Pane, claude int, scan sessionScan) ([]string, error) {
	_, holderPid, scoped, onHolder := p.holderInfo()
	if !onHolder || holderUpgradeGOOS != "linux" {
		out, err := exec.Command("ps", "-axo", "pid=,ppid=,comm=").Output()
		if err != nil {
			return nil, fmt.Errorf("ps: %w", err)
		}
		return shellsBelow(string(out), claude), nil
	}
	read := m.holderUp.procs
	if read == nil {
		read = readChatProcs
	}
	snap, err := read(holderPid, scoped)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, j := range chatJobsWithin(snap, holderPid, claude, m.helperWindow(p, scan)) {
		out = append(out, fmt.Sprintf("%s[%d]", j.Comm, j.Pid))
	}
	return out, nil
}

// shellsBelow lists the shells whose parent is pid, from "pid ppid comm"
// lines.
func shellsBelow(ps string, pid int) []string {
	var out []string
	for _, line := range strings.Split(ps, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || f[1] != strconv.Itoa(pid) {
			continue
		}
		if name := strings.TrimPrefix(filepath.Base(f[2]), "-"); shellComms[name] {
			out = append(out, name+"["+f[0]+"]")
		}
	}
	return out
}
