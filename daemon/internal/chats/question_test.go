package chats

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
)

func opts(labels ...string) []pty.QuestionOption {
	out := make([]pty.QuestionOption, len(labels))
	for i, l := range labels {
		out[i] = pty.QuestionOption{Label: l, Description: "about " + l}
	}
	return out
}

var (
	fruit  = pty.QuestionItem{Question: "Pick a fruit?", Header: "Fruit", Options: opts("Apple", "Banana", "Cherry")}
	colors = pty.QuestionItem{Question: "Pick colors?", Header: "Color", MultiSelect: true, Options: opts("Red", "Green")}
)

func keysOf(steps []keyStep) string {
	var b strings.Builder
	for i, s := range steps {
		if i > 0 {
			b.WriteString("|")
		}
		b.WriteString(strings.NewReplacer("\x1b[C", "→", "\r", "⏎").Replace(string(s.keys)))
		if s.review {
			b.WriteString("(review)")
		}
	}
	return b.String()
}

func TestAnswerKeys(t *testing.T) {
	for _, tc := range []struct {
		name    string
		qs      []pty.QuestionItem
		answers []Answer
		keys    string
		want    map[string]string
	}{
		{"single by label", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"Banana"}}}, "2",
			map[string]string{"Pick a fruit?": "Banana"}},
		{"single by label, any case", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"cherry"}}}, "3",
			map[string]string{"Pick a fruit?": "Cherry"}},
		{"single by number", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"1"}}}, "1",
			map[string]string{"Pick a fruit?": "Apple"}},
		{"single, other text", []pty.QuestionItem{fruit}, []Answer{{Other: "mango please"}}, "4|mango please|⏎",
			map[string]string{"Pick a fruit?": "mango please"}},
		{"multi, toggle order kept", []pty.QuestionItem{colors}, []Answer{{Options: []string{"Green", "Red"}}}, "2|1|→|1(review)",
			map[string]string{"Pick colors?": "Green, Red"}},
		{"multi, repeat dropped", []pty.QuestionItem{colors}, []Answer{{Options: []string{"Red", "1"}}}, "1|→|1(review)",
			map[string]string{"Pick colors?": "Red"}},
		{"two questions", []pty.QuestionItem{fruit, colors}, []Answer{{Options: []string{"2"}}, {Options: []string{"Red"}}}, "2|1|→|1(review)",
			map[string]string{"Pick a fruit?": "Banana", "Pick colors?": "Red"}},
		{"a label that is a number wins over the number", []pty.QuestionItem{{Question: "N?", Options: opts("2", "1")}},
			[]Answer{{Options: []string{"1"}}}, "2", map[string]string{"N?": "1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			steps, want, err := answerKeys(tc.qs, tc.answers)
			if err != nil {
				t.Fatal(err)
			}
			if got := keysOf(steps); got != tc.keys {
				t.Fatalf("keys %q, want %q", got, tc.keys)
			}
			for k, v := range tc.want {
				if want[k] != v {
					t.Fatalf("expected answers %v, want %v", want, tc.want)
				}
			}
		})
	}
}

func TestAnswerKeys_Refused(t *testing.T) {
	five := pty.QuestionItem{Question: "Many?", Options: opts("a", "b", "c", "d", "e", "f", "g", "h", "i")}
	for _, tc := range []struct {
		name    string
		qs      []pty.QuestionItem
		answers []Answer
		says    string
	}{
		{"unknown label", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"Mango"}}}, "Apple"},
		{"number out of range", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"4"}}}, "Apple"},
		{"zero", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"0"}}}, "Apple"},
		{"two options on a single-select", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"1", "2"}}}, "one"},
		{"option and other", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"1"}, Other: "x"}}, "either"},
		{"nothing", []pty.QuestionItem{fruit}, []Answer{{}}, "option"},
		{"other on multi-select", []pty.QuestionItem{colors}, []Answer{{Other: "teal"}}, "free text"},
		{"empty multi-select", []pty.QuestionItem{colors}, []Answer{{Options: nil}}, "option"},
		{"too few answers", []pty.QuestionItem{fruit, colors}, []Answer{{Options: []string{"1"}}}, "2 questions"},
		{"too many answers", []pty.QuestionItem{fruit}, []Answer{{Options: []string{"1"}}, {Options: []string{"1"}}}, "1 question"},
		{"newline in other", []pty.QuestionItem{fruit}, []Answer{{Other: "a\nb"}}, "one line"},
		{"long other", []pty.QuestionItem{fruit}, []Answer{{Other: strings.Repeat("x", 501)}}, "500"},
		{"same question twice", []pty.QuestionItem{fruit, fruit}, []Answer{{Options: []string{"1"}}, {Options: []string{"1"}}}, "same"},
		{"other of control characters only", []pty.QuestionItem{fruit}, []Answer{{Other: "\x01\x02"}}, "option"},
		{"the review marker in the question", []pty.QuestionItem{{Question: "Q?", Options: opts("Submit answers", "No")}}, []Answer{{Options: []string{"2"}}}, "pane"},
		{"a permission dialog's words in the question", []pty.QuestionItem{{Question: "Do you want to use TypeScript?", Options: opts("Yes", "No")}}, []Answer{{Options: []string{"1"}}}, "pane"},
		{"no digit for Other", []pty.QuestionItem{five}, []Answer{{Options: []string{"1"}}}, "too many"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := answerKeys(tc.qs, tc.answers)
			if !errors.Is(err, ErrBadAnswer) {
				t.Fatalf("want ErrBadAnswer, got %v", err)
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Fatalf("%q should say %q", err, tc.says)
			}
		})
	}
}

