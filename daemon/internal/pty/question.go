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
			}
		}
		p.prompts = append(p.prompts, op)
	case events.KindPostTool, events.KindPostToolFailure, events.KindPermissionDenied:
		key := promptKey(h.ToolName, h.ToolInput)
		for i, op := range p.prompts {
			if op.key != key {
				continue
			}
			if op.question != nil {
				p.outcome = &QuestionOutcome{
					QuestionID: op.question.ID,
					Answers:    h.ToolResponse.Answers,
					Declined:   e.Kind != events.KindPostTool,
				}
			}
			p.prompts = append(p.prompts[:i:i], p.prompts[i+1:]...)
			break
		}
	case events.KindUserPrompt, events.KindStop, events.KindStopFailure, events.KindUserInterrupt,
		events.KindSessionStart, events.KindSessionEnd:
		p.clearPromptsLocked()
	}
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
	if len(p.prompts) > 0 && isKeyPress(data) {
		p.questionTouched = true
	}
}

// isKeyPress reports whether input holds a key a person pressed, as
// opposed to terminal chatter (focus reports, replies to queries).
func isKeyPress(data []byte) bool {
	if len(data) == 1 && data[0] == 0x1b {
		return true // a lone Esc
	}
	for i := 0; i < len(data); i++ {
		b := data[i]
		if b == 0x1b {
			end := skipEscape(data, i)
			if end > i+1 && data[i+1] == '[' {
				switch data[end] {
				case 'A', 'B', 'C', 'D', 'Z': // arrows, shift-tab
					if end == i+2 {
						return true
					}
				}
			}
			i = end
			continue
		}
		if b >= 0x20 || b == '\r' || b == '\n' || b == '\t' || b == 0x03 {
			return true
		}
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
