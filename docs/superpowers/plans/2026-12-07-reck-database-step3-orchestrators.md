# Reck database step 3: orchestrators and the side panel — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** On the station, the orchestrator list, each orchestrator's placed chats and the app's side panel live in `reck.db`; the orchestrator's artifact strip is one query served by `GET /orchestrator/artifacts`, which the app uses.

**Architecture:** `orchestrator.Controller` gets a `stateStore` seam (files, unchanged, for the Mac; reck.db for the station) for the list and the placed chats. The app PUTs the chat ids its panel shows; the strip route joins `orchestrator_chats` with step 2's `chat_artifacts`. The app keeps its in-memory gathering as the fallback where the route is missing (a Mac daemon until step 7, an old daemon).

**Spec:** `docs/superpowers/specs/2026-12-06-reck-database-design.md` (orchestrators, orchestrator_chats, The strip queries).

## Global Constraints

- Rows are machine-scoped: both machines have an orchestrator `main`.
- Keep everything: a removed orchestrator keeps its row (`removed_at`); panel rows go only when neither placed nor shown.
- `max_per_orchestrator` (artifact settings) caps the strip.
- Tag and tooltip of the strip stay as built.

## Rulings (made while planning)

- `orchestrators` is keyed `(machine, id)`; permissions are one JSON column (`permissions`) — the type is a nested object (projects with machines, actions, launch, panel…), not kind/value pairs. No `orchestrator_permissions` table. Cost: SQL over permissions needs `json_extract`.
- `orchestrator_chats` has two flags: `placed` (the daemon: the orchestrator put it there) and `shown` (the app: its panel shows it). The strip reads rows with either set, plus the orchestrator's own chat.
- `orchestrators.json` `hidden` was never read back (decodeEntry skipped it): fixed for the files too.
- The orchestrator's tokens and `settings.json` stay files (tokens by decision; settings move in step 6).

## Review Focus

1. A damaged or missing row must never widen permissions (the file path locks; the DB path must too).
2. Import once; a crash between commit and rename imports nothing twice.
3. The app must not PUT on every poll — only when its panel changes.
4. Removing an orchestrator stops its strip and panel at once, keeps rows.
5. The strip route for an unknown orchestrator, or without a DB, answers so the app falls back.

---

### Task 1: migration 0003, the state store and import (daemon)

**Files:** `daemon/internal/db/migrations/0003_orchestrators.sql`; `daemon/internal/orchestrator/state_store.go` (interface + files), `state_db.go`, `state_import.go`, tests `state_db_test.go`; modify `controller.go`, `instance.go`, `view.go`, `registry_load.go`, `multi.go` (forget).

**Produces:** `orchestrator.Config.DB *db.DB`; `func ImportState(d *db.DB, machine, stateDir string, now time.Time) (int, error)`.

- [ ] Tests: list round trip through the DB (names, session, adopted, closed, hidden, permissions); damaged permissions JSON loads locked; placed order kept; remove keeps the row and drops it from the list; import once + renamed; `hidden` survives a reload from the file. FAIL.
- [ ] Implement; `go test -race ./internal/orchestrator/` PASS; commit.

### Task 2: panel and strip routes (daemon)

**Files:** `daemon/internal/artifacts/orchestrator_strip.go` (+test), `daemon/internal/http/orchestrator_panel.go` (+test), `router.go`, `proto/proto.go`, `proto/proto.ts`.

**Produces:** `PUT /orchestrator/panel {orchestrator, chat_ids}`; `GET /orchestrator/artifacts?orchestrator=` → `{artifacts: [{url,title,slug,updated_at,sources:[{chat_id,updated_at}]}]}`; 404 unknown orchestrator, 503 without a DB.

- [ ] Tests: one chip per artifact across panel chats, newest first, sources newest first, capped; removed links excluded; own chat included; shown=0 placed=0 rows deleted. FAIL. Implement. PASS. Commit.

### Task 3: the app writes its panel and reads the strip

**Files:** client api (`putOrchestratorPanel`, `orchestratorArtifacts`), `satellite/renderer/src/orchestrate/controller.ts`, `orchestrate/artifacts.ts`, `boot.ts`, `satellite/e2e/mock-daemons.ts`; tests `controller.test.ts`, `artifacts.test.ts`.

- [ ] Tests: the panel is PUT once per change, not per poll; route chips map to tabs by chat id (tag, sources, remove targets); route failure falls back to gathering. FAIL. Implement. PASS; app unit suites, `tsc`, both e2e suites. Commit.