// fakeQPane is a chat showing a question.
type fakeQPane struct {
	mu       sync.Mutex
	q        pty.Question
	open     bool
	prompt   bool
	typed    []string
	out      string
	outcome  *pty.QuestionOutcome
	onKey    func(f *fakeQPane, keys string) // reacts to a key, as Claude Code would
	lock     sync.Mutex
	writeErr error
	silent   bool // the chat does not redraw after a key
}

func (f *fakeQPane) OpenQuestion() (pty.Question, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.q, f.open
}
func (f *fakeQPane) HasOpenPrompt() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.prompt || f.open
}
func (f *fakeQPane) QuestionOutcome(id string) (pty.QuestionOutcome, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.outcome == nil || f.outcome.QuestionID != id {
		return pty.QuestionOutcome{}, false
	}
	return *f.outcome, true
}
func (f *fakeQPane) WriteKeys(b []byte) error {
	if f.writeErr != nil {
		return f.writeErr
	}
	f.mu.Lock()
	f.typed = append(f.typed, string(b))
	if !f.silent {
		f.out += "\x1b[3;5H\x1b[2m☒\x1b[0m" // a redraw
	}
	on := f.onKey
	f.mu.Unlock()
	if on != nil {
		on(f, string(b))
	}
	return nil
}
func (f *fakeQPane) InputLock() sync.Locker { return &f.lock }

func (f *fakeQPane) watch() (func() string, func()) {
	f.mu.Lock()
	start := len(f.out)
	f.mu.Unlock()
	return func() string {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.out[start:]
	}, func() {}
}

func answering(f *fakeQPane) answerer {
	return answerer{pane: f, watch: f.watch, sleep: func(time.Duration) {}, confirmWithin: 50 * time.Millisecond, poll: time.Millisecond}
}

// claudeAnswers makes the fake behave like Claude Code: the review screen
// shows after the keys before it, and the final key records the answers.
func claudeAnswers(answers map[string]string, keysBeforeReview int) func(*fakeQPane, string) {
	n := 0
	return func(f *fakeQPane, keys string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		n++
		if n == keysBeforeReview {
			f.out += "\x1b[2K Review your answers \x1b[1m❯ 1. Submit answers\x1b[0m"
		}
		if n == keysBeforeReview+1 || keysBeforeReview == 0 {
			f.open = false
			f.outcome = &pty.QuestionOutcome{QuestionID: f.q.ID, Answers: answers}
		}
	}
}

func TestAnswerQuestion_TypesAndConfirms(t *testing.T) {
	f := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit, colors}}, open: true}
	f.onKey = claudeAnswers(map[string]string{"Pick a fruit?": "Banana", "Pick colors?": "Red"}, 3)
	got, err := answering(f).answer("ev_q1", []Answer{{Options: []string{"Banana"}}, {Options: []string{"red"}}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.typed, "|") != "2|1|\x1b[C|1" {
		t.Fatalf("typed %q", f.typed)
	}
	if got["Pick colors?"] != "Red" {
		t.Fatalf("answers %v", got)
	}
}

func TestAnswerQuestion_SingleQuestionNeedsNoReview(t *testing.T) {
	f := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit}}, open: true}
	f.onKey = claudeAnswers(map[string]string{"Pick a fruit?": "Banana"}, 0)
	if _, err := answering(f).answer("ev_q1", []Answer{{Options: []string{"2"}}}); err != nil {
		t.Fatal(err)
	}
	if strings.Join(f.typed, "|") != "2" {
		t.Fatalf("typed %q", f.typed)
	}
}

func TestAnswerQuestion_RefusedBeforeAnyKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		f    *fakeQPane
		id   string
		want error
	}{
		{"changed", &fakeQPane{q: pty.Question{ID: "ev_new", Questions: []pty.QuestionItem{fruit}}, open: true}, "ev_old", ErrQuestionChanged},
		{"permission prompt", &fakeQPane{prompt: true}, "ev_q1", ErrPermissionPrompt},
		{"nothing open", &fakeQPane{}, "ev_q1", ErrNoQuestion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := answering(tc.f).answer(tc.id, []Answer{{Options: []string{"1"}}})
			if !errors.Is(err, tc.want) {
				t.Fatalf("want %v, got %v", tc.want, err)
			}
			if len(tc.f.typed) != 0 {
				t.Fatalf("nothing typed, got %q", tc.f.typed)
			}
		})
	}
}

