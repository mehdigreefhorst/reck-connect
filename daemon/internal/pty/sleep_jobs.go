package pty

import (
	"bufio"
	"bytes"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// What runs in a chat besides Claude, for the memory rule
// (memory_sleep.go). A sleep ends all of it, so a chat with a job stays
// awake. The one process that is not a job is Reck's own channel helper
// ("reck-stationd channel", ops/claude-plugin): every chat has one, it
// holds nothing of its own, and a woken chat starts a new one.

// channelHelpers returns the pids of the channel helpers right below the
// agent process claude, from processTable output. A path with a space in
// it is not recognised, which only keeps that chat awake.
func channelHelpers(psOutput []byte, claude int) map[int]bool {
	helpers := map[int]bool{}
	sc := newTableScanner(psOutput)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) != 5 || f[1] != strconv.Itoa(claude) {
			continue
		}
		if filepath.Base(f[3]) != "reck-stationd" || f[4] != "channel" {
			continue
		}
		if pid, err := strconv.Atoi(f[0]); err == nil {
			helpers[pid] = true
		}
	}
	return helpers
}

// countJobs is how many processes run below claude, its channel helper
// left out. What runs below the helper does count.
func countJobs(psOutput []byte, claude int) (int, error) {
	n, err := countDescendants(psOutput, claude)
	if err != nil {
		return 0, err
	}
	return n - len(channelHelpers(psOutput, claude)), nil
}

// jobsInChat is how many jobs run in the pane's chat; -1 when that can't
// be read. On a pane holder every process of the chat's scope counts,
// also one that left Claude's process tree (a sleep stops the scope), and
// Claude's other MCP servers don't, by the holder upgrade's rule
// (holder_upgrade_procs.go).
func (m *Manager) jobsInChat(p *Pane, claude int, table []byte, scan sessionScan) int {
	if table == nil {
		return -1
	}
	_, holderPid, scoped, onHolder := p.holderInfo()
	if !onHolder || holderUpgradeGOOS != "linux" {
		n, err := countJobs(table, claude)
		if err != nil {
			return -1
		}
		return n
	}
	read := m.holderUp.procs
	if read == nil {
		read = readChatProcs
	}
	snap, err := read(holderPid, scoped)
	if err != nil {
		return -1
	}
	if _, ok := snap.Procs[claude]; !ok {
		return -1
	}
	helpers := channelHelpers(table, claude)
	n := 0
	for _, j := range chatJobsWithin(snap, holderPid, claude, m.helperWindow(p, scan)) {
		if !helpers[j.Pid] {
			n++
		}
	}
	return n
}

// sleepScan reads what this run of Claude left in its transcript. A chat
// without a transcript has not been used: nothing to lose.
func (m *Manager) sleepScan(p *Pane) (sessionScan, error) {
	sid, _ := p.CurrentSession()
	path, ok := m.TranscriptPath(p.ProjectID, sid)
	if !ok {
		if !p.firstPrompt().IsZero() {
			return sessionScan{}, errors.New("transcript not found")
		}
		return sessionScan{}, nil
	}
	return m.holderUp.scans.scan(path, p.StartedAt(), time.Now())
}

// sleepHold says why the chat may not be put to sleep; "" when it may.
// The costly checks (transcript, processes) only run for a chat that
// nothing else holds. The reasons are few and fixed: they are counted in
// the log.
func (m *Manager) sleepHold(p *Pane, claude int, activity time.Time, table []byte) string {
	sig := IdleSignals{
		Kind:         p.Kind,
		State:        p.State(),
		AgentState:   p.AgentState(),
		KeepAwake:    m.PaneKeepAwake(p),
		LastActivity: activity,
	}
	switch {
	case sig.KeepAwake:
		return "kept_awake"
	case !ShouldHibernate(sig):
		return "busy"
	case p.HasOpenPrompt():
		return "open_prompt"
	case p.hasDraft(time.Now()):
		return "unsent_text"
	}
	scan, err := m.sleepScan(p)
	if err != nil {
		return "transcript_unreadable"
	}
	if scan.why != "" {
		// A cron job or a /loop wakeup that lives only in this process.
		return "scheduled_work"
	}
	sig.ChildCount = m.jobsInChat(p, claude, table, scan)
	if !ShouldHibernate(sig) {
		return "running_job"
	}
	return ""
}

// recheckSleep repeats the checks right before a planned stop: chats stop
// one after another, so the plan can be tens of seconds old, and a notice
// through the channel starts a turn without any input to the pane.
func (m *Manager) recheckSleep(paneID string, measured time.Time) error {
	p, ok := m.PaneByID(paneID)
	if !ok {
		return errors.New("pane not found")
	}
	pid, running := p.Pid()
	if !running {
		return errors.New("not running")
	}
	table, err := processTable()
	if err != nil {
		return err
	}
	activity := m.lastActivity(p)
	if activity.After(measured) {
		return errors.New("used since it was picked")
	}
	if why := m.sleepHold(p, pid, activity, table); why != "" {
		return errors.New("no longer idle: " + why)
	}
	return nil
}

// newTableScanner reads processTable output line by line. Command lines
// can be longer than a Scanner's default limit, which would end the scan
// early and hide processes.
func newTableScanner(psOutput []byte) *bufio.Scanner {
	sc := bufio.NewScanner(bytes.NewReader(psOutput))
	sc.Buffer(nil, len(psOutput)+1)
	return sc
}
