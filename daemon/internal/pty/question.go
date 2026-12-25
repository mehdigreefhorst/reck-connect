package pty

import (
	"encoding/json"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/proto"
)

// A chat's open prompts and its open AskUserQuestion, from its hook
// events. The orchestrator may answer a question (chats.AnswerQuestion),
// never a permission prompt, so the pane must know which one is on
// screen. See docs/plans/orchestrator-answer-question.md.

// askTool is Claude Code's question tool.
const askTool = "AskUserQuestion"

// QuestionItem is one question of an AskUserQuestion, as the tool got it.
type QuestionItem struct {
	Question    string           `json:"question"`
	Header      string           `json:"header"`
	MultiSelect bool             `json:"multiSelect"`
	Options     []QuestionOption `json:"options"`
}

// QuestionOption is one option of a question.
type QuestionOption struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// Question is an open AskUserQuestion. ID is the id of the
// permission_request event that showed it: it changes with every new
// question, so an answer to an old one is refused.
type Question struct {
	ID        string
	ToolUseID string
	Questions []QuestionItem
}

// QuestionOutcome is how a question ended: the answers Claude Code
// recorded, or Declined.
type QuestionOutcome struct {
	QuestionID string
	Answers    map[string]string
	Declined   bool
}

// openPrompt is one permission_request not yet resolved.
type openPrompt struct {
	key      string    // tool name + canonical input
	question *Question // set for AskUserQuestion
	// keyed: one key was taken as its answer; see takePromptKeyLocked.
	keyed bool
}

// hookPayload is the part of a hook's JSON the prompt tracking reads.
type hookPayload struct {
	ToolName     string          `json:"tool_name"`
	ToolInput    json.RawMessage `json:"tool_input"`
	ToolUseID    string          `json:"tool_use_id"`
	ToolResponse struct {
		Answers map[string]string `json:"answers"`
	} `json:"tool_response"`
}

// promptKey identifies a tool call across hooks: Claude Code serialises
// the same input with a different key order in different hooks, so the
// input is decoded and encoded again (map keys sorted).
func promptKey(tool string, input json.RawMessage) string {
	var v any
	if json.Unmarshal(input, &v) != nil {
		return tool + "\x00" + string(input)
	}
	b, _ := json.Marshal(v)
	return tool + "\x00" + string(b)
}

// trackPrompts folds a non-stale hook event into the open prompts. Called
// from RecordEvent; takes p.mu.
func (p *Pane) trackPrompts(e events.Event) {
	var h hookPayload
	_ = json.Unmarshal(e.Data, &h)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch e.Kind {
	case events.KindPreTool:
		if h.ToolName == askTool {
			p.askPre = map[string]string{promptKey(h.ToolName, h.ToolInput): h.ToolUseID}
		}
	case events.KindPermissionRequest:
		key := promptKey(h.ToolName, h.ToolInput)
		op := openPrompt{key: key}
		if h.ToolName == askTool {
			var in struct {
				Questions []QuestionItem `json:"questions"`
			}
			if json.Unmarshal(h.ToolInput, &in) == nil && len(in.Questions) > 0 {
				op.question = &Question{ID: e.ID, ToolUseID: p.askPre[key], Questions: in.Questions}
				if time.Since(p.lastUserKey) < touchedWindow {
					p.questionTouched = true
				}
			}
		}
		p.prompts = append(p.prompts, op)
	case events.KindPostTool, events.KindPostToolFailure, events.KindPermissionDenied:
		key := promptKey(h.ToolName, h.ToolInput)
		i := p.findPromptLocked(key)
		if i >= 0 {
			op := p.prompts[i]
			if op.question != nil {
				p.outcome = &QuestionOutcome{
					QuestionID: op.question.ID,
					Answers:    h.ToolResponse.Answers,
					Declined:   e.Kind != events.KindPostTool,
				}
			}
			p.prompts = append(p.prompts[:i:i], p.prompts[i+1:]...)
		}
	case events.KindUserPrompt, events.KindStop, events.KindStopFailure, events.KindUserInterrupt,
		events.KindSessionStart, events.KindSessionEnd:
		p.clearPromptsLocked()
	}
}

// findPromptLocked finds the open prompt a tool result resolves: the one
// with the same tool and input; -1 when none. Strictly by input: matching
// by tool alone would let a subagent's unrelated call of the same tool
// resolve a dialog still on screen. A prompt whose input was changed before
// it ran stays open until the turn ends (stop, a new prompt): that only
// makes send_message wait, which is the safe side.
func (p *Pane) findPromptLocked(key string) int {
	for i, op := range p.prompts {
		if op.key == key {
			return i
		}
	}
	return -1
}

