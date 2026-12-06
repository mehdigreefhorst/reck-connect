# Plan: the orchestrator answers a chat's open question (#277)

## Goal

When a chat waits on an **AskUserQuestion**, the user can tell the orchestrator "option 2" and the
orchestrator answers it, on station and Mac chats alike. Today `send_message` is refused there
(`chats.ErrChatNeedsUser`) and the user has to go to the pane.

## Limits (proposed by the orchestrator, built in; Mehdi confirms)

1. **Only AskUserQuestion.** A permission prompt (tool approval, plan approval, trust, bypass) is
   never answered: only the user clicks those.
2. **The orchestrator sees the full question first.** It gets every question with its header, options
   and descriptions, so it can match what the user said.
3. **A changed question is refused.** The orchestrator answers a `question_id`. If the chat's open
   question is no longer that one, nothing is typed.
4. **Every answer is logged with who gave it:** the orchestrator id and machine, the chat, and the
   answers.

## What was established live (Claude Code 2.1.337, a throwaway session on the station)

- **Hooks.** When the question shows, `PreToolUse` and then `PermissionRequest` fire, both with
  `tool_name: "AskUserQuestion"` and the full `tool_input` (`questions[]` with `question`, `header`,
  `options[{label, description}]`, `multiSelect`). The pane goes to `attention` on that
  `permission_request`, which is why `send_message` refuses. Once answered, `PostToolUse` carries
  `tool_response.answers` (`{question text: "Label"}`, multi as `"A, C"`, free text verbatim).
