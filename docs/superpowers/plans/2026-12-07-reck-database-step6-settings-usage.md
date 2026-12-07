# Reck database step 6: settings and usage — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans. Steps use checkbox (`- [ ]`) syntax.

**Goal:** On the station, Reck's own settings live in a `settings(scope, key, value, updated_at)` table and the usage tables live in reck.db; both are imported once from their files.

**Architecture:** A small `internal/settingsdb` package gives the settings stores one seam, `Blob` (load and save one JSON document): a file (the Mac, unchanged) or a `settings` row keyed `(machine, name)`. The usage store opens on reck.db's writer instead of its own `usage.db`; `usage.ImportFile` copies `usage.db` in through `ATTACH` once.

**Spec:** `docs/superpowers/specs/2026-12-06-reck-database-design.md` (settings; usage moves in unchanged plus a machine column).

## Global Constraints

- Scope of a settings row is the machine id; key is the old file's name without `.json`.
- Keep the old files: renamed `<name>.imported-YYYYMMDD` after the commit, as every step.
- A setting the app saves is in force only once stored (unchanged behaviour of each store).

## Rulings (made while planning)

- What moves: `artifacts-settings.json` (key `artifacts-settings`), `summaries-settings.json` (key `summaries-settings`), the orchestrators' `settings.json` (key `orchestrator-settings`). What stays a file: `summary-fork-settings.json` (a Claude Code `--settings` file the fork reads, like other programs' hook configs) and the per-orchestrator `.claude/settings.json`.
- Usage keeps its own additive DDL and `schema_meta` (with the install id), run on reck.db; it is not rewritten as numbered migrations. Its tables gain a nullable `machine` column: NULL is the daemon's own rows; step 7 fills it for the Mac's.
- `usage.db`, `-wal` and `-shm` are renamed after the import; the usage poll settings (in the usage tables) move with them.
- The usage store does not close reck.db's handle on Close.

## Review Focus

1. Import of a `usage.db` with a WAL not yet checkpointed (ATTACH must see its rows).
2. A settings file that does not parse: imported as is? (No: left in place, not imported, defaults as today.)
3. Two machines' settings rows apart.
4. The usage store's single-connection assumption on the shared writer (long transactions, `mu`).
5. Rollback restores `usage.db` and the settings files.

---

### Task 1: settings in reck.db

**Files:** `daemon/internal/db/migrations/0006_settings.sql`; `daemon/internal/settingsdb/blob.go`, `blob_test.go`; `artifacts/settings.go`, `summaries/settings.go`, `orchestrator/settings.go` (+ controller Config), their tests; `cmd/reck-stationd/storage.go`, `main.go`.

**Produces:** `settingsdb.Blob` (`Load() ([]byte, error)` — `os.ErrNotExist` when none; `Save([]byte) error`), `settingsdb.File(path)`, `settingsdb.Row(d, machine, key)`, `settingsdb.ImportFile(d, machine, key, path, now) (bool, error)`; `artifacts.NewSettingsStoreOn(b)`, `summaries.NewSettingsStoreOn(b)`.

- [ ] Tests: Blob round trip both kinds; missing → ErrNotExist; machines apart; import once, renamed, an unparseable file left in place; each store on a Row keeps behaviour (defaults, validate, save failure keeps the old). FAIL → implement → PASS → commit.

### Task 2: usage in reck.db

**Files:** `daemon/internal/usage/store.go` (`OpenOn(sqlDB *sql.DB) (*Store, error)`), `import.go` (`ImportFile(d *db.DB, dir string, now time.Time) (int, error)`), tests; `cmd/reck-stationd/storage.go`, `main.go`; `ops/rollback-db.sh` + test (usage.db and its -wal/-shm).

- [ ] Tests: usage suite on reck.db (`RECK_USAGE_BACKEND=db`); import copies every table including rows only in the WAL and keeps the install id; once; renamed with its -wal/-shm; rollback restores it. FAIL → implement → PASS; `go test -race ./...` → commit.
