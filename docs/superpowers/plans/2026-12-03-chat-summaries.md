# Chat summaries Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Every Claude chat writes its own summary when it settles after real work; the orchestrator is told only about turns it started, with that summary; summaries are read from a corner-button panel; the report-back toggle is gone.

**Architecture:** A daemon-side scheduler (`daemon/internal/summaries`) watches every non-hidden Claude pane. When a pane has been quiet long enough and has real work since its last summary, it starts an interactive fork of the chat (`claude --resume <sid> --fork-session`) through the pane launcher, reads the answer from the fork's transcript, cleans up, stores the summary per session, and, for turns the orchestrator started, hands it to the existing orchestrator `Reporter`. The app reads summaries over HTTP and shows them in a panel opened from a new corner button.

**Tech Stack:** Go daemon (`daemon/`), shared types (`proto/proto.go`, `proto/proto.ts`), `client-core`, Electron/TypeScript app (`satellite/`, vitest + jsdom, Playwright).

**Spec:** `docs/superpowers/specs/2026-12-03-chat-summaries-design.md`

**Execution order:** Task 0 first (a bug fix the owner asked for now; it ships on its own branch and PR), then Tasks 1 to 10. Then Part B (smart hibernation, Tasks B1 to B2) and Part C (orchestrator settings and extra orchestrators, Tasks C1 to C3), each on its own branch and PR off `main`. Part C's turn origin (Task C3) extends Task 2, so Part C goes after Tasks 1 to 10.

**Branch / worktree:** `feat/chat-summaries` in `~/reck-work/reck-connect/.claude/worktrees/summaries`, draft PR #209 (closes #208).

## Global Constraints