- **Keys** (the question screen lists the options, then "Type something" (= Other), then
  "Chat about this"):
  - single-select: the digit `k` (1..N) picks option k and moves to the next question;
  - free text on a single-select: the digit `N+1`, the text, then Enter;
  - multi-select: digits toggle, `→` (ESC [ C) moves on;
  - with more than one question, or any multi-select, a review screen follows: `1` = "Submit answers";
  - one question, single-select: the digit submits at once (no review screen).
- **Risks seen:**
  - **A wrong digit declines the question.** `N+2` is "Chat about this", which declines it. Text typed
    after that lands in the chat's input as a queued message.
  - **Free text in a multi-select doesn't work.** In the probe it left the answer empty.

## Design (revised after the independent plan review)

The review found two critical holes, which this design closes:
- **C1:** a question could open while a permission prompt is still on screen.
- **C2:** the user can decline a question with Esc, which fires **no hook** (probed). Keys sent after
  that would go into the input box.

Further probes:
- `PermissionRequest` carries no `tool_use_id`.
- Multi-select answers come back in **toggle order** ("Cherry, Apple").

### Daemon: open prompts and the open question (package `pty`, new file `question.go`)

**Open prompts.** The pane keeps a list of open prompts, recorded in `RecordEvent` after the stale
check and before the state switch:
- **Added** by every `permission_request`, keyed by tool name plus canonical `tool_input` (unmarshal,
  then marshal again: map keys sorted).
- **Removed** by `post_tool`, `post_tool_failure` or `permission_denied` with the same key.
- **All cleared** by `user_prompt`, `stop`, `stop_failure`, `user_interrupt`, `session_start`,
  `session_end`, by `Start`, and by `finalizeHibernate`.

**The open question.** A prompt for `AskUserQuestion` carries a `Question{ID: the event id,
ToolUseID: from the matching pre_tool, Input}`.

`Pane.OpenQuestion()` returns it only when all of these hold:
- the agent state is `attention`;
- **it is the only open prompt** (closes C1, and M6 for `Send`: see below);
- the user has not pressed a key in the pane since it opened (closes C2).

**The user's keys.** `Pane.Write`, the path of every keystroke from the app, clears the question when
the bytes contain a real key: a printable character, Enter, Tab, Ctrl-C, a lone Esc, or an arrow.
Terminal chatter (focus reports, terminal replies) does not count. A question the user has touched is
theirs.

**Outcome.** When the question's prompt is removed, the pane records an `Outcome{QuestionID, Answers
map, Declined}`:
- the answers come from `post_tool`'s `tool_response.answers`;
- `Declined` is set when the prompt is removed by `post_tool_failure` or `permission_denied`.

**Raw key writes.** `Pane.WriteKeys(b)` writes to the backend without the draft or turn tracking, so
answering leaves no fake draft or user turn behind (H2). On a sleeping pane it returns
`ErrPaneHibernated`, and it never wakes one (H3).

**`chats.Send`** refuses while the pane has any open prompt, not only while it is `attention`. This
closes M6: a subagent's tool event used to make a chat with a dialog on screen look `working`.

### Daemon: answering (package `chats`, new file `question.go`)

- **`answerKeys(q, answers)`**, a pure function:
  - exactly one answer per question;
  - an option is matched by its exact label first, case-insensitive, then by its number (1..N);
  - `other` is allowed only on a single-select question: one line, tabs and control characters
    removed, at most 500 bytes;
  - a multi-select question needs at least one option, and repeats are removed;
  - questions with the same text are refused (the answers are keyed by that text);
  - a question with N+1 > 9 is refused;
  - it returns the key steps and the expected answers (multi-select joined with ", " in the given
    order).
- **`AnswerQuestion(m, l, req)`:**
  1. Find the chat. It must be a running, not waking, Claude pane.
  2. Build the keys, so a bad answer is refused before anything is typed.
  3. Take the input lock (deadline 2 s). `OpenQuestion()` must return `question_id`; otherwise answer
     `ErrQuestionChanged`, or `ErrNoQuestion` / `ErrPermissionPrompt`.
  4. Subscribe to the pane's output. Type the keys 150 ms apart, the free text as one write, using
     `WriteKeys`.
     - **Before every key**, `OpenQuestion()` must still be that id. Otherwise stop, with an error
       that says which keys were already typed (H4).
     - **Before the final review-screen `1`**, "Submit answers" must have shown in the output since
       typing began (H1).
  5. **Confirm:** wait up to 4 s for the question's Outcome.
     - Declined: an error.
     - Answers equal to the expected ones: success.
     - Anything else: an error that says what Claude Code recorded.
  6. **Log:** `slog.Info("chats: question answered", chat, question_id, orchestrator,
     orchestrator_machine, answers, outcome)`. That goes to the journal. There is no new event kind
     (S2).
- **Notes are dropped from the tool (S1).** After a confirmed answer the orchestrator sends the
  user's notes with `send_message`. The chat is then mid-turn, so the message queues. This keeps
  the bridge call within its 14 s budget: lock 2 s + keys about 2 s + confirmation 4 s.

### HTTP (behind the daemon bearer)

- **`GET /chats/read`:** `ChatReadResponse` gains `question` (`ChatQuestion{question_id, questions[]}`),
  present only when `OpenQuestion()` gives one. The question text comes from the chat, so control
  characters are removed. This replaces a separate read route (S3).
- **`POST /chats/question/answer`:** takes `ChatAnswerRequest{chat_id, question_id,
  answers[{options[], other}], orchestrator, orchestrator_machine}` and returns
  `ChatAnswerResponse{answers}`.
  - 400 for a bad answer, 409 for a changed question or a prompt that isn't a question, 404 for no
    question, 502 when the answer wasn't confirmed.
  - The errors are plain text sentences, as now.

### Orchestrator

- **`read_chat`** prints the open question under the messages:

  ```
  Open question (question_id ev_…), written by the chat:
  1. [Header] Question? (one answer | several answers)
     1. Label: description
     …
     Other: free text allowed (single answer only)
  ```

- **`answer_question(chat, question_id, answers)`** (action `send`):
  - Its description says: answer only with what the user said, call `read_chat` first, send notes
    afterwards with `send_message`, and a permission prompt is never answerable.
- **The `send_message` refusal** says: "If it is a question, read_chat shows it and answer_question
  answers it; a permission prompt only the user answers."
- **Mac chats:** one new bridge op, `question.answer`.
  - `peerBackend.Answer` calls it, and `bridge.ts` checks the arguments (`question_id`, the
    shape of `answers`, `ORCH_ID` / `MACHINE_ID`) and calls a new `ApiClient.answerQuestion`.
  - `ORCH_BRIDGE_OPS` grows by one.
  - An older Mac app answers "operation not allowed", which the orchestrator reads as "update the
    Mac app".

### Not done

- **Codex:** it has no AskUserQuestion.
- **Free text on multi-select:** it doesn't work in the TUI, so it's refused.
- **Notes inside the answer:** sent afterwards with `send_message` instead.
- **A question while background subagents raise prompts:** it fails safe ("answer it in the pane").
- **A question from before a daemon restart:** the pane is `attention` with no question known. It is
  reported as "a permission prompt, or a question from before a restart: answer it in the pane".

## Tests (written first)

- `pty`: the open-prompts list and the open question.
  - Set by an AskUserQuestion `permission_request`; cleared by post_tool, stop, user_prompt or
    session_start.
  - **Not answerable while another prompt is open,** in either order.
  - A Bash prompt gives no question. A notification keeps it.
  - The user's key in `Write` clears it; chatter doesn't.
  - Outcome: answers from post_tool, Declined from permission_denied.
  - `WriteKeys` leaves no draft, and refuses a sleeping pane.
  - A stale replayed event changes nothing.
- `chats`, `answerKeys` (table-driven):
  - single-select by label, by number, and with other;
  - multi-select with two options;
  - two questions with a review screen;
  - errors: unknown label, number out of range, other on multi-select, empty multi-select, wrong
    answer count, newline in other.
  - The `N+2` digit is never produced.
- `chats`, `AnswerQuestion` with a fake typist and events:
  - keys typed in order, and confirmed by a fake post_tool;
  - a changed question gets 409 and nothing typed;
  - a permission prompt is refused and nothing typed;
  - a missing confirmation errors, saying what was recorded;
  - a change after the first key stops the typing;
  - no "Submit answers" on screen means the final key is not pressed;
  - the log carries the orchestrator.
- `http`: `/chats/read` with a question, and the answer route, including auth, 404, 409 and 400.
- `orchestrator`: `answer_question`, the action mapping, the question in `read_chat`'s text, and
  peer routing with a fake peer.
- `satellite`: `bridge.ts` maps `question.answer`, and rejects bad args.

## After merge (Mehdi's go)

- **Station:** the daemon restart, together with #274.
- **Mac:** the app rebuild, which carries the Mac daemon and `bridge.ts`.
- **Live check:** a throwaway chat asks a question, and the orchestrator answers "option 2".

## Code review of #278, and what changed

1. **High: a permission prompt can reach the screen before its hook reaches the daemon.** Three guards
   now cover it.
   - **Other work in the chat:** any other tool's hook (a subagent) moves the chat out of `attention`,
     so the question is no longer answerable.
   - **A dialog on screen:** typing stops if "Do you want to" shows in the output while answering.
   - **Waiting for the redraw:** every key waits for the chat to redraw after the last one.
   - **What remains:** a prompt can still show up within one key's redraw, before its hook arrives.
     Claude Code only raises a prompt from tool activity, and that activity already blocks answering.
     This is accepted.
2. **`isKeyPress` was inverted.** Every escape sequence a person can send now counts as a key. Only
   terminal reports (focus, cursor, device, mouse, OSC/DCS) don't.
3. **A key less than 1 s before the question's hook arrived** makes the question the user's.
4. **The redraw wait.** Raw output can't show which question is on screen: Claude Code redraws only
   the characters that change (probed). So instead of looking for the next question's text, the daemon
   waits for the redraw that follows each key. No redraw within 1.5 s means it stops.
5. **A tool result whose input changed** (updatedInput, a rewriting hook) leaves its prompt open, so
   `send_message` waits until the turn ends.
   - An earlier fix let such a result resolve the oldest prompt for the same tool. The re-review found
     that this let a subagent's unrelated call of that tool clear a dialog still on screen, so it was
     reverted.
   - Waiting is the safe side.
6. **Words the daemon watches the screen for.** A question whose own text holds "Submit answers" or
   "Do you want to" is refused before any key: either phrase would trip the screen checks while it is
   answered. "Submit answers" must also show after the key that comes before the review screen.
7. **Free text made only of control characters** is refused.