// clearPromptsLocked forgets every open prompt. Caller holds p.mu.
func (p *Pane) clearPromptsLocked() {
	p.prompts = nil
	p.askPre = nil
	p.questionTouched = false
}

// HasOpenPrompt reports whether a permission prompt or question is
// unresolved, whatever the agent state says: a subagent's tool events
// make a chat look working while a dialog is still on screen.
func (p *Pane) HasOpenPrompt() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.prompts) > 0
}

// OpenQuestion returns the question the chat shows, if the orchestrator
// may answer it: the chat waits on the user, the question is its only
// open prompt, and the user has not pressed a key in the pane since it
// showed (pressing Esc on a question fires no hook at all).
func (p *Pane) OpenQuestion() (Question, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.agentState != proto.AgentStateAttention || len(p.prompts) != 1 ||
		p.prompts[0].question == nil || p.questionTouched {
		return Question{}, false
	}
	q := *p.prompts[0].question
	q.Questions = append([]QuestionItem(nil), q.Questions...)
	return q, true
}

// QuestionOutcome returns how the question with this id ended, once it has.
func (p *Pane) QuestionOutcome(questionID string) (QuestionOutcome, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.outcome == nil || p.outcome.QuestionID != questionID {
		return QuestionOutcome{}, false
	}
	return *p.outcome, true
}

// noteUserKeyLocked: a key the user pressed in the pane makes an open
// question theirs. Caller holds p.mu.
func (p *Pane) noteUserKeyLocked(data []byte) {
	if !isKeyPress(data) {
		return
	}
	p.lastUserKey = time.Now()
	if len(p.prompts) > 0 {
		p.questionTouched = true
	}
}

// touchedWindow: a key pressed this shortly before a question's hook
// arrived may have been meant for that question (Esc fires no hook).
const touchedWindow = time.Second

// isKeyPress reports whether input holds a key a person pressed, as
// opposed to terminal chatter: focus reports, cursor-position and device
// replies, mouse reports, and OSC/DCS strings (colour queries). Any other
// escape sequence (arrows in either mode, Alt-keys, Home, Delete, a paste)
// counts as a key.
func isKeyPress(data []byte) bool {
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b != 0x1b {
			return true // text, Enter, Tab, Ctrl-keys, Backspace
		}
		if i+1 >= len(data) {
			return true // a lone Esc
		}
		switch data[i+1] {
		case ']', 'P': // OSC, DCS: a string ending in BEL or ST
			j := i + 2
			for j < len(data) && data[j] != 0x07 && !(data[j] == 0x1b && j+1 < len(data) && data[j+1] == '\\') {
				j++
			}
			if j < len(data) && data[j] == 0x1b {
				j++
			}
			i = j
			continue
		case '[':
			end := skipEscape(data, i)
			if isChatterCSI(data[i+2 : end+1]) {
				i = end
				continue
			}
			return true
		}
		return true // SS3 arrows, Alt-keys
	}
	return false
}

// isChatterCSI: the body of a CSI sequence (after "ESC [", final byte
// included) is a terminal's report, not a key.
func isChatterCSI(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	final := body[len(body)-1]
	switch {
	case len(body) == 1 && (final == 'I' || final == 'O'): // focus in/out
		return true
	case final == 'R', final == 'c', final == 't': // cursor, device, window reports
		return true
	case body[0] == '<' && (final == 'M' || final == 'm'): // SGR mouse
		return true
	case len(body) >= 2 && body[0] == '?' && final == 'y': // mode reports
		return true
	}
	return false
}

// WriteKeys types keys into a dialog for the daemon itself: unlike Write
// it records no draft and no user turn (they are not text for the input
// box), does not count as the user touching the question, and never wakes
// a sleeping pane.
func (p *Pane) WriteKeys(data []byte) error {
	p.mu.Lock()
	tty := p.backend
	hibernated := p.state == proto.PaneStateHibernated
	if !hibernated && tty != nil {
		p.lastInputAt = time.Now()
	}
	p.mu.Unlock()
	if hibernated {
		return ErrPaneHibernated
	}
	if tty == nil {
		return ErrPaneNotStarted
	}
	_, err := tty.Write(data)
	return err
}
