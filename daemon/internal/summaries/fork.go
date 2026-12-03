package summaries

import (
	"bytes"
	"context"
	"encoding/json"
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
// summary's anchor (see PromptFor), %d the word limit.
const SummaryPrompt = `Do not use any tool. Summarise the work in this conversation since %s for someone who did not watch it, in at most %d words, in three parts: what was done; the result; "Decisions for you:" followed by a list of the decisions the user still has to make (write "none" if there are none). Plain text only.`

const (
	// DefaultForkTimeout bounds one fork.
	DefaultForkTimeout = 90 * time.Second
	forkPoll           = 200 * time.Millisecond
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
	Since time.Time
	// Anchor is the start of the last reply the previous summary covered.
	Anchor      string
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
	// NoPermissionMode and NoDenyHook leave out a guard (measurement
	// only; production forks have both).
	NoPermissionMode, NoDenyHook bool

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

// anchorRunes is how much of a reply names it in the next request.
const anchorRunes = 80

// PromptFor is the request for a summary of at most words words covering
// the work since the reply that began with anchor ("" = the start of the
// chat). The model sees no timestamps, so the anchor is text it can find.
func PromptFor(anchor string, words int) string {
	s := "the start of this chat"
	if a := strings.Join(strings.Fields(anchor), " "); a != "" {
		s = `your reply that began "` + strings.ReplaceAll(a, `"`, "'") + `"`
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
	prompt := PromptFor(req.Anchor, req.Words)
	guard, err := f.guardArgs()
	if err != nil {
		return ForkResult{}, fmt.Errorf("fork guard: %w", err)
	}
	argv := ForkArgv(req.PaneArgv, req.SessionID, newID, req.Model, prompt, guard...)

	rec := forkRecord{NewID: newID, Cwd: req.Cwd, StartedAt: f.now()}
	if err := f.addRecord(rec); err != nil {
		return ForkResult{}, fmt.Errorf("record fork: %w", err)
	}
	// stuck: the fork did not exit after its kill. Its record is kept so
	// the next boot's sweep kills it and removes what it wrote late.
	stuck := false
	defer func() {
		removeForkFiles(req.ProjectsDir, req.HistoryPath, newID, req.Cwd)
		if !stuck {
			_ = f.removeRecord(newID)
		}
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
			stuck = true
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

// forkExitWait is how long a killed fork gets to exit before its files
// are removed anyway. A var for tests.
var forkExitWait = 5 * time.Second

// denyHookCommand refuses every tool: exit code 2 blocks a PreToolUse.
const denyHookCommand = `echo "This is a summary fork: tools are disabled. Answer in text." >&2; exit 2`

// denySettings is the settings file every fork gets: a PreToolUse hook on
// every tool that refuses it, so an allow rule or a settings mode in the
// user's or the project's settings cannot let a tool run.
var denySettings = map[string]any{
	"hooks": map[string]any{
		"PreToolUse": []any{map[string]any{
			"matcher": "*",
			"hooks":   []any{map[string]any{"type": "command", "command": denyHookCommand}},
		}},
	},
}

// ForkGuards says which guards production forks use (see guardArgs).
type ForkGuards struct{ NoPermissionMode, NoDenyHook bool }

// DefaultForkGuards are the guards production forks use.
func DefaultForkGuards() ForkGuards { return ForkGuards{} }

// guardArgs are the flags that keep a fork from acting: the default
// permission mode (whatever the settings say) and the deny hook.
func (f *Forker) guardArgs() ([]string, error) {
	var out []string
	if !f.NoPermissionMode {
		out = append(out, "--permission-mode", "default")
	}
	if !f.NoDenyHook {
		path := filepath.Join(filepath.Dir(f.StateFile), "summary-fork-settings.json")
		raw, err := json.MarshalIndent(denySettings, "", "  ")
		if err != nil {
			return nil, err
		}
		if cur, err := os.ReadFile(path); err != nil || !bytes.Equal(cur, append(raw, '\n')) {
			if err := writeFileAtomic(path, denySettings); err != nil {
				return nil, err
			}
		}
		out = append(out, "--settings", path)
	}
	return out, nil
}