func TestAnswerQuestion_StopsWhenTheQuestionGoesMidway(t *testing.T) {
	f := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit, colors}}, open: true}
	f.onKey = func(f *fakeQPane, _ string) { f.mu.Lock(); f.open = false; f.mu.Unlock() } // the user took over
	_, err := answering(f).answer("ev_q1", []Answer{{Options: []string{"1"}}, {Options: []string{"1"}}})
	if !errors.Is(err, ErrAnswerInterrupted) || !strings.Contains(err.Error(), "1 of 4") {
		t.Fatalf("got %v", err)
	}
	if len(f.typed) != 1 {
		t.Fatalf("stopped after the first key, typed %q", f.typed)
	}
}

func TestAnswerQuestion_NoReviewScreenNoFinalKey(t *testing.T) {
	f := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{colors}}, open: true}
	_, err := answering(f).answer("ev_q1", []Answer{{Options: []string{"1"}}})
	if !errors.Is(err, ErrAnswerInterrupted) || !strings.Contains(err.Error(), "review") {
		t.Fatalf("got %v", err)
	}
	if strings.Join(f.typed, "|") != "1|\x1b[C" {
		t.Fatalf("the final 1 is not pressed, typed %q", f.typed)
	}
}

func TestAnswerQuestion_NotConfirmed(t *testing.T) {
	f := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit}}, open: true}
	// recorded something else
	f.onKey = claudeAnswers(map[string]string{"Pick a fruit?": "Apple"}, 0)
	_, err := answering(f).answer("ev_q1", []Answer{{Options: []string{"Banana"}}})
	if !errors.Is(err, ErrAnswerNotConfirmed) || !strings.Contains(err.Error(), "Apple") {
		t.Fatalf("got %v", err)
	}
	// nothing recorded at all
	g := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit}}, open: true}
	if _, err := answering(g).answer("ev_q1", []Answer{{Options: []string{"Banana"}}}); !errors.Is(err, ErrAnswerNotConfirmed) {
		t.Fatalf("got %v", err)
	}
	// declined
	h := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit}}, open: true}
	h.onKey = func(f *fakeQPane, _ string) {
		f.mu.Lock()
		f.open = false
		f.outcome = &pty.QuestionOutcome{QuestionID: "ev_q1", Declined: true}
		f.mu.Unlock()
	}
	if _, err := answering(h).answer("ev_q1", []Answer{{Options: []string{"Banana"}}}); !errors.Is(err, ErrAnswerNotConfirmed) || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("got %v", err)
	}
}

func TestAnswerQuestion_BadAnswerTypesNothing(t *testing.T) {
	f := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit}}, open: true}
	if _, err := answering(f).answer("ev_q1", []Answer{{Options: []string{"Mango"}}}); !errors.Is(err, ErrBadAnswer) {
		t.Fatalf("got %v", err)
	}
	if len(f.typed) != 0 {
		t.Fatalf("typed %q", f.typed)
	}
}

// Review of #278, finding 4: the next key waits for the chat to redraw.
func TestAnswerQuestion_StopsWhenTheChatDoesNotRedraw(t *testing.T) {
	f := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit, colors}}, open: true, silent: true}
	_, err := answering(f).answer("ev_q1", []Answer{{Options: []string{"1"}}, {Options: []string{"1"}}})
	if !errors.Is(err, ErrAnswerInterrupted) || !strings.Contains(err.Error(), "redraw") {
		t.Fatalf("got %v", err)
	}
	if len(f.typed) != 1 {
		t.Fatalf("typed %q", f.typed)
	}
}

// Finding 1: a permission dialog showing up mid-answer stops the typing.
func TestAnswerQuestion_StopsWhenAPermissionDialogShows(t *testing.T) {
	f := &fakeQPane{q: pty.Question{ID: "ev_q1", Questions: []pty.QuestionItem{fruit, colors}}, open: true}
	f.onKey = func(f *fakeQPane, _ string) {
		f.mu.Lock()
		f.out += "\x1b[1mBash command\x1b[0m rm -rf build Do you want to proceed?"
		f.mu.Unlock()
	}
	_, err := answering(f).answer("ev_q1", []Answer{{Options: []string{"1"}}, {Options: []string{"1"}}})
	if !errors.Is(err, ErrAnswerInterrupted) || !strings.Contains(err.Error(), "permission") {
		t.Fatalf("got %v", err)
	}
	if len(f.typed) != 1 {
		t.Fatalf("typed %q", f.typed)
	}
}
