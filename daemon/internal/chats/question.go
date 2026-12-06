package chats

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/proto"
)

// Answering a chat's open AskUserQuestion by typing its keys, for the
// orchestrator. Never a permission prompt: pty.Pane.OpenQuestion only
// yields a question that is the chat's one open prompt. Keys as
// established on Claude Code 2.1.337 (docs/plans/orchestrator-answer-question.md):
// a digit picks an option (and moves on, for a single-select); digit N+1
// is "Type something", then the text and Enter; on a multi-select digits
// toggle and → moves on; with several questions or a multi-select a review
// screen follows, where 1 submits.

var (
	ErrNoQuestion       = errors.New("that chat has no open question")
	ErrPermissionPrompt = errors.New("that chat is waiting on a permission prompt, or on a question from before the daemon restarted or one the user started answering in the pane: only the user answers it, in the pane")
	ErrQuestionChanged  = errors.New("the question in that chat changed since you read it: nothing was typed. Read the chat again and answer the question it shows now")
	ErrBadAnswer        = errors.New("that answer does not fit the question")
	// ErrAnswerInterrupted: typing stopped partway; some keys reached the chat.
	ErrAnswerInterrupted = errors.New("answering stopped partway")
	// ErrAnswerNotConfirmed: all keys were typed, but Claude Code did not
	// record the intended answer.
	ErrAnswerNotConfirmed = errors.New("the answer was typed but not confirmed")
)

const (
	keyGap = 150 * time.Millisecond
	// maxOther: the longest free-text answer.
	maxOther = 500
	// answerLockWait and confirmWithin keep a relayed call inside the
	// 14 s the satellite bridge gives it.
	answerLockWait = 2 * time.Second
	confirmWithin  = 4 * time.Second
	reviewWithin   = 1500 * time.Millisecond
	redrawWithin   = 1500 * time.Millisecond
	arrowRight     = "\x1b[C"
	reviewMarker   = "Submit answers"
)

// Answer is the answer to one question: options by label or number, or
// free text (single-select only).
type Answer struct {
	Options []string
	Other   string
}

// keyStep is one write into the question; review marks the final key on
// the review screen.
type keyStep struct {
	keys   []byte
	review bool
}

func badAnswer(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrBadAnswer, fmt.Sprintf(format, a...))
}

func optionList(q pty.QuestionItem) string {
	var b strings.Builder
	for i, o := range q.Options {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%d. %s", i+1, o.Label)
	}
	return b.String()
}

// pickOption finds an option by exact label, then label in any case, then
// number. It returns its index (0-based).
func pickOption(q pty.QuestionItem, s string) (int, bool) {
	s = strings.TrimSpace(s)
	for i, o := range q.Options {
		if o.Label == s {
			return i, true
		}
	}
	for i, o := range q.Options {
		if strings.EqualFold(o.Label, s) {
			return i, true
		}
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 1 && n <= len(q.Options) {
		return n - 1, true
	}
	return 0, false
}

func digit(i int) []byte { return []byte{byte('1' + i)} }

// answerKeys turns answers into the keys for the question screen and the
// answers Claude Code should then record. Nothing about it is typed yet,
// so every refusal leaves the chat untouched.
func answerKeys(qs []pty.QuestionItem, answers []Answer) ([]keyStep, map[string]string, error) {
	if len(answers) != len(qs) {
		noun := "questions"
		if len(qs) == 1 {
			noun = "question"
		}
		return nil, nil, badAnswer("the chat asks %d %s; give one answer for each, in order, not %d", len(qs), noun, len(answers))
	}
	var steps []keyStep
	want := map[string]string{}
	review := len(qs) > 1
	for qi, q := range qs {
		if _, dup := want[q.Question]; dup {
			return nil, nil, badAnswer("two questions have the same text; answer this one in the pane")
		}
		if len(q.Options)+1 > 9 {
			return nil, nil, badAnswer("question %d has too many options to answer by key; answer it in the pane", qi+1)
		}
		if mentionsMarker(q) {
			return nil, nil, badAnswer("question %d contains words the daemon watches the screen for ('Submit answers', 'Do you want to'); answer it in the pane", qi+1)
		}
		a := answers[qi]
		if strings.ContainsAny(a.Other, "\r\n") {
			return nil, nil, badAnswer("question %d: free text must be one line", qi+1)
		}
		other := strings.TrimSpace(strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, a.Other))
		switch {
		case other != "" && len(a.Options) > 0:
			return nil, nil, badAnswer("question %d: give either options or free text, not both", qi+1)
		case other != "":
			if q.MultiSelect {
				return nil, nil, badAnswer("question %d takes several answers; free text does not work there. Pick from: %s", qi+1, optionList(q))
			}
			if len(other) > maxOther {
				return nil, nil, badAnswer("question %d: free text is at most %d bytes", qi+1, maxOther)
			}
			steps = append(steps, keyStep{keys: digit(len(q.Options))}, keyStep{keys: []byte(other)}, keyStep{keys: []byte("\r")})
			want[q.Question] = other
		case len(a.Options) == 0:
			return nil, nil, badAnswer("question %d: name an option (%s) or give free text", qi+1, optionList(q))
		case !q.MultiSelect && len(a.Options) > 1:
			return nil, nil, badAnswer("question %d takes one answer; pick one of: %s", qi+1, optionList(q))
		default:
			var picked []string
			seen := map[int]bool{}
			for _, s := range a.Options {
				i, ok := pickOption(q, s)
				if !ok {
					return nil, nil, badAnswer("question %d has no option %q; its options are: %s", qi+1, s, optionList(q))
				}
				if seen[i] {
					continue
				}
				seen[i] = true
				steps = append(steps, keyStep{keys: digit(i)})
				picked = append(picked, q.Options[i].Label)
			}
			if q.MultiSelect {
				steps = append(steps, keyStep{keys: []byte(arrowRight)})
				review = true
			}
			want[q.Question] = strings.Join(picked, ", ")
		}
	}
	if review {
		steps = append(steps, keyStep{keys: []byte("1"), review: true})
	}
	return steps, want, nil
}

