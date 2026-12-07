# Reck database step 5: summaries, messages and turns — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** On the station, chat summaries live in a `summaries` table (imported once), and every prompt, reply and turn of a chat is recorded in `messages` and `turns` from the hook events the daemon already gets.

**Architecture:** `summaries.Store` keeps its listing rules and moves persistence behind a backend (the per-session JSONL files on the Mac, reck.db on the station), as steps 2 and 4 did. A new `internal/journal` package turns pane hook events into rows; `chats.NewJournalHook` adapts pane events to it (chat id, sender from the pane's turn origin, reply text from the transcript). `Manager.OnPaneEvent` holds one callback, so main composes the summaries reporter and the journal.

**Spec:** `docs/superpowers/specs/2026-12-06-reck-database-design.md` (summaries, messages, turns; Where the new records come from).

## Global Constraints

- Chat ids are `<machine>|<project>|s:<session>` (`chats.MakeID`).
- Keep everything: the DB keeps every summary; `keepPerSession` applies when listing.
- Times are unix ms. A journal write failure is logged and never blocks the pane's event handling.
- The Mac has no reck.db: there the journal is off (step 7 brings the Mac's records over).

## Rulings (made while planning)

- `summary_forks` stays a file: it is a registry of running processes for crash cleanup, not a record (like tokens). Summary settings move with the other settings in step 6.
- No foreign keys from `summaries`/`messages`/`turns` to `chats` (as `chat_artifacts`): a chat's row may be written after its first event.
- Sender of a sent message: the pane's turn origin at the prompt hook (`orchestrator:<id>` when the orchestrator submitted it, `user` otherwise). The pane already matches Reck's typed sends to the submit (`MarkOrchestratorTurn`), which is the spec's "matched within a short window".
- A Stop with no open turn (a turn started by an inbox notice or a task, with no prompt hook) still records a turn: started at its first event since the last end, sender of the turn `system`; no sent message.
- Open turns live in memory per pane; after a daemon restart a turn left open keeps `ended_at` NULL.
- Permission wait: from a `permission_request` (or elicitation) to the next event of that pane that is not one; summed per turn.

## Review Focus

1. A Stop that arrives for a turn the journal never saw open (restart, replayed events).
2. Replayed (spooled) events: use the event's own time, not the wall clock.
3. Two Stops for one prompt, or a prompt typed during a turn (queued: the next turn starts at the Stop, not at the hook).
4. Transcript unreadable or missing: the reply row is skipped, the turn still ends.
5. Summaries of a chat across machines never mix; import once.

---

### Task 1: summaries in reck.db

**Files:** `daemon/internal/db/migrations/0005_summaries_journal.sql` (summaries, messages, turns); `daemon/internal/summaries/store.go` (backend seam), `backend_db.go`, `import.go`, tests; `cmd/reck-stationd/main.go`, `storage.go`.

**Produces:** `summaries.NewDBStore(d *db.DB, machine string) *Store`; `summaries.ImportFiles(d, machine, dir string, now time.Time) (ImportReport, error)`.

- [ ] Tests: the store suite on both backends (`RECK_SUMMARIES_BACKEND=db`); the DB keeps more than `trimAfter` entries while List shows the newest `keepPerSession`; machines apart; RemoveProject removes only that project's rows; import once, renamed, unparseable lines skipped. FAIL → implement → PASS → commit.

### Task 2: the journal (messages and turns)

**Files:** `daemon/internal/journal/journal.go`, `journal_test.go`; `daemon/internal/chats/journal_hook.go`, test; `cmd/reck-stationd/main.go`.

**Produces:** `journal.New(d *db.DB, now func() time.Time) *Journal`; `(*Journal).Event(chatID string, e journal.Event)` where `journal.Event{Kind events.Kind, At time.Time, Sender, Text string}`; `chats.NewJournalHook(m *pty.Manager, j *journal.Journal, machine string) func(*pty.Pane, events.Event)`.

- [ ] Tests: prompt → sent message + open turn; stop → reply message (text given) + turn ended with outcome done; stop_failure → error; user_interrupt → interrupted; permission wait summed; the next prompt fills the previous turn's next_message_at and answered_by; Stop with no open turn records a system turn; replayed time used; a DB error is logged, the next event still works. FAIL → implement → PASS; `go test -race ./...` → commit.
