# Reck database step 4: inbox and reports — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** On the station the inbox (`inbox/log.jsonl`, `inbox/state.json`) lives in reck.db tables, imported once; every chat report is written to a `reports` table.

**Architecture:** `inbox.Store` keeps all its logic and its in-memory copy; only persistence moves behind a backend (files on the Mac, unchanged; reck.db on the station). `chats.ReportLog` keeps its ring (peers poll it by epoch/seq) and gains a write-through sink.

**Spec:** `docs/superpowers/specs/2026-12-06-reck-database-design.md` (inbox tables, reports, Moving each store).

## Global Constraints

- Rows carry `machine` (step 7 brings the Mac's inbox to the station).
- Keep everything: messages are never deleted; reports are kept (the ring stays 256 in memory).
- A save that fails leaves the in-memory state as stored (the file store reloads; the DB store must too).
- Message ids stay `inb-N`; read cursors are those N.

## Rulings (made while planning)

- Tables: `inbox_messages`, `inboxes`, `inbox_subscriptions` (with position), `inbox_reads`, `inbox_senders`, `inbox_permissions` as the spec, plus `inbox_covered` (stand-ins) and `inbox_formerly` (per chat, not per inbox as the spec guessed) and `inbox_flags` (read_since). The spec listed what it knew; the state has these too.
- The DB state save replaces the machine's state rows in one transaction: the state is small (a few inboxes, senders, chats), and it matches the file's whole-file write.
- `reports` keeps the whole `proto.ChatReport` as JSON in `body`, with `chat_id`, `orchestrator_id`, `kind` (outcome), `epoch`, `seq`, `at` as columns.

## Review Focus

1. A failed DB save must leave memory equal to what is stored.
2. Import once; the log's torn last line skipped as the file store does; a crash between commit and rename.
3. Message order and `next` after reload (ids by number, not text order).
4. Two daemons' rows (machine) never mix.
5. A report write failure must not stop the report reaching the orchestrator.

---

### Task 1: inbox backend seam, DB backend, import

**Files:** `daemon/internal/db/migrations/0004_inbox_reports.sql`; `daemon/internal/inbox/backend_file.go` (moved code), `backend_db.go`, `import.go`, tests `backend_db_test.go`; `store.go`, `post.go`.

**Produces:** `inbox.OpenDB(d *db.DB, machine string, now func() time.Time) (*Store, error)`; `inbox.ImportFiles(d *db.DB, machine, dir string, now time.Time) (int, error)`.

- [ ] Tests: the store suite runs on both backends (`RECK_INBOX_BACKEND=db`); state round trip (inboxes, subscribers order, senders, permissions, reads, formerly, covered, read_since); messages and `next` after reopen; a failed save reloads; machines apart; import once and renamed, torn line skipped. FAIL. Implement. PASS. Commit.

### Task 2: reports write-through, station wiring

**Files:** `daemon/internal/chats/reports.go` (+`SetSink`), `daemon/internal/chats/reports_db.go` (`func ReportSink(d *db.DB, machine string) func(epoch string, r proto.ChatReport)`), tests; `daemon/cmd/reck-stationd/main.go`, `storage.go` (inbox store choice + import), `storage_test.go`; `docs/operations.md`.

- [ ] Tests: each Add writes one row with epoch/seq; a sink error is logged and Add still returns and notifies; station opens the inbox on reck.db after importing; local mode keeps files; degraded station uses the files untouched (no import happened). FAIL. Implement. PASS; `go test -race ./...`. Commit.
