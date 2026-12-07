# Reck database step 2: artifacts — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** On the station, each chat's artifact strip is read from and written to `artifacts` + `chat_artifacts` in `reck.db`; the old `artifacts/<p>/<s>.json` files are imported once and kept renamed.

**Architecture:** `artifacts.Store` keeps its API (`List`, `Upsert`, `Remove`) and gets a backend seam like `sessions.Store`: the file backend (Mac, unchanged) and a DB backend (station). `openStorage` picks it. The strip is the spec's chat-strip query.

**Tech Stack:** Go, modernc.org/sqlite via `internal/db`.

**Spec:** `docs/superpowers/specs/2026-12-06-reck-database-design.md` (Tables, The strip queries, Moving each store).

## Global Constraints

- Times are UTC unix ms. Chat id is `<machine>|<project>|s:<session>` (`sessions.ChatRowID` for a claude entry).
- Artifact identity is the full link as published (`url UNIQUE`). Removed chips are kept with `removed_at`.
- Keep everything: the DB never drops rows past the limit; `max_per_chat` applies when listing.
- `artifacts-settings.json` stays a file until step 6.
- The Mac (local mode) is unchanged.

## Review Focus

1. A late-replayed publish (older than a removal) must not bring a removed chip back; a newer publish must.
2. A publish naming a slug already stored under another URL is the same artifact (file store's `same`).
3. Import twice / a crash between commit and rename imports nothing twice.
4. An artifact file that does not parse is left in place and reported, not fatal.
5. A degraded station (no DB) must not write files that a later start ignores.

## Rulings (made while planning)

- The orchestrator strip query and `GET /orchestrator/{id}/artifacts` move to step 3: they read `orchestrator_chats`, which step 3 creates.
- `chat_artifacts.chat_id` has no foreign key to `chats`: an artifact can arrive for a session with no chat row yet (a `claude` run in a pane's shell, an event before the session is recorded), and the sessions backend deletes chat rows it no longer has. Cost if wrong: orphan chips for chats that never got a row; queries use the id text as is.
- A degraded station leaves `srv.Artifacts` nil (strip off) rather than writing files.

---

### Task 1: migration 0002 and the DB backend

**Files:** Create `daemon/internal/db/migrations/0002_artifacts.sql`, `daemon/internal/artifacts/backend_db.go`, `daemon/internal/artifacts/backend_file.go`; modify `store.go`, `store_test.go`; test `backend_db_test.go`.

**Interfaces — Produces:**
- `func NewDBStore(d *db.DB, machine string) *Store`
- `func ChatID(machine, projectID, sessionID string) string` (= `machine+"|"+projectID+"|s:"+sessionID`)
- unchanged `List`, `Upsert`, `Remove` signatures.

Schema (0002): `artifacts(id INTEGER PRIMARY KEY, url TEXT UNIQUE NOT NULL, slug TEXT, title TEXT, created_at INTEGER, updated_at INTEGER)`, index on `slug`; `chat_artifacts(chat_id TEXT NOT NULL, artifact_id INTEGER NOT NULL REFERENCES artifacts(id), first_at, updated_at, removed_at, PRIMARY KEY(chat_id, artifact_id))`, index `(chat_id, removed_at, updated_at)`.

- [ ] Step 1: Move the generic store tests into `eachStore(t, func(t, *Store))` running both backends; file-only tests (reload, file removed, unreadable, corrupt) keep `NewStore`.
- [ ] Step 2: Add DB tests: `TestDBStore_RemovedKeptAndLateReplayDoesNotRevive`, `TestDBStore_NewerPublishRevives`, `TestDBStore_KeepsEverythingPastTheLimit` (limit 2, 3 publishes, raise limit → 3 listed), `TestDBStore_OneArtifactAcrossChats` (same URL in 2 chats → one `artifacts` row, two links), `TestDBStore_MachinesApart`. Run: FAIL (no NewDBStore).
- [ ] Step 3: Implement. `Upsert` in one tx: find artifact by url, else by non-empty slug; merge title/slug as `merge` does (artifact row `updated_at` = newest publish); `chat_artifacts` insert or update with `updated_at = max`, `first_at = min`, and `removed_at` cleared only when `at > removed_at`. Return `List(limit)`. `Remove(ref)`: mark `removed_at=now` on the chat's live links matching url / slug / last path element. `List`: the spec's chat-strip query.
- [ ] Step 4: `go test -race ./internal/artifacts/` PASS. Commit.

### Task 2: import

**Files:** Create `daemon/internal/artifacts/import.go`, test in `backend_db_test.go`.

**Produces:** `func ImportFiles(d *db.DB, machine, dir string, now time.Time) (ImportReport, error)`; `ImportReport{Files, Rows int; Skipped []string}`.

- [ ] Step 1: Tests: `TestImportFiles_OnceAndRenamed` (two projects, two sessions; rows land; files renamed `.imported-YYYYMMDD`; second run imports 0), `TestImportFiles_BadFileLeftInPlace`, `TestImportFiles_RenameFailureStillCommits` (wraps `db.ErrImportedNotRenamed`), `TestImportFiles_DoesNotOverwriteNewerRows`. FAIL.
- [ ] Step 2: Implement: walk `<dir>/<project>/<session>.json`; ledger area `artifacts`; one tx per file; insert with the Upsert rules at each entry's own `updated_at` (newer wins, so a rerun is harmless). PASS. Commit.

### Task 3: the station uses it

**Files:** Modify `daemon/cmd/reck-stationd/storage.go` (+`Artifacts *artifacts.Store`, `artifactsDir` arg), `main.go`, `storage_test.go`; `docs/operations.md`.

- [ ] Step 1: Tests: station imports artifact files and returns a DB store; local mode returns the file store; degraded returns nil. FAIL.
- [ ] Step 2: Implement; `main.go` takes `srv.Artifacts` from storage (settings store unchanged). `ops/rollback-db.sh` already restores any `*.imported-*` under the state dir — extend its test with an artifacts file. PASS.
- [ ] Step 3: `go test -race ./...` and `bash ops/rollback-db.test.sh`. Commit.
