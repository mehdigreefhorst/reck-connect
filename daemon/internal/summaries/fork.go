package summaries

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
)

// SummaryPrompt is the one request a fork gets. %s is the previous
// summary's time (RFC 3339) or "the start of this chat".
const SummaryPrompt = `Do not use any tool. Summarise the work in this conversation since %s for someone who did not watch it, in at most %d words, in three parts: what was done; the result; "Decisions for you:" followed by a list of the decisions the user still has to make (write "none" if there are none). Plain text only.`

const (
	// DefaultForkTimeout bounds one fork.
	DefaultForkTimeout = 90 * time.Second
	forkPoll           = 200 * time.Millisecond
	// forkExitWait is how long a killed fork gets to exit before its
	// files are removed anyway.
	forkExitWait = 5 * time.Second
)

var (
	// ErrForkToolUse: the fork tried to use a tool. It is killed at once.
	ErrForkToolUse = errors.New("summary fork tried to use a tool")
	// ErrForkTimeout: no answer within the limit.
	ErrForkTimeout = errors.New("summary fork timed out")
	// ErrForkExited: the fork exited without answering.
	ErrForkExited = errors.New("summary fork exited without an answer")
)

// Proc is a started fork process.
type Proc interface {
	Pid() int
	Kill() error
	Wait() error
}

// ForkRequest describes the chat to fork.
type ForkRequest struct {
	PaneArgv  []string
	Cwd       string
	Env       []string
	SessionID string
	Model     string
	// Since is the previous summary's time; zero = the start of the chat.
	Since       time.Time
	ProjectsDir string
	HistoryPath string
	// Words is the summary length asked for; Timeout bounds this fork.
	// Zero means the default.
	Words   int
	Timeout time.Duration
}

// ForkResult is the fork's answer and what it cost.
type ForkResult struct {
	Text                               string
	CacheRead, InputTokens, CacheWrite int
}

// Forker runs forks. Spawn starts the process (in production through the
// pane launcher, in a pty); StateFile records running forks so a daemon
// that dies mid-fork can sweep them on its next start.
type Forker struct {
	Spawn     func(argv []string, cwd string, env []string) (Proc, error)
	StateFile string
	Timeout   time.Duration
	Now       func() time.Time

	stateMu sync.Mutex
}

func (f *Forker) now() time.Time {
	if f.Now != nil {
		return f.Now()
	}
	return time.Now()
}

// defaultSummaryWords is the summary length asked for by default.
const defaultSummaryWords = 150

// PromptFor is the request for a summary of at most words words covering
// the work since since (zero words: the default).
func PromptFor(since time.Time, words int) string {
	s := "the start of this chat"
	if !since.IsZero() {
		s = since.UTC().Format(time.RFC3339)
	}
	if words <= 0 {
		words = defaultSummaryWords
	}
	return fmt.Sprintf(SummaryPrompt, s, words)
}

// Run forks the chat, waits for the answer to its request, kills the fork
// and removes everything it left: its transcript, its folders and its
// line in history.jsonl.
func (f *Forker) Run(ctx context.Context, req ForkRequest) (ForkResult, error) {
	if f.Spawn == nil {
		return ForkResult{}, errors.New("summaries: no spawner")
	}
	if req.SessionID == "" || req.Cwd == "" || len(req.PaneArgv) == 0 {
		return ForkResult{}, errors.New("summaries: fork request incomplete")
	}
	newID := sessions.NewUUID()
	prompt := PromptFor(req.Since, req.Words)
	argv := ForkArgv(req.PaneArgv, req.SessionID, newID, req.Model, prompt)

	rec := forkRecord{NewID: newID, Cwd: req.Cwd, StartedAt: f.now()}
	if err := f.addRecord(rec); err != nil {
		return ForkResult{}, fmt.Errorf("record fork: %w", err)
	}
	defer func() {
		removeForkFiles(req.ProjectsDir, req.HistoryPath, newID, req.Cwd)
		_ = f.removeRecord(newID)
	}()

	proc, err := f.Spawn(argv, req.Cwd, req.Env)
	if err != nil {
		return ForkResult{}, fmt.Errorf("start fork: %w", err)
	}
	_ = f.setPid(newID, proc.Pid())
	exited := make(chan struct{})
	go func() { _ = proc.Wait(); close(exited) }()
	defer func() {
		_ = proc.Kill()
		select {
		case <-exited:
		case <-time.After(forkExitWait):
		}
	}()

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = f.Timeout
	}
	if timeout <= 0 {
		timeout = DefaultForkTimeout
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(forkPoll)
	defer tick.Stop()
	paths := forkTranscriptPaths(req.ProjectsDir, req.Cwd, newID)
	for {
		res, st := readForkAnswer(paths, prompt)
		switch st {
		case forkAnswered:
			return res, nil
		case forkToolUse:
			return ForkResult{}, ErrForkToolUse
		}
		select {
		case <-ctx.Done():
			return ForkResult{}, ctx.Err()
		case <-deadline.C:
			return ForkResult{}, ErrForkTimeout
		case <-exited:
			if res, st := readForkAnswer(paths, prompt); st == forkAnswered {
				return res, nil
			} else if st == forkToolUse {
				return ForkResult{}, ErrForkToolUse
			}
			return ForkResult{}, ErrForkExited
		case <-tick.C:
		}
	}
}

// forkTranscriptPaths: Claude Code names the folder after the cwd it
// sees, which may be the cwd with symlinks resolved.
func forkTranscriptPaths(projectsDir, cwd, newID string) []string {
	paths := []string{filepath.Join(projectsDir, sessions.EncodeCwd(cwd), newID+".jsonl")}
	if real, err := filepath.EvalSymlinks(cwd); err == nil && real != cwd {
		paths = append(paths, filepath.Join(projectsDir, sessions.EncodeCwd(real), newID+".jsonl"))
	}
	return paths
}

type forkState int

const (
	forkPending forkState = iota
	forkAnswered
	forkToolUse
)

// readForkAnswer looks for the answer to the fork's own request. The
// transcript starts with a copy of the whole chat, so only lines after
// the request count. Lines of one message share its id; the answer is
// the message that ends the turn.
func readForkAnswer(paths []string, prompt string) (ForkResult, forkState) {
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		var (
			seenRequest bool
			texts       = map[string][]string{}
			res         ForkResult
			state       = forkPending
		)
		_ = scan(p, func(ln line) bool {
			if !seenRequest {
				if ln.Type == "user" && strings.TrimSpace(ln.text()) == strings.TrimSpace(prompt) {
					seenRequest = true
				}
				return true
			}
			if ln.Type != "assistant" {
				return true
			}
			for _, b := range ln.blocks() {
				switch b.Type {
				case "tool_use", "server_tool_use":
					state = forkToolUse
					return false
				case "text":
					if strings.TrimSpace(b.Text) != "" {
						texts[ln.Message.ID] = append(texts[ln.Message.ID], b.Text)
					}
				}
			}
			if ln.Message.StopReason == "end_turn" && len(texts[ln.Message.ID]) > 0 {
				res = ForkResult{
					Text:        strings.TrimSpace(strings.Join(texts[ln.Message.ID], "\n")),
					CacheRead:   ln.Message.Usage.CacheReadTokens,
					InputTokens: ln.Message.Usage.InputTokens,
					CacheWrite:  ln.Message.Usage.CacheCreationTokens,
				}
				state = forkAnswered
				return false
			}
			return true
		})
		if state != forkPending {
			return res, state
		}
	}
	return ForkResult{}, forkPending
}