// mentionsMarker: a question whose own text holds the review screen's or a
// permission dialog's words would trip the checks for those while it is
// answered (satisfy the first early, stop the answer partway on the second).
func mentionsMarker(q pty.QuestionItem) bool {
	has := func(t string) bool {
		t = strings.ToLower(t)
		return strings.Contains(t, strings.ToLower(reviewMarker)) || strings.Contains(t, strings.ToLower(dialogMarker))
	}
	if has(q.Question) || has(q.Header) {
		return true
	}
	for _, o := range q.Options {
		if has(o.Label) || has(o.Description) {
			return true
		}
	}
	return false
}

// dialogMarker: what a Claude Code permission dialog says. Seen in the
// output while answering, a prompt has come up over the question.
const dialogMarker = "Do you want to"

// questionPane is a chat's pane as answering needs it; *pty.Pane is the
// real one.
type questionPane interface {
	OpenQuestion() (pty.Question, bool)
	HasOpenPrompt() bool
	QuestionOutcome(id string) (pty.QuestionOutcome, bool)
	WriteKeys([]byte) error
	InputLock() sync.Locker
}

// answerer types one answer; its fields are fakes in tests.
type answerer struct {
	pane questionPane
	// watch starts collecting the pane's output; read returns what came
	// since, stop ends it.
	watch         func() (read func() string, stop func())
	sleep         func(time.Duration)
	confirmWithin time.Duration
	poll          time.Duration
}

// currentQuestion says what the chat shows now, against the question id
// the orchestrator read.
func currentQuestion(p questionPane, questionID string) (pty.Question, error) {
	q, ok := p.OpenQuestion()
	switch {
	case ok && q.ID == questionID:
		return q, nil
	case ok:
		return q, ErrQuestionChanged
	case p.HasOpenPrompt():
		return q, ErrPermissionPrompt
	}
	return q, ErrNoQuestion
}

func interrupted(typed, total int, why string) error {
	return fmt.Errorf("%w after %d of %d keys: %s. Read the chat again to see where it stands; answering the same question_id again is refused if the question is gone", ErrAnswerInterrupted, typed, total, why)
}

