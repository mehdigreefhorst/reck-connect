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

## Design

### Daemon: the open question (package `pty`, the pane)

- `Pane.RecordEvent` keeps `openQuestion`. It is **set** on a `permission_request` whose
  `tool_name` is `AskUserQuestion`: the parsed `tool_input` plus `ID` = that event's id. It is
  **cleared** on any later event except `notification`. So a permission prompt never yields an open
  question, and a prompt that comes on top of a question (a subagent's tool approval) clears it.
- `Pane.OpenQuestion() (Question, bool)` returns a copy, and only while the agent state is
  `attention`.

### Daemon: reading and answering (package `chats`, new file `question.go`)

- `ReadQuestion(m, l, chatID) (proto.ChatQuestion, error)` returns the open question, or one of these
  errors:
  - `ErrNoQuestion`: "That chat has no open question";
  - `ErrPermissionPrompt`: "That chat is waiting on a permission prompt; only the user answers those,
    in the pane". Attention without an open question means a permission prompt.
- `AnswerQuestion(m, l, req) (proto.ChatAnswerResponse, error)`:
  1. Find the chat. It must be a running Claude pane.
  2. **Build the keys before touching the chat** (a pure function, `answerKeys(q, answers)`):
     - one answer per question, in order;
     - each picks options by **label** (exact, case-insensitive) or **number** (1..N), or gives
       `other` text;
     - `other` is allowed only on a single-select question, sanitized to one line of at most 500
       bytes;
     - a multi-select question needs at least one option;
     - anything else answers 400 with the options listed, and nothing is typed;
     - a digit above `N+1` is never produced.
  3. Take the pane's input lock (as `Submit` does, with a deadline) and **re-check under the lock**
     that the open question's id is still `question_id`. If it isn't, answer `ErrQuestionChanged`
     ("The question in that chat changed since you read it; read it again"), with the new one.
  4. Type the keys one by one, 150 ms apart. A single-question single-select ends with its digit;
     otherwise `→` follows each multi-select, then `1` on the review screen.
  5. **Confirm:** wait up to 5 s for the pane's `post_tool` event for `AskUserQuestion`, and compare its
     `tool_response.answers` to what was meant.
     - Same: answered.
     - Different or missing: an error that says what Claude Code recorded, so the orchestrator
       tells the user instead of claiming success.
  6. **Log:** `slog.Info("chats: question answered", chat, question_id, orchestrator,
     orchestrator_machine, answers, confirmed)`, and the same as a pane event of a new kind
     `question_answered` (log only, no state change), so it is in the chat's event history too.
  7. **Notes** (optional): sent after a confirmed answer as an ordinary message (`Send`) that starts
     with "Note from the user with that answer:". The chat is mid-turn then, so Claude Code queues it
     for its next pause. Why not the question's own notes field: the TUI has no stable key for it
     (Esc/ctrl+g open other editors), and a queued message is plain to read in the pane.

### HTTP (behind the daemon bearer, like `/chats/send`)

- `GET /chats/question?chat_id=` returns `proto.ChatQuestion{question_id, chat_id, questions[]}`.
  It answers 409 for a permission prompt and 404 for no question.
- `POST /chats/question/answer` takes `proto.ChatAnswerRequest{chat_id, question_id,
  answers[{options[], other}], notes, orchestrator, orchestrator_machine}` and returns
  `proto.ChatAnswerResponse{answers{question: text}, notes_sent}`.
  - Errors use `writeChatError`'s mapping, plus 409 for a changed question.
  - The request types are separate from the response types, and both go in `proto.go` and `proto.ts`.

### Orchestrator

- **`read_question(chat)`** (action `read`): returns the question as text the model reads:

  ```
  question_id: ev_…
  1. [Header] Question? (one answer | several answers)
     1. Label: description
     …
     Other: free text allowed (single answer only)
  ```

- **`answer_question(chat, question_id, answers, notes?)`** (action `send`, the same trust as typing
  a message): the tool description says to answer only with what the user said, and to call
  `read_question` first.
- The `ErrChatNeedsUser` text on `send_message` now says: "If it is a question, use
  read_question / answer_question; a permission prompt only the user answers."
- **Mac chats:** two bridge ops, `question.read` and `question.answer`.
  - `peerBackend` calls them, and `bridge.ts` maps them onto two new `BridgeApi` methods that call the
    Mac daemon's same routes.
  - `ORCH_BRIDGE_OPS` grows by two.

### Not done

- **Codex:** it has no AskUserQuestion.
- **Free text on multi-select:** it doesn't work in the TUI. It's refused with a clear message.
- **More than 9 options:** the tool's limit is 4, so a digit is always one key.
- **Answering from the Mac app's UI:** out of scope.

## Tests (written first)

- `pty`: an open question is set by an AskUserQuestion `permission_request` and cleared by
  post_tool, stop, user_prompt or another permission_request. A Bash permission_request gives no open
  question. A notification keeps it.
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
  - notes are sent after the answer;
  - the log carries the orchestrator.
- `http`: both routes, including auth, 404, 409 and 400.
- `orchestrator`: both tools, the action mapping, the read_question text, and peer routing with a
  fake peer.
- `satellite`: `bridge.ts` maps both ops, and rejects bad args.

## After merge (Mehdi's go)

- **Station:** the daemon restart, together with #274.
- **Mac:** the app rebuild, which carries the Mac daemon and `bridge.ts`.
- **Live check:** a throwaway chat asks a question, and the orchestrator answers "option 2".