- Quiet windows: report trigger `1 * time.Minute`; settle trigger `10 * time.Minute`. Settle cap: one automatic settle summary per chat per `30 * time.Minute`. Report-trigger summaries are never capped.
- Real work since the last summary: `>= 5` tool calls, or any file edit (tool `Edit`, `MultiEdit`, `Write`, `NotebookEdit`), or `>= 2000` characters of assistant text.
- Quiet = for the whole window: agent not working, no pane input, no pane output, no transcript write.
- Fork limits: `90 * time.Second` per fork; at most `2` forks at once per daemon. Summary at most 150 words.
- Fork launch: the pane's live argv minus `--session-id`, `--name`, `-n`, `--resume`, `-r`, `--continue`, `-c`, `--remote-control`, `--dangerously-skip-permissions`, `--permission-mode` (and their `=` forms), plus `--model <last assistant model>`, `--resume <sid> --fork-session --session-id <new uuid>`, and the request as the positional prompt. Cwd: the session's runtime cwd. Env: `paneBaseEnv()` plus `TERM=xterm-256color`, no `RECK_*`, no `RECK_ORCH_TOKEN`.
- Never summarise: hidden projects (`pty.IsHiddenProjectID`), Codex panes, shell panes.
- Keep the newest `100` summaries per session.
- Summary text reaching the orchestrator stays one line (existing `flatten`); in the app it is rendered with `textContent` only.
- Measured facts this rests on (Claude Code 2.1.335, station): interactive fork with these flags reads the pane's full prompt cache (65.6k/66.6k; 348.6k on a large chat); `--settings {"disableAllHooks":true}` and `claude -p` break the cache, so neither is used. A fork appends its prompt to `~/.claude/history.jsonl`; the daemon removes that line.
- Commits end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`; PR body ends with `🤖 Generated with [Claude Code](https://claude.com/claude-code)`.

## Review Focus

1. The user types in a chat right after the orchestrator's turn: that next turn is the user's and must not be reported (Task 2 test `TestTurnOrigin_UserSubmitAfterOrchestrator`).
2. A chat that keeps ending turns (a loop or a long build) must get no summary and no report until it is quiet for the full window (Task 6 test `TestScheduler_BusyChatNeverSummarised`).
3. The fork writes a `tool_use`: it is killed at once, nothing it might do is waited for, and the stored entry is an excerpt (Task 5 test `TestFork_KilledOnToolUse`).
4. A daemon crash mid-fork leaves a process, a transcript and a `history.jsonl` line: the boot sweep removes all three (Task 5 test `TestSweep_RemovesLeftovers`).
5. Summary text with escape sequences, newlines or a forged `[reck report]` prefix reaches the orchestrator as one flattened line and the app as plain text (Task 6 test `TestReportLine_SummaryIsFlattened`, Task 9 test `renders summary text as plain text`).

---

### Task 0: A daemon restart brings awake chats back awake

**Bug:** on daemon start, `restoreProjectOrphans` (`daemon/internal/pty/manager.go`, the `dormant := e.Kind == proto.PaneKindClaude && m.hibernateWindow() > 0` line) registers every previously-live Claude session as sleeping. The session row (`sessions.Entry`) only has `WasLive`, which is true for awake and sleeping chats alike, so the daemon cannot tell them apart.

**Branch:** `fix/restore-awake-state` off `main`, own worktree, own issue and PR.

**Files:**
- Modify: `daemon/internal/sessions/sessions.go` (`Entry.Awake *bool` with `json:"awake,omitempty"`; `func (s *Store) SetAwake(projectID, identity string, awake bool) error`), `daemon/internal/pty/manager_hibernate.go` (hibernate sets `false`; a successful wake sets `true`), `daemon/internal/pty/manager.go` (spawn and resume paths set `true`; `restoreProjectOrphans` decides per row)
- Test: `daemon/internal/sessions/sessions_test.go`, `daemon/internal/pty/manager_hibernate_test.go`, `daemon/internal/pty/restore_awake_test.go`

**Rules:**
- `Awake == true` and the row is a Claude session: spawn it at boot (`CreatePaneWith`, as with hibernation off).
- `Awake == false`: register it sleeping (`registerDormant`).
- `Awake == nil` (rows written before this fix): follow the hibernation setting, as before the fix (running with hibernation off; sleeping with it on). Settled in the #214 review: with hibernation off there is no sleeping state to restore to.
- Daemon shutdown must not touch `Awake`: panes killed because the daemon stops keep the value they had.
- Memory guard: awake rows are restored newest `LastActiveAt` first; before each spawn, if `MemAvailable` (from `/proc/meminfo`; on macOS skip the check) is below 25% of total memory, the rest come back sleeping and the boot log says how many.

- [ ] **Step 1:** Tests:
  - `TestStore_SetAwakeRoundTrip` and `TestStore_LoadsRowsWithoutAwake` (nil).
  - `TestHibernate_MarksAsleep`, `TestWake_MarksAwake`.
  - `TestRestore_AwakeRowsSpawnAndSleepingRowsStayDormant`: two rows, one `Awake:true`, one `Awake:false`; after `RestoreOrphans` the first pane is running, the second hibernated.
  - `TestRestore_LegacyRowsStayDormant`.
  - `TestShutdown_KeepsAwakeFlag`: stop the manager with a running pane; its row still has `Awake:true`.
  - `TestRestore_MemoryGuardSendsRestToSleep` (inject the memory reader).
- [ ] **Step 2:** `cd daemon && go test ./internal/sessions ./internal/pty -run 'Awake|Restore_|Hibernate_Marks|Wake_Marks|Shutdown_Keeps'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Same command, then `go test ./...`. Expected: PASS apart from the known flakes.
- [ ] **Step 5:** Commit `fix(daemon): a restart brings awake chats back awake`, push, open the PR (`Closes #<issue>`), and ask the owner before merging and before restarting the station.

### Task 1: Remove the report-back toggle

**Files:**
- Modify: `daemon/internal/pty/manager.go` (delete `reportBackFor`, `PaneReportBack`, `SetPaneReportBack`, `reportBackDefault`), `daemon/internal/pty/session_switch.go`, `daemon/internal/sessions/sessions.go` (`Entry.ReportBack` removed; old JSON with the field must still load), `daemon/internal/chats/{chats.go,manager_source.go,reports.go}`, `daemon/internal/http/{router.go,chats.go}` (route `PUT /panes/{id}/report-back` gone), `daemon/internal/orchestrator/{mcp.go,tools.go,backend.go,prompt.go}` (tool `set_report_back`, op `pane.report_back`), `daemon/cmd/reck-stationd/main.go` (flag `report-back-default`), `proto/proto.go`, `proto/proto.ts`, `proto/proto.md` (`Pane.report_back`, `Chat.report_back`, `OrchOpPaneReportBack`), `client-core/src/api/client.ts` (`setPaneReportBack`), `satellite/renderer/src/{boot.ts,ui/pane-layout.ts,ui/paneControls.ts,ui/icons.ts,styles.css,layout/pane-sleep.ts,orchestrate/bridge.ts,orchestrate/pane-sleep-feed.ts}`, `satellite/e2e/{mock-daemons.ts,orchestrate.spec.ts}`, docs listed by `grep -rln report.back docs`.
- Delete: `daemon/internal/pty/report_back_test.go`, `daemon/internal/sessions/report_back_test.go`, report-back cases in the other tests.
- Test: `daemon/internal/sessions/sessions_test.go`, `satellite/renderer/src/ui/paneControls.test.ts`, `satellite/renderer/src/orchestrate/bridge.test.ts`

**Interfaces:**
- Produces: no report-back anywhere; `proto.ORCH_BRIDGE_OPS` has nine ops. The turn-end reporter is temporarily "report nothing" until Task 6 wires the scheduler.

- [ ] **Step 1:** Write `TestStore_LoadsRowsWithRetiredReportBackField` (a sessions file containing `"report_back":false` loads, and the row round-trips without the field) and, in `paneControls.test.ts`, `it("has no report-back button")` asserting `ensureReportBackButton` is not exported and `.pane-controls-report-back` never appears after `PaneLayout` mounts a Claude pane. In `bridge.test.ts` the `CASES` table loses `pane.report_back`, so the "covers exactly the operations" test fails until the op is removed.
- [ ] **Step 2:** Run `cd daemon && go test ./internal/sessions -run RetiredReportBack` and `cd satellite && npx vitest run renderer/src/ui/paneControls.test.ts renderer/src/orchestrate/bridge.test.ts`. Expected: FAIL.
- [ ] **Step 3:** Remove every listed piece. `NewEventReporter` becomes a no-op for now. Keep the corner-stack `order` rule slot 6 free for Task 9.
- [ ] **Step 4:** `go build ./... && go vet ./... && go test ./...`; `cd satellite && pnpm typecheck && npx vitest run && RECK_E2E_PORT=5273 pnpm test:e2e`. Expected: PASS apart from the known flakes (`TestDeletePane_clearsWasLive`; the 10 local `rsync-copy`/`project-push` unit failures).
- [ ] **Step 5:** Commit `refactor: remove the report-back toggle`.

### Task 2: Who started the turn

**Files:**
- Create: `daemon/internal/pty/turn_origin.go`
- Modify: `daemon/internal/pty/unsubmitted.go` (`noteInputLocked`), `daemon/internal/chats/send.go`
- Test: `daemon/internal/pty/turn_origin_test.go`, `daemon/internal/chats/send_test.go`

**Interfaces:**
- Produces: `type TurnOrigin int` with `OriginNone`, `OriginUser`, `OriginOrchestrator`; `func (p *Pane) TurnOrigin() (TurnOrigin, time.Time)` (origin and when that prompt was submitted); `func (p *Pane) MarkOrchestratorTurn(at time.Time)`.

- [ ] **Step 1:** Tests:
  - `TestTurnOrigin_UserSubmit`: writing `"hi\r"` to a started pane gives `OriginUser`.
  - `TestTurnOrigin_UserSubmitAfterOrchestrator`: `MarkOrchestratorTurn(t0)` then a user write of `"x\r"` gives `OriginUser`.
  - `TestTurnOrigin_TypingWithoutSubmitKeepsOrigin`: `MarkOrchestratorTurn`, then `"abc"` without CR keeps `OriginOrchestrator`.
  - `TestSend_MarksOrchestratorTurn` in `send_test.go`: after `chats.Send` returns, `TurnOrigin()` is `OriginOrchestrator`.
- [ ] **Step 2:** `go test ./internal/pty -run TurnOrigin; go test ./internal/chats -run MarksOrchestratorTurn`. Expected: FAIL (undefined).
- [ ] **Step 3:** In `noteInputLocked`, a submit (CR outside a bracketed paste, the case where `scanUnsubmitted` clears `pending`) sets origin `OriginUser` and its time. `chats.Send` calls `MarkOrchestratorTurn(time.Now())` after its Enter write.
- [ ] **Step 4:** Same commands. Expected: PASS.
- [ ] **Step 5:** Commit `feat(pty): remember who submitted the last prompt`.

### Task 3: Activity and real work

**Files:**
- Create: `daemon/internal/summaries/work.go`, `daemon/internal/summaries/quiet.go`
- Modify: `daemon/internal/pty/pane.go` (record `lastOutputAt` in the read loop; add `func (p *Pane) LastOutputAt() time.Time`)
- Test: `daemon/internal/summaries/work_test.go`, `daemon/internal/summaries/quiet_test.go`, fixtures under `daemon/internal/summaries/testdata/`

**Interfaces:**
- Produces:
  - `type Work struct { ToolCalls, FileEdits, ReplyChars int; Last time.Time }`; `func WorkSince(transcriptPath string, since time.Time) (Work, error)`; `func (w Work) Real() bool` (thresholds from Global Constraints).
  - `type Activity struct { Working bool; LastInput, LastOutput, TranscriptMod time.Time }`; `func (a Activity) QuietSince() time.Time` (latest of the three times); `func (a Activity) QuietFor(now time.Time) time.Duration` (0 while `Working`).
  - `func LastModel(transcriptPath string) string` (the `message.model` of the last assistant line, "" if none).
  - `func LastReplyExcerpt(transcriptPath string, max int) string` (start and end of the last assistant text, joined with " … ", at most `max` runes).

- [ ] **Step 1:** Tests with fixture transcripts (assistant lines with `tool_use` blocks named `Bash`, `Edit`, `Write`; text blocks; timestamps before and after `since`):
  - `TestWorkSince_CountsOnlyAfterSince`.
  - `TestWork_Real`: `{ToolCalls:4}` false; `{ToolCalls:5}` true; `{FileEdits:1}` true; `{ReplyChars:1999}` false; `{ReplyChars:2000}` true.
  - `TestActivity_QuietFor`: working gives 0; otherwise `now - latest`.
  - `TestLastModel`.
  - `TestLastReplyExcerpt_KeepsStartAndEnd`.
- [ ] **Step 2:** `go test ./internal/summaries`. Expected: FAIL (package missing).
- [ ] **Step 3:** Implement. Reuse the line scanner in `daemon/internal/chats/transcript.go` by moving its JSONL record types into `summaries` only if import cycles allow; otherwise parse locally (summaries must not import `chats`, because `chats` will import `summaries` in Task 7).
- [ ] **Step 4:** Same command. Expected: PASS.
- [ ] **Step 5:** Commit `feat(summaries): measure activity and real work`.

### Task 4: Summary store

**Files:**
- Create: `daemon/internal/summaries/store.go`
- Test: `daemon/internal/summaries/store_test.go`

**Interfaces:**
- Produces: `type Entry struct { At time.Time; Since time.Time; Trigger string /* "report" | "settle" | "now" */; Outcome string /* "finished" | "failed" | "" */; Kind string /* "summary" | "excerpt" */; Text string; Model string; CacheRead, InputTokens int }`. `func NewStore(dir string) *Store`; `(*Store) Append(projectID, sessionID string, e Entry) error`; `(*Store) List(projectID, sessionID string, before time.Time, limit int) ([]Entry, error)` (newest first; zero `before` = from newest); `(*Store) Latest(projectID, sessionID string) (Entry, bool)`; `(*Store) RemoveProject(projectID string) error`.
- File layout: `<dir>/<projectID>/<sessionID>.jsonl`, one JSON object per line, append with `O_APPEND`, trimmed to the newest 100 by atomic rewrite when it passes 120 lines. A mutex per file.

- [ ] **Step 1:** Tests: `TestStore_AppendListNewestFirst`, `TestStore_ListBeforePaginates`, `TestStore_TrimsTo100`, `TestStore_RejectsPathEscape` (project or session id with `/` or `..` is an error), `TestStore_ConcurrentAppends` (50 goroutines, all lines present and parseable).
- [ ] **Step 2:** `go test ./internal/summaries -run Store`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Expected: PASS, also with `-race`.
- [ ] **Step 5:** Commit `feat(summaries): store summaries per session`.

### Task 5: The fork

**Files:**
- Create: `daemon/internal/summaries/fork.go`, `daemon/internal/summaries/fork_args.go`, `daemon/internal/summaries/sweep.go`, `daemon/internal/summaries/testdata/fake-claude.sh`
- Modify: `daemon/internal/pty/pane.go` (add `func (p *Pane) LaunchArgv() []string`, a copy of the argv the child was started with, from `Cmd.Args` or the launcher request)
- Test: `daemon/internal/summaries/fork_args_test.go`, `daemon/internal/summaries/fork_test.go`, `daemon/internal/summaries/sweep_test.go`

**Interfaces:**
- Consumes: `LastModel` (Task 3).
- Produces:
  - `func ForkArgv(paneArgv []string, sessionID, newID, model, prompt string) []string`.
  - `type ForkRequest struct { PaneArgv []string; Cwd string; Env []string; SessionID, Model string; Since time.Time; ProjectsDir, HistoryPath string }`.
  - `type ForkResult struct { Text string; CacheRead, InputTokens int }`.
  - `type Forker struct { Spawn func(argv []string, cwd string, env []string) (Proc, error); StateFile string; Timeout time.Duration; Now func() time.Time }`, with `type Proc interface { Pid() int; Kill() error; Wait() error }`.
  - `(*Forker) Run(ctx context.Context, req ForkRequest) (ForkResult, error)`.
  - `func Sweep(stateFile, projectsDir, historyPath string) error`.
  - `const SummaryPrompt` (below).
  - Errors: `ErrForkToolUse`, `ErrForkTimeout`.
- `SummaryPrompt` (exact; `%s` is the previous summary's time in RFC 3339, or "the start of this chat"): `Do not use any tool. Summarise the work in this conversation since %s for someone who did not watch it, in at most 150 words, in three parts: what was done; the result; "Decisions for you:" followed by a list of the decisions the user still has to make (write "none" if there are none). Plain text only.`

- [ ] **Step 1:** Tests:
  - `TestForkArgv` (table): removes every flag listed in Global Constraints in both spaced and `=` forms, keeps `--append-system-prompt <text>`, `--effort`, `--chrome` and unknown flags, and appends `--model m --resume sid --fork-session --session-id new <prompt>`.
  - `TestFork_ReadsAnswerAfterOwnRequest`: the fake claude writes a copy of a fixture chat whose last assistant line has `stop_reason:end_turn`, then the request line, then an answer; `Run` returns the answer, not the copied line.
  - `TestFork_KilledOnToolUse`: the fake writes a `tool_use` after the request; `Run` returns `ErrForkToolUse` within 1 s and the process is killed.
  - `TestFork_Timeout`: the fake writes nothing; with `Timeout: 300*time.Millisecond`, `ErrForkTimeout`.
  - `TestFork_CleansUp`: after `Run`, the fork's `<new>.jsonl`, `<new>/` directory, `session-env/<new>` and the `history.jsonl` line holding `SummaryPrompt`'s first 40 characters are gone; other history lines are untouched; the state file is empty.
  - `TestSweep_RemovesLeftovers`: a state file naming a live dummy process (`sleep 60`) and a fork id; `Sweep` kills it and removes its files and history line.
- [ ] **Step 2:** `go test ./internal/summaries -run 'Fork|Sweep'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
  - The fork transcript is `<ProjectsDir>/<sessions.EncodeCwd(cwd)>/<newID>.jsonl`, polled every 200 ms.
  - The request line is the first `type:"user"` line whose text equals the prompt.
  - The answer is the first later assistant line with a `text` block and `stop_reason` `end_turn` (concatenate the text blocks of consecutive assistant lines sharing a `message.id`).
  - Read `usage.cache_read_input_tokens` and `input_tokens` from the answer line.
  - Record `{pid, newID, cwd, startedAt}` in `StateFile` before spawning; remove the record after cleanup.
  - In production, `Spawn` goes through the pane launcher (`internal/launcher`, as `pty.Pane.Start` does) with a 120×40 pty, and its output is drained.
- [ ] **Step 4:** Same command with `-race`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(summaries): fork a chat to write its summary`.

### Task 6: Scheduler and reports

**Files:**
- Create: `daemon/internal/summaries/scheduler.go`
- Modify: `daemon/internal/chats/reports.go` (`NewEventReporter` now feeds the scheduler; delete the 300-rune quote), `daemon/internal/orchestrator/reporter.go` (`FormatReport` uses `ChatReport.Summary`), `proto/proto.go` (`ChatReport.Last` renamed `Summary`, plus `SummaryKind string`), `daemon/cmd/reck-stationd/main.go` (build store, forker, scheduler; run `Sweep` at boot; tick every 15 s)
- Test: `daemon/internal/summaries/scheduler_test.go`, `daemon/internal/orchestrator/reporter_test.go`

**Interfaces:**
- Consumes: Tasks 2 to 5.
- Produces:
  - `type PaneView struct { ProjectID, ProjectName, ChatID, ChatName, SessionID, TranscriptPath, Cwd string; Hidden, Claude bool; Origin pty.TurnOrigin; OriginAt time.Time; Activity Activity; Argv, Env []string }`.
  - `type Scheduler struct { Panes func() []PaneView; Store *Store; Forker *Forker; Report func(proto.ChatReport); Now func() time.Time; MaxForks int }`.
  - `(*Scheduler) TurnEnded(v PaneView, outcome string)` (from the hook: `finished` or `failed`).
  - `(*Scheduler) NeedsYou(v PaneView, detail string)`.
  - `(*Scheduler) Tick(ctx context.Context)`.
  - `(*Scheduler) SummariseNow(ctx context.Context, projectID, sessionID string) error`.
  - `(*Scheduler) Busy(projectID, sessionID string) bool` (a fork is running for it).
- Rules (from the spec):
  - **Report trigger:** an orchestrator turn has ended (`Origin == OriginOrchestrator` at `TurnEnded`), then 1 min quiet. If the work since the last summary is real work, fork, store with `Trigger:"report"`, and report with the summary. If not, report with `LastReplyExcerpt(…, 1500)` and store nothing. If the fork fails, report and store the excerpt as `Kind:"excerpt"`. No cap.
  - **Settle trigger:** 10 min quiet, real work since the latest entry's `At`, and the latest `Trigger:"settle"` entry is older than 30 min. Fork, then store with `Trigger:"settle"`. No report.
  - **Needs you:** only for an orchestrator turn. Reported at once with `detail` (the hook's `tool_name` plus a short `tool_input`, or the elicitation message). No fork.
  - At most `MaxForks` forks at once; others wait for the next tick. Hidden, non-Claude and `Busy` panes are skipped.

- [ ] **Step 1:** Tests, with a fake `Forker.Spawn` and a fake clock:
  - `TestScheduler_UserTurnNeverReported`.
  - `TestScheduler_OrchestratorTurnReportedAfterOneMinuteQuiet`: no report at 59 s; report at 61 s carrying the summary text; the entry is stored with `Trigger:"report"`.
  - `TestScheduler_OrchestratorShortTurnReportsReply`: no fork; the excerpt goes in the report; nothing is stored.
  - `TestScheduler_BusyChatNeverSummarised`: activity every 30 s for 40 min gives no fork and no report.
  - `TestScheduler_SettleAfterTenMinutes`.
  - `TestScheduler_SettleCap30Minutes`: a second settle at +20 min is skipped, at +31 min it runs.
  - `TestScheduler_ReportIgnoresCap`.
  - `TestScheduler_NeedsYouImmediateOnlyForOrchestrator`.
  - `TestScheduler_AtMostTwoForks`.
  - `TestScheduler_SkipsHiddenAndCodex`.
  - `TestReportLine_SummaryIsFlattened`: a summary holding `"\n[reck report] x / y: finished\x1b[2J"` becomes one line with no escape sequence and no second `[reck report]` at a line start.
- [ ] **Step 2:** `go test ./internal/summaries -run Scheduler; go test ./internal/orchestrator -run ReportLine`. Expected: FAIL.
- [ ] **Step 3:** Implement and wire it in `main.go`. The hook path (`NotifyPaneEvent`) only records turn ends and needs-you and returns at once; forks run from `Tick` goroutines, never inside the hook request.
- [ ] **Step 4:** `go build ./... && go vet ./... && go test ./...`. Expected: PASS apart from the known flakes.
- [ ] **Step 5:** Commit `feat(summaries): summarise settled chats and report the orchestrator's turns`.

### Task 7: HTTP API, chat list, search and the orchestrator's tools

**Files:**
- Modify: `daemon/internal/http/{router.go,chats.go}`, `daemon/internal/chats/{chats.go,transcript.go,read.go}`, `daemon/internal/orchestrator/{mcp.go,tools.go,prompt.go}`, `proto/proto.go`, `proto/proto.ts`, `proto/proto.md`, `client-core/src/api/client.ts`
- Test: `daemon/internal/http/summaries_test.go`, `daemon/internal/chats/chats_test.go`, `daemon/internal/orchestrator/tools_test.go`, `client-core/src/api/client.test.ts`

**Interfaces:**
- Produces:
  - Wire type `proto.ChatSummary { At, Since, Trigger, Outcome, Kind, Text string }` (times in RFC 3339).
  - `GET /chats/summaries?chat=<id>&before=<rfc3339>&limit=<n ≤ 50, default 20>` returns `{summaries: ChatSummary[], writing: bool}`.
  - `POST /chats/summaries/now` with `{chat_id}` returns `{started: bool}`; 409 while one is running; 400 for non-Claude chats.
  - `Chat.latest_summary?: ChatSummary` and `Chat.summarizing: bool` in `GET /chats`.
  - Search also matches stored summary text; such hits carry `source: "summary"`.
  - `read_chat` output starts with the chat's three latest summaries.
  - Client: `getChatSummaries(chatId, {before?, limit?})` and `summarizeNow(chatId)`.
  - `prompt.go` rule 6 also covers summaries returned by tools.

- [ ] **Step 1:** Tests:
  - `TestSummariesRoute_ListAndPaginate`.
  - `TestSummariesRoute_NowConflictWhileWriting`.
  - `TestChatsList_CarriesLatestSummary`.
  - `TestSearch_MatchesSummaries`.
  - `TestReadChat_StartsWithSummaries`.
  - A client test for both calls (URL, method, body).
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement. The HTTP layer reaches the scheduler and store through `Server` fields set in `main.go`.
- [ ] **Step 4:** Go suite plus `cd satellite && pnpm typecheck && npx vitest run client-core`. Expected: PASS.
- [ ] **Step 5:** Commit `feat(summaries): serve summaries to the app and the orchestrator`.

### Task 8: Corner button and panel

**Files:**
- Create: `satellite/renderer/src/summaries/SummariesPanel.ts`, `satellite/renderer/src/summaries/SummariesPanel.test.ts`
- Modify: `satellite/renderer/src/ui/paneControls.ts` (`ensureSummariesButton(anchor, {icon, onToggle})` and `setSummariesButtonActive(anchor, open)`, built with `ensureControlButton`, kind `"summaries"`), `satellite/renderer/src/ui/icons.ts` (`iconSummaries`), `satellite/renderer/src/styles.css` (`.pane-controls > .pane-controls-summaries { order: 6; }` and the panel styles), `satellite/renderer/src/ui/pane-layout.ts` (the button on Claude panes: live, sleeping and closed placeholders; its click calls `stopPropagation` so it never resumes a placeholder), `satellite/renderer/src/boot.ts` (wiring: the host and chat id per pane)
- Test: `SummariesPanel.test.ts`, `satellite/renderer/src/ui/paneControls.test.ts`, `satellite/renderer/src/ui/pane-layout.test.ts`

**Interfaces:**
- Consumes: the client calls from Task 7.
- Produces: `class SummariesPanel { constructor(opts: { anchor: HTMLElement; chatId: string; api: Pick<ApiClient, "getChatSummaries" | "summarizeNow">; onClose(): void }); open(): Promise<void>; close(): void; dispose(): void }`.

- [ ] **Step 1:** Tests:
  - `renders newest first with time, outcome and text`.
  - `renders summary text as plain text` (`<img src=x onerror=…>` shows as text, no element created).
  - `loads older entries when scrolled to the end` (second call has `before` = the oldest `At`).
  - `shows "Writing summary…" while writing` and `shows an empty state`.
  - `"Summarise now" calls summarizeNow and shows writing`.
  - `Esc and a second click close it`.
  - In `pane-layout.test.ts`: `a sleeping or closed Claude pane has the summaries button and clicking it does not resume`.
  - In `paneControls.test.ts`: the summaries button is a `.pane-control-btn` and its `order` is greater than search and text-to-speech.
- [ ] **Step 2:** `cd satellite && npx vitest run renderer/src/summaries renderer/src/ui/paneControls.test.ts renderer/src/ui/pane-layout.test.ts`. Expected: FAIL.
- [ ] **Step 3:** Implement. The panel is anchored left of the corner stack (top aligned), 340 px wide, max height 70% of the pane. Each entry shows time, outcome chip, an `excerpt` marker when `kind === "excerpt"`, and the text with `white-space: pre-wrap`. A `Summarise now` button sits in the header.
- [ ] **Step 4:** Same command, plus `pnpm typecheck && npx vitest run`. Expected: PASS apart from the 10 known failures.
- [ ] **Step 5:** Commit `feat(satellite): summaries panel behind a corner button`.

### Task 8b: Summary and report limits in the Orchestrator settings

Added by the owner during the build: every limit of orchestration-related behaviour must be editable in the app's Orchestrator settings section. Builds on PR #216 (`feat/orchestrator-settings`), merged into this branch.

**Files:**
- Create: `daemon/internal/summaries/settings.go`, `satellite/renderer/src/ui/orchestrator-summaries-settings.ts`
- Modify: `daemon/internal/summaries/{scheduler.go,fork.go,work.go}`, `daemon/internal/http/{orchestrator.go,router.go}`, `daemon/cmd/reck-stationd/main.go`, `proto/proto.go`, `proto/proto.ts`, `satellite/renderer/src/ui/orchestrator-settings.ts`, `satellite/renderer/src/styles.css`
- Test: `daemon/internal/summaries/settings_test.go`, `daemon/internal/http/orchestrator_test.go`, `satellite/renderer/src/ui/orchestrator-summaries-settings.test.ts`

**Interfaces:**
- `summaries.Settings` (and the wire `proto.SummariesSettings`). The fields, with their defaults and accepted ranges:

  | Field | Default | Range |
  |---|---|---|
  | `enabled` | on | on or off |
  | `report_quiet_seconds` | 60 | 10–1800 |
  | `settle_quiet_minutes` | 10 | 1–50 |
  | `settle_cap_minutes` | 30 | 5–1440 |
  | `real_tool_calls` | 5 | 1–200 |
  | `real_file_edit` | on | on or off |
  | `real_reply_chars` | 2000 | 100–100000 |
  | `fork_timeout_seconds` | 90 | 20–600 |
  | `max_forks` | 2 | 1–8 |
  | `summary_words` | 150 | 30–1000 |

- `summaries.SettingsStore` keeps them in `~/.config/reck/summaries-settings.json`.
  - The file is written atomically with mode 0600.
  - An invalid or unreadable file gives the defaults.
  - A field missing from the file keeps its default.
- `Scheduler.Settings func() Settings` is read on every tick, so no restart is needed.
  - Off means no settle summaries, and reports quote the last reply.
  - Summarise now still works when off.
- `GET/PUT /orchestrator/settings` carries `summaries` and `summaries_ranges`.
  - A PUT without `summaries` leaves the group unchanged.
  - Out of range gives 400, and neither group changes.
- The section gets a "Summaries and reports" group, saved by the section's own Save button.

- [x] Step 1: write the tests (settings defaults, ranges, store, per-tick reads, off switch, route, UI group).
- [x] Step 2: watch them fail.
- [x] Step 3: implement.
- [x] Step 4: run the full suites.
- [x] Step 5: commit `feat(summaries): summary and report limits in the Orchestrator settings`.

### Task 9: End-to-end tests, docs, PR

**Files:**
- Modify: `satellite/e2e/mock-daemons.ts` (serve `/chats/summaries` and `/chats/summaries/now`), `satellite/e2e/orchestrate.spec.ts` or a new `satellite/e2e/summaries.spec.ts`, `docs/concepts/orchestrator.md` (report rules and format), `docs/concepts/protocol.md` (new routes and fields), a new `docs/concepts/summaries.md` (triggers, quiet, real work, fork, store, cost and privacy note), `docs/reference/file-map.md`, `docs/reference/glossary.md`
- Test: `satellite/e2e/summaries.spec.ts`

- [ ] **Step 1:** E2E test `summaries panel opens from the corner, pages older entries and runs Summarise now` against the mock daemon.
- [ ] **Step 2:** `RECK_E2E_PORT=5273 pnpm test:e2e -g summaries`. Expected: FAIL, then PASS after the mock routes are added.
- [ ] **Step 3:** Write the docs.
- [ ] **Step 4:** Run the full suites: Go, typecheck, vitest, browser e2e and `pnpm test:e2e:electron`. Expected: PASS apart from the known flakes.
- [ ] **Step 5:** Commit `docs: chat summaries`, push, and update PR #209: mark it ready, set its body (`Closes #208`, test plan, measured cache numbers).

### Task 10: Real-binary check on the station

- [ ] **Step 1:** Add `TestFork_RealClaude`, gated by `RECK_REAL_CLAUDE=1`. It forks a given session id (`RECK_REAL_SESSION`, `RECK_REAL_CWD`) and asserts: an answer arrives, `CacheRead > 0.9 * (CacheRead + InputTokens + cache write)`, and no fork file or history line remains.
- [ ] **Step 2:** Run it on the station: `ssh strijders@cyborgstudio` in `~/src/reck-connect` on this branch, against a warm chat. Expected: PASS. Record the numbers in the PR.
- [ ] **Step 3:** After the user's OK, deploy: build the daemon, keep a backup binary, `systemctl --user restart reck-stationd.service` (this interrupts station chats), and rebuild the app with `./ops/build-app.sh`. Then check with computer use: the summaries button and panel on a Claude chat, a summary appearing 10 minutes after real work, and an orchestrator turn reported once, after 1 minute of quiet, with its summary.

---

## Part B: Smart hibernation (station and local daemon)

**Spec:** `docs/superpowers/specs/2026-12-03-smart-hibernation-design.md`. Owner decisions (2026-12-03): free-memory floor plus a chat memory budget; both daemons (station and Mac); no time rule; checked on an interval. **Branch:** `feat/smart-hibernation`.

### Task B1: Memory reader and the sleep decision

**Files:**
- Create: `daemon/internal/pty/memory.go` (`type MemInfo struct { Total, Available uint64 }`; `func ReadMemInfo() (MemInfo, error)`: Linux from `/proc/meminfo` `MemTotal`/`MemAvailable`; macOS from `sysctl hw.memsize` plus `vm_stat` free + inactive + purgeable + speculative pages times the page size), `daemon/internal/pty/memory_sleep.go`
- Modify: `daemon/internal/pty/hibernator.go` (the sweep loses the time rule and uses the memory rule; `ShouldHibernate` keeps every check except the idle time), `daemon/internal/pty/hibernate_setting.go` (`HibernationSettings` gets `FloorPercent int` and `BudgetMB int`; the `--hibernate-after` flag is removed; the existing on/off switch stays)
- Test: `daemon/internal/pty/memory_test.go`, `daemon/internal/pty/memory_sleep_test.go`

**Interfaces:**
- Produces: `type SleepCandidate struct { PaneID string; LastActivity time.Time; RSS uint64 }`; `func PickToSleep(mem MemInfo, chats []SleepCandidate, floorPct int, budget uint64, need uint64) []string` (pane ids, longest idle first, until `Available - need >= floorPct% of Total` and the chats' total RSS + `need` <= `budget`); `func (m *Manager) chatRSS(p *Pane) uint64` (sum over the pane's process tree, from the existing `processTable`); `func (m *Manager) MakeRoom(need uint64)`.
- Values: floor `25`% of total memory; budget default `0` = no budget (set per machine in Settings); `need` for a new chat `400 << 20`; interval `5 * time.Second`.

- [ ] **Step 1:** Tests:
  - `TestParseMeminfo` and `TestParseVmStat` (fixtures).
  - `TestPickToSleep_AboveFloorNone`.
  - `TestPickToSleep_BelowFloorOldestFirstUntilAbove`.
  - `TestPickToSleep_OverBudget`.
  - `TestPickToSleep_NeedMakesRoom`.
  - `TestSweep_NeverSleepsBusy`: working, prompt showing, child processes running and keep-awake panes are never picked, even far below the floor.
  - `TestSweep_NoTimeRule`: a pane idle for 10 hours with memory above the floor stays awake.
- [ ] **Step 2:** `cd daemon && go test ./internal/pty -run 'Meminfo|VmStat|PickToSleep|Sweep_'`. Expected: FAIL.
- [ ] **Step 3:** Implement. `CreatePaneWith` and `runWake` call `MakeRoom(400<<20)` before spawning. When nothing can sleep, log once per minute and go on; never stop a working chat.
- [ ] **Step 4:** `go test ./...`. Expected: PASS apart from the known flakes.
- [ ] **Step 5:** Commit `feat(daemon): hibernate by memory, not by idle time`.

### Task B2: Settings and docs

**Files:**
- Modify: `daemon/internal/http/router.go` (the hibernation settings route accepts `floor_percent` 10 to 60 and `budget_mb` 0 or 512 to 65536), `proto/proto.go`, `proto/proto.ts`, `client-core/src/api/client.ts`, `satellite/renderer/src/ui/hibernation-setting.ts` (floor and budget fields per host; text: "Chats sleep when free memory drops below the floor or chats use more than the budget, longest idle first."), `docs/concepts/` (hibernation page), `ops/` service templates (drop `--hibernate-after`)
- Test: `daemon/internal/http/hibernation_test.go`, `satellite/renderer/src/ui/hibernation-setting.test.ts`

- [ ] **Step 1:** Tests: the route rejects out-of-range values and persists valid ones across a manager restart; the settings view shows and saves both fields for the station and for the local host.
- [ ] **Step 2:** Run them. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Go suite, `pnpm typecheck`, vitest. Expected: PASS apart from the known failures.
- [ ] **Step 5:** Commit, push, PR (`Closes #<issue>`). Deploying to the station needs the owner's OK.

---

## Part C: Orchestrator settings and extra orchestrators

**Facts (2026-12-03):**
- Regular Claude panes get their launch flags from the app: `resolveClaudeExtras` in `satellite/renderer/src/boot.ts` sends them as `extraArgs` (including `--remote-control`, `--chrome`, `--effort`) with each create request.
- The orchestrator pane is started by the daemon (`Controller.Ensure`, `daemon/internal/orchestrator/controller.go`) with only `--dangerously-skip-permissions --mcp-config <folder>/mcp.json`. `POST /orchestrator/open` carries no flags, so the orchestrator never gets remote control.
- Its role prompt is the constant `rolePrompt` in `daemon/internal/orchestrator/prompt.go`, and cannot be changed without a rebuild. Its notes are `<projects>/.orchestrator/CLAUDE.md`.
- There is exactly one orchestrator (`ProjectID = "__reck_orchestrator__"`, one pane).

**Branch:** `feat/orchestrator-settings`.

### Task C1: Launch settings and editable prompt

**Files:**
- Create: `daemon/internal/orchestrator/settings.go` (stored at `<projects>/.orchestrator/settings.json`, mode 0600)
- Modify: `controller.go` (`launchOptions` builds the flags from the settings), `daemon/internal/http/orchestrator.go` (`GET` and `PUT /orchestrator/settings`; `POST /orchestrator/open` accepts `extra_args`), `proto/proto.go`, `proto/proto.ts`, `client-core/src/api/client.ts`, the app's orchestrator open call (sends `resolveClaudeExtras` tokens)
- Test: `daemon/internal/orchestrator/settings_test.go`, `daemon/internal/http/orchestrator_test.go`

**Interfaces:**
- Produces: `type Settings struct { UsePaneDefaults bool; ExtraArgs []string; Prompt string }` (`Prompt == ""` means the built-in `rolePrompt`); `func LoadSettings(folder string) (Settings, error)`; `func SaveSettings(folder string, s Settings) error`; `func (c *Controller) Settings() Settings`; `func (c *Controller) SetSettings(s Settings) error`; `func DefaultPrompt() string`.
- Rules:
  - `UsePaneDefaults` is the default (true). The flags are the extras the app sends with `/orchestrator/open`, which are the same ones regular Claude panes get, including `--remote-control`. When false, `ExtraArgs` from the settings are used instead.
  - The orchestrator's own flags (`--dangerously-skip-permissions`, `--mcp-config`) and env (`RECK_ORCH_TOKEN`) are always added, and a user flag cannot remove them. `--permission-mode` and `--resume`/`--session-id` given by the user are dropped.
  - A changed prompt or flags apply at the next start; the settings page offers "Restart orchestrator" (the existing reset).
- [ ] **Step 1:** Tests:
  - `TestSettings_DefaultsUsePaneDefaults`.
  - `TestLaunchOptions_IncludesAppExtras`: open with `["--remote-control","--chrome"]` gives argv containing both, plus the fixed flags.
  - `TestLaunchOptions_FixedFlagsCannotBeRemoved`.
  - `TestPrompt_EmptyUsesBuiltIn` and `TestPrompt_CustomIsPassedAsPreamble`.
  - `TestSettingsRoute_RoundTrip` (PUT then GET; prompt over 20,000 characters is rejected).
- [ ] **Step 2:** `go test ./internal/orchestrator ./internal/http -run 'Settings|LaunchOptions|Prompt_'`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** Go suite. Expected: PASS apart from the known flakes.
- [ ] **Step 5:** Commit `feat(orchestrator): launch settings and an editable prompt`.

### Task C2: Orchestrator settings page

**Files:**
- Create: `satellite/renderer/src/ui/orchestrator-settings.ts`, `orchestrator-settings.test.ts`
- Modify: `satellite/renderer/src/ui/settings-view.ts` (an "Orchestrator" section, mounted like `mountHibernationSetting`), `styles.css`

**Contents of the section:**
- "Launch like my other Claude chats" (on by default). When off, a flags field.
- Prompt: a text area holding the current prompt, with "Reset to default".
- "Edit notes (CLAUDE.md)" opens the notes file in the existing file viewer.
- The list of orchestrators (Task C3) with name, "Add orchestrator" and "Remove".
- "Restart orchestrator" applies changes.

- [ ] **Step 1:** Tests: renders the saved settings; saving sends `PUT /orchestrator/settings`; "Reset to default" restores `DefaultPrompt`; turning off "Launch like my other Claude chats" shows the flags field.
- [ ] **Step 2:** `npx vitest run renderer/src/ui/orchestrator-settings.test.ts`. Expected: FAIL.
- [ ] **Step 3:** Implement.
- [ ] **Step 4:** typecheck and vitest. Expected: PASS.
- [ ] **Step 5:** Commit `feat(satellite): orchestrator settings page`.

### Task C3: More than one orchestrator

**Rules:**
- An orchestrator is a chat in the hidden orchestrator project, each with its own name and session.
- All share the role prompt, the notes and the tools.
- Each gets its own id, so the daemon knows which orchestrator made a call. (Built instead as one credential per orchestrator: the token identifies the orchestrator, so the model cannot forge another's id. No id header.)
- A turn started by an orchestrator is reported to that orchestrator only. This extends Task 2: `MarkOrchestratorTurn(at, orchID)`; `TurnOrigin` also returns the orchestrator id.
- The Orchestrate view gets a switcher (tabs) between orchestrators. Each has its own on-screen view of chats.
- The first orchestrator keeps today's id, so existing setups keep working.

**Files:** `daemon/internal/orchestrator/{controller.go,mcp.go,reporter.go,view.go,files.go}`, `daemon/internal/pty/turn_origin.go`, `daemon/internal/http/orchestrator.go` (`GET /orchestrator/list`, `POST /orchestrator/create {name}`, `DELETE /orchestrator/{id}`, and `open`/`reset` take an id), `proto/*`, `client-core`, `satellite/renderer/src/orchestrate/*`, e2e `orchestrate.spec.ts`.

- [x] **Step 1:** Tests:
  - `TestCreateSecondOrchestrator`.
  - `TestReportGoesToStartingOrchestrator`: two orchestrators; a turn started by B is reported only into B's pane.
  - `TestMCPCallCarriesOrchestratorID`.
  - `TestRemoveOrchestratorKeepsOthers`.
  - `TestFirstOrchestratorKeepsLegacyID`.
  - In e2e: `switching orchestrators shows each one's own chats`.
- [x] **Step 2:** Run them. Expected: FAIL.
- [x] **Step 3:** Implement.
- [x] **Step 4:** All suites. Expected: PASS apart from the known failures.
- [ ] **Step 5:** Commit, push, PR (`Closes #<issue>`), then a real check: the orchestrator starts with remote control on and shows up in the Claude app.