// answer types the answer to question questionID and waits for Claude
// Code to record it. It returns the recorded answers.
func (a answerer) answer(questionID string, answers []Answer) (map[string]string, error) {
	lock := a.pane.InputLock()
	if !acquire(lock, SubmitOptions{LockBy: time.Now().Add(answerLockWait), Now: time.Now}) {
		return nil, ErrChatBusy
	}
	defer lock.Unlock()
	q, err := currentQuestion(a.pane, questionID)
	if err != nil {
		return nil, err
	}
	steps, want, err := answerKeys(q.Questions, answers)
	if err != nil {
		return nil, err
	}
	read, stop := a.watch()
	defer stop()
	mark := 0 // the output so far, when the last key was typed
	for i, s := range steps {
		if i > 0 {
			// The next key waits for the chat to redraw after the last one:
			// typed too early, it would land on the previous question.
			if !a.waitFor(func() bool { return len(read()) > mark }, redrawWithin) {
				return nil, interrupted(i, len(steps), "the chat did not redraw after the last key")
			}
			a.sleep(keyGap)
			if strings.Contains(stripTerminal([]byte(read()[mark:])), dialogMarker) {
				return nil, interrupted(i, len(steps), "a permission dialog showed in the chat; only the user answers it")
			}
		}
		if _, err := currentQuestion(a.pane, questionID); err != nil {
			return nil, interrupted(i, len(steps), "the question is no longer the one being answered (answered, declined or touched in the pane)")
		}
		if s.review && !a.waitFor(func() bool { return strings.Contains(stripTerminal([]byte(read()[mark:])), reviewMarker) }, reviewWithin) {
			return nil, interrupted(i, len(steps), "the review screen did not show, so the final key was not pressed")
		}
		mark = len(read())
		if err := a.pane.WriteKeys(s.keys); err != nil {
			return nil, interrupted(i, len(steps), err.Error())
		}
	}
	var out pty.QuestionOutcome
	if !a.waitFor(func() bool {
		var ok bool
		out, ok = a.pane.QuestionOutcome(questionID)
		return ok
	}, a.confirmWithin) {
		return nil, fmt.Errorf("%w: Claude Code reported no answer within %s; read the chat to check", ErrAnswerNotConfirmed, a.confirmWithin)
	}
	if out.Declined {
		return nil, fmt.Errorf("%w: the question was declined", ErrAnswerNotConfirmed)
	}
	for k, v := range want {
		if out.Answers[k] != v {
			return out.Answers, fmt.Errorf("%w: Claude Code recorded %s, not what was meant", ErrAnswerNotConfirmed, formatAnswers(out.Answers))
		}
	}
	return out.Answers, nil
}

func (a answerer) waitFor(cond func() bool, within time.Duration) bool {
	deadline := time.Now().Add(within)
	for {
		if cond() {
			return true
		}
		if !time.Now().Before(deadline) {
			return false
		}
		time.Sleep(a.poll)
	}
}

func formatAnswers(m map[string]string) string {
	if len(m) == 0 {
		return "no answers"
	}
	parts := make([]string, 0, len(m))
	for k, v := range m {
		parts = append(parts, fmt.Sprintf("%q = %q", k, v))
	}
	return strings.Join(parts, "; ")
}

// paneWatch collects a pane's output while answering.
func paneWatch(p *pty.Pane) func() (func() string, func()) {
	return func() (func() string, func()) {
		ch := make(chan []byte, 256)
		id, _, _, _, _ := p.Subscribe(ch, nil, nil, nil)
		var mu sync.Mutex
		var buf []byte
		done := make(chan struct{})
		go func() {
			for {
				select {
				case b := <-ch:
					mu.Lock()
					if len(buf) < 64<<10 {
						buf = append(buf, b...)
					}
					mu.Unlock()
				case <-done:
					return
				}
			}
		}()
		return func() string {
				mu.Lock()
				defer mu.Unlock()
				return string(buf)
			}, func() {
				p.Unsubscribe(id)
				close(done)
			}
	}
}

// QuestionOf returns the chat's open question for the orchestrator, with
// control characters taken out: the text comes from the chat.
func QuestionOf(p *pty.Pane) *proto.ChatQuestion {
	q, ok := p.OpenQuestion()
	if !ok {
		return nil
	}
	out := &proto.ChatQuestion{QuestionID: q.ID}
	for _, it := range q.Questions {
		cq := proto.ChatQuestionItem{Question: clean(it.Question), Header: clean(it.Header), MultiSelect: it.MultiSelect}
		for _, o := range it.Options {
			cq.Options = append(cq.Options, proto.ChatQuestionOption{Label: clean(o.Label), Description: clean(o.Description)})
		}
		out.Questions = append(out.Questions, cq)
	}
	return out
}

func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

// AnswerQuestion answers the chat's open question questionID, as the
// orchestrator by asked. Every answer is logged with who gave it.
func AnswerQuestion(m *pty.Manager, l *Lister, chatID, questionID string, answers []Answer, by pty.Sender) (map[string]string, error) {
	chat, err := l.Find(chatID)
	if err != nil {
		return nil, err
	}
	if chat.State == proto.ChatStateClosed || chat.PaneID == "" {
		return nil, ErrChatClosed
	}
	pane, ok := m.PaneByID(chat.PaneID)
	if !ok {
		return nil, ErrChatClosed
	}
	if pane.Kind != proto.PaneKindClaude {
		return nil, ErrNoQuestion
	}
	if pane.State() != proto.PaneStateRunning || pane.Waking() {
		return nil, ErrNoQuestion
	}
	a := answerer{pane: pane, watch: paneWatch(pane), sleep: time.Sleep, confirmWithin: confirmWithin, poll: 50 * time.Millisecond}
	got, err := a.answer(questionID, answers)
	result := "confirmed"
	if err != nil {
		result = err.Error()
	}
	slog.Info("chats: question answered", "chat", chatID, "question_id", questionID,
		"orchestrator", by.ID, "orchestrator_machine", by.Machine,
		"answers", formatAnswers(got), "result", result)
	return got, err
}
