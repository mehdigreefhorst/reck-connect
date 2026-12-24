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
	// chatModelStopTimeout and chatModelReadyWait together stay inside the
	// 14 s a satellite gives a relayed call.
	chatModelStopTimeout = 5 * time.Second
	chatModelReadyWait   = 6 * time.Second
	// chatModelDraftWindow: text typed this recently is being written.
	chatModelDraftWindow = 60 * time.Second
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
	// old and launch are the stored launch records before and with it.
	old, launch *sessions.LaunchSpec
	argv        []string
	cwd         string
}

// SetChatModel changes the model and/or effort of Claude session sessionID
// of the project, whose pane is paneID ("" when closed). Values must have
// been validated (ValidateChatStart).
func (m *Manager) SetChatModel(projectID, sessionID, paneID string, req proto.ChatModelRequest) (proto.ChatModelResponse, error) {
	m.chatModelMu.Lock()
	defer m.chatModelMu.Unlock()
	plan, err := m.planChatModel(projectID, sessionID, req)
	if err != nil {
		return proto.ChatModelResponse{}, err
	}
	res := proto.ChatModelResponse{Before: plan.before, After: plan.after}
	if plan.before == plan.after {
		res.Status = proto.ChatModelUnchanged
		return res, nil
	}
	pane, open := m.PaneByID(paneID)
	if open && pane.State() == proto.PaneStateRunning {
		return m.restartWithModel(pane, sessionID, plan, req.Anyway, res)
	}
	if open && (pane.Waking() || !pane.IsHibernated()) {
		return res, notChanged("the chat is starting or stopping; try again in a moment")
	}
	if err := m.storeChoice(projectID, sessionID, plan.launch); err != nil {
		return res, err
	}
	res.Status = proto.ChatModelNextStart
	return res, nil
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
	out := chatModelPlan{old: entry.Launch.Clone()}
	entry, empty, err := m.resolveClaudeResume(proj.Cwd, entry)
	if err != nil {
		return chatModelPlan{}, notChanged("the chat could not be started again: %v", err)
	}
	now, _, err := m.claudeResumePlan(proj, entry, empty)
	if err != nil {
		return chatModelPlan{}, notChanged("the chat could not be started again: %v", err)
	}
	out.before.Model, out.before.Effort = agent.ModelArgs(now.Argv)

	out.launch = m.recordedLaunchFor(projectID, proto.PaneKindClaude, &entry)
	if out.launch == nil {
		out.launch = &sessions.LaunchSpec{}
	}
	out.launch.Choice = nextChoice(out.launch.Choice, req, out.before)
	entry.Launch = out.launch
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

func (m *Manager) storeChoice(projectID, sessionID string, launch *sessions.LaunchSpec) error {
	next := launch.Clone()
	if next.Choice != nil {
		// From now on: what the old process wrote until it stopped is older.
		next.Choice.At = time.Now().UTC()
	}
	if err := m.sessions.SetLaunch(projectID, sessionID, next); err != nil {
		return fmt.Errorf("store the chat's model: %w", err)
	}
	return nil
}

// restartWithModel restarts an idle chat in place with plan's settings.
func (m *Manager) restartWithModel(p *Pane, sessionID string, plan chatModelPlan, anyway bool, res proto.ChatModelResponse) (proto.ChatModelResponse, error) {
	measured := time.Now()
	if why := chatModelBusy(p, sessionID); why != "" {
		return res, notChanged("%s", why)
	}
	if !anyway {
		if why := m.lostByRestart(p, sessionID, plan); why != "" {
			return res, notChanged("the chat has to restart for this, and that would lose something: %s. Ask the user; with their yes, call again with anyway set", why)
		}
	}
	rec := proto.SleepRecord{SleptAt: time.Now().UTC(), Reason: proto.SleepReasonOther}
	if err := p.hibernateQuietIfQuietSince(chatModelStopTimeout, measured); err != nil {
		if !errors.Is(err, ErrHibernateTimeout) {
			return res, notChanged("%v", err)
		}
		if !p.giveUpQuietSleep() {
			// It still lands asleep, and then starts with the new choice.
			if serr := m.storeChoice(p.ProjectID, sessionID, plan.launch); serr != nil {
				return res, serr
			}
			res.Status = proto.ChatModelNextStart
			return res, nil
		}
	}
	m.markAsleep(p, rec)
	storeErr := m.storeChoice(p.ProjectID, sessionID, plan.launch)
	// Woken also when storing failed: then as it was.
	p.mu.Lock()
	p.upgradeWake = proto.SleepReasonOther
	p.mu.Unlock()
	wakeErr := m.WakePane(p.ID)
	p.takeUpgradeWake()
	if err := errors.Join(storeErr, wakeErr); err != nil {
		return res, fmt.Errorf("restart the chat with its new model: %w", err)
	}
	up, fellBack := m.awaitRestart(p)
	if fellBack {
		if err := m.sessions.SetLaunch(p.ProjectID, sessionID, plan.old); err != nil {
			slog.Warn("chat model: could not take back a refused choice", "pane", p.ID, "err", err)
		}
		return res, notChanged("Claude would not start with %s, so the chat was started again with its launch flags", modelWords(plan.after))
	}
	if p.State() != proto.PaneStateRunning {
		return res, fmt.Errorf("the chat stopped right after it was restarted with %s", modelWords(plan.after))
	}
	slog.Info("chat model changed", "pane", p.ID, "project", p.ProjectID, "session", shortSessionID(sessionID),
		"model", plan.after.Model, "effort", plan.after.Effort, "from_model", plan.before.Model, "from_effort", plan.before.Effort)
	res.Status, res.Ready = proto.ChatModelApplied, up
	return res, nil
}

func modelWords(c proto.ChatModel) string {
	return strings.TrimSpace(strings.TrimSpace("model "+c.Model) + " effort " + c.Effort)
}

// awaitRestart waits for the restarted agent to report in, bounded.
func (m *Manager) awaitRestart(p *Pane) (up, fellBack bool) {
	wait := m.chatModelWait
	if wait <= 0 {
		wait = chatModelReadyWait
	}
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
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

// chatModelBusy says why the chat cannot be stopped now; "" when it can.
func chatModelBusy(p *Pane, sessionID string) string {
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
