# Reck database, step 1: foundation — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The station daemon opens `reck.db`, upgrades it with numbered migrations (backup first), imports `projects.toml` and the session index files once, and from then on keeps projects and sessions only in the `projects` and `chats` tables.

**Architecture:** A new `daemon/internal/db` package owns opening, migrations, backups and the import ledger, and imports nothing internal. The owning packages keep their APIs and gain a storage seam: `sessions.Store` reads and writes a project's entries through an `entryBackend` (file or database), and the project registry goes through a `config.ProjectStore` (file or database). The station picks the database backends; the Mac keeps the file backends until step 7 replaces them with the remote client.

**Tech Stack:** Go, `modernc.org/sqlite` v1.53.0 (already a dependency), `embed` for the migration files.

**Spec:** `docs/superpowers/specs/2026-12-06-reck-database-design.md`

## Global Constraints

- One file: `~/.config/reck/reck.db` (the directory of `projects.toml`, which is `filepath.Dir(*configPath)`).
- DSN pragmas: `busy_timeout(5000)`, `journal_mode(WAL)`, `foreign_keys(on)`. Write handle `SetMaxOpenConns(1)`; a separate read handle opened with `mode=ro` and `_pragma=query_only(1)`.
- Migrations: `daemon/internal/db/migrations/NNNN_name.sql`, embedded, applied in order, one transaction each, recorded in `schema_migrations(version, name, applied_at)`.
- Backup before any pending migration on a database that already has a version: `VACUUM INTO '<path>.bak-<fromVersion>-<unix>'`.
- Imports are idempotent (`ON CONFLICT DO NOTHING`), recorded in `imports(area, source, rows, imported_at)`, and the source is renamed to `<name>.imported-<YYYYMMDD>` only after the transaction commits. Nothing is deleted.
- Times in tables are UTC unix milliseconds (`INTEGER`).
- Database only in station mode (`mode == agent.ModeStation`). Local (Mac) mode runs exactly as today.
- Spec amendment (made here, record it in the spec in Task 6): `projects` is keyed `(machine, id)`, not `id`, because the Mac and the station both have projects named e.g. `reck-connect`. `chats(machine, project_id)` references it.
- Chat ids: claude rows use `chats.MakeID(machine, project, "", sessionID)` (`<machine>|<project>|s:<session>`); shell and codex rows use `<machine>|<project>|k:<slotID>` (new prefix `k:`; `chats.ParseID` is not changed in this step).
- Branch `feat/reck-db-foundation` off `main`, in a dedicated worktree. One PR, body `Closes #<issue>`, opened on the `mehdigreefhorst` fork. Merged, not deployed: all steps deploy together (step 9).

## Review Focus

1. **A session file that does not parse** (hand-edited, half-written): the import skips that file, leaves it in place and unrenamed, logs a warning with the path, and imports every other project. The daemon starts.
2. **The daemon is killed in the middle of the import**: on the next start the import runs again without duplicate rows or errors, and finishes the files it had not renamed.
3. **`reck.db` cannot be opened or migrated** (disk full, corrupt file, a failing migration): the daemon still starts. It logs at Error level that the database is unavailable, and runs the way it does today with no session index (resume disabled). The projects come from `projects.toml` if it is still there, or from `projects.toml.imported-*` read-only as the fallback. It never runs half-migrated.
4. **Many writes at once**: Touch, SetLive and Upsert arrive concurrently from the liveness ticker, hooks and HTTP. There is no `database is locked`, and no update is lost.
5. **The backup cannot be written** before a migration: the migration is not applied and the open fails (then 3 applies).

---

### Task 1: `internal/db`: open, migrations, backup, import ledger

**Files:**
- Create: `daemon/internal/db/db.go`, `daemon/internal/db/migrate.go`, `daemon/internal/db/imports.go`
- Create: `daemon/internal/db/migrations/0001_foundation.sql`
- Test: `daemon/internal/db/db_test.go`

**Interfaces:**
- Produces:
  - `type DB struct { W *sql.DB; R *sql.DB; Path string }`
  - `func Open(path string, opts Options) (*DB, error)`
  - `type Options struct { Migrations fs.FS; Now func() time.Time }`: a nil `Migrations` means the embedded set, and tests pass their own.
  - `func (d *DB) Close() error`
  - `func (d *DB) Version() (int, error)`
  - `func (d *DB) Imported(area, source string) (bool, error)`
  - `func RecordImport(tx *sql.Tx, area, source string, rows int, at time.Time) error`
  - `func NowMs(t time.Time) int64` and `func FromMs(ms int64) time.Time` (UTC; 0 means the zero time)

`0001_foundation.sql` creates `schema_migrations` (if Open has not created it already), `imports`, `projects` and `chats`:

```sql
CREATE TABLE projects(
  machine TEXT NOT NULL, id TEXT NOT NULL,
  name TEXT NOT NULL, cwd TEXT NOT NULL, default_pane TEXT, shell TEXT /*json*/,
  preamble TEXT, archived INTEGER NOT NULL DEFAULT 0, display_name TEXT,
  sort INTEGER NOT NULL, created_at INTEGER, updated_at INTEGER,
  PRIMARY KEY (machine, id));
CREATE TABLE chats(
  id TEXT PRIMARY KEY, machine TEXT NOT NULL, project_id TEXT NOT NULL,
  kind TEXT NOT NULL, session_id TEXT, slot_id TEXT,
  name TEXT, display_name TEXT, auto_title_at_rename TEXT, cwd TEXT,
  thread_id TEXT, shell_argv TEXT, launch TEXT, keep_awake INTEGER NOT NULL DEFAULT 0,
  awake INTEGER, last_pane_id TEXT, was_live INTEGER NOT NULL DEFAULT 0,
  last_sleep TEXT, created_at INTEGER, last_active_at INTEGER,
  FOREIGN KEY (machine, project_id) REFERENCES projects(machine, id));
CREATE INDEX chats_project ON chats(machine, project_id, last_active_at);
CREATE INDEX chats_pane ON chats(machine, project_id, last_pane_id);
```

`awake` and `auto_title_at_rename` are nullable on purpose: NULL keeps the meaning of the `nil` pointer in `sessions.Entry`.

- [ ] **Step 1: Write the failing tests** in `db_test.go`:
  - `TestOpen_FreshFileAppliesAllMigrations`: after `Open(tmp/reck.db)`, `Version() == 1`; the `projects`, `chats` and `imports` tables exist; and no `.bak-*` file was written (the database was empty).
  - `TestOpen_IsIdempotent`: open, close, open again; still version 1, still no backup.
  - `TestOpen_BacksUpBeforeAPendingStep`: open with an `fstest.MapFS` holding `0001`, close; reopen with `0001` and `0002_extra.sql`. Then exactly one `reck.db.bak-1-*` exists, opening it shows version 1, and the live database shows version 2.
  - `TestOpen_FailingStepRollsBackAndErrors`: `0002` holds bad SQL. Open returns an error, and a fresh open with only `0001` shows version 1 with no partial `0002` table.
  - `TestOpen_BackupFailureStopsTheMigration`: the backup target directory is read-only (`os.Chmod(dir, 0o500)`, skip as root). Open errors and the version stays 1.
  - `TestReadHandleCannotWrite`: `d.R.Exec("INSERT INTO imports …")` returns an error.
  - `TestRecordImport_ThenImported`: true for the recorded area and source, false for another.
  - `TestOpen_ConcurrentWritesDoNotLock`: 50 goroutines, 20 inserts each into `imports` with unique keys through `W`. No error, 1000 rows.
- [ ] **Step 2: Run** `cd daemon && go test ./internal/db/` and expect it to FAIL to compile (package missing).
- [ ] **Step 3: Implement `Open`**. Create the directory (0700), open W with the global DSN and R with `mode=ro&_pragma=query_only(1)`, and create `schema_migrations` if missing. Read the current version and list the migration files sorted by their numeric prefix (reject duplicates or gaps with an error). If there are pending steps and the version is greater than 0, run `VACUUM INTO` to the backup path first. Apply each step in its own transaction, inserting its `schema_migrations` row in the same transaction. Open R only after the migrations, so it sees the schema.
- [ ] **Step 4: Run** `go test ./internal/db/ -race` and expect PASS.
- [ ] **Step 5: Commit** `feat(db): reck.db with numbered migrations, backups and an import ledger`

### Task 2: projects behind `config.ProjectStore`

**Files:**
- Modify: `daemon/internal/config/config.go`: split `Load` into reading plus `normalize`
- Create: `daemon/internal/config/store.go` (the interface and the file implementation)
- Create: `daemon/internal/config/dbstore.go` (the database implementation and import)
- Modify: `daemon/internal/pty/manager.go` (`configPath` writes at :580, :639, :1114, :1181, :1216 go through the store)
- Test: `daemon/internal/config/store_test.go`

**Interfaces:**
- Consumes: `db.DB`, `db.RecordImport`, `db.NowMs` (Task 1).
- Produces:
  - ```go
    type ProjectStore interface {
        Load() (*Registry, []error, error)
        Append(p Project) error
        SetArchived(id string, archived bool) error
        SetDisplayName(id, displayName string) error
        Remove(id string) error
    }
    ```
  - `func FileProjects(path string) ProjectStore`: wraps today's functions unchanged.
  - `func DBProjects(d *db.DB, machine string) ProjectStore`
  - `func ImportProjectsFile(d *db.DB, machine, path string, now time.Time) (rows int, err error)`: if `imports` holds `("projects", path)`, returns 0 and nil. A missing file returns 0 and nil, records nothing, and writes nothing. Otherwise it parses with the same TOML rules as `Load` and inserts in file order (`sort` = index). It records the import, commits, and then renames the file to `projects.toml.imported-YYYYMMDD`.
  - `NewManager`/`ManagerConfig` take `Projects config.ProjectStore`. `ConfigPath` stays for the files that sit beside it (hibernation.json and others). The test seam `removeProjectPersist` becomes a `ProjectStore` field override.

`normalize(projects []Project) (*Registry, []error)` holds everything `Load` does after parsing (id validation, duplicates, default shell, `Available` from `os.Stat`). Both stores call it, so the rules cannot drift.

- [ ] **Step 1: Write the failing tests.** Use a shared contract `func testProjectStore(t *testing.T, newStore func(t *testing.T) ProjectStore)`, run as `TestFileProjects` and `TestDBProjects`. Its cases:
  - append, then load, returns it with `Available` true for an existing cwd;
  - a duplicate id is rejected by `Append` (as `AppendProject` does today);
  - `SetArchived(true)` and then load gives `Archived`;
  - `SetDisplayName("x")` then `("")` clears it;
  - `Remove` leaves the others in order;
  - order is preserved across five appends;
  - an unknown id in `SetArchived` or `Remove` gives the same error as the file store.

  Also:
  - `TestImportProjectsFile_ImportsOnceAndRenames`: uses the starter file from `ops/examples/projects.toml`. Running it twice gives the same rows, and the second run returns 0.
  - `TestImportProjectsFile_BadTOMLLeavesTheFile`: returns an error, the file is not renamed and no import is recorded.
  - `TestDBProjects_MachinesDoNotCollide`: the same id under `station` and `local:abcd1234` gives two rows, and each store sees only its own.
- [ ] **Step 2: Run** `go test ./internal/config/` and expect FAIL.
- [ ] **Step 3: Implement** `normalize`, `FileProjects`, `DBProjects` (writes on `W`, `Load` on `R`, `updated_at` stamped) and `ImportProjectsFile`. Then switch the Manager's five write sites to `m.projects` store calls.
- [ ] **Step 4: Run** `go test ./internal/config/ ./internal/pty/ -race` and expect PASS (the pty tests build their Manager with `FileProjects(tmp)`).
- [ ] **Step 5: Commit** `feat(config): projects behind a store, with a reck.db implementation`

### Task 3: sessions behind an entry backend

**Files:**
- Modify: `daemon/internal/sessions/sessions.go`: `loadLocked` and `saveLocked` delegate to `s.backend`
- Create: `daemon/internal/sessions/backend_file.go` (today's file code moved here), `daemon/internal/sessions/backend_db.go`, `daemon/internal/sessions/import.go`
- Create: `daemon/internal/sessions/testhelpers_test.go`
- Modify: the existing `*_test.go` files that call `NewStore(t.TempDir())` only to get a store; they call `newTestStore(t)` instead. Leave `migration_test.go` and `retired_fields_test.go` (file-format tests) on `NewStore`.

**Interfaces:**
- Consumes: `db.DB`, `db.NowMs`/`FromMs`, `db.RecordImport` (Task 1); `chats.MakeID`.
- Produces:
  - `type entryBackend interface { load(projectID string) ([]Entry, error); save(projectID string, entries []Entry) error }` (unexported; `Store` keeps its mutex and all merge logic)
  - `func NewStore(dir string) (*Store, error)`: unchanged, file backend
  - `func NewDBStore(d *db.DB, machine string) *Store`: `Dir()` returns `""`
  - `func ChatRowID(machine, projectID string, e Entry) string`: claude gives `chats.MakeID(machine, projectID, "", e.SessionID)`, shell and codex give `machine+"|"+projectID+"|k:"+e.SlotID`
  - `func ImportFiles(d *db.DB, machine, dir string, now time.Time) (ImportReport, error)` with `type ImportReport struct { Projects, Rows int; Skipped []string }`

The database `save(projectID, entries)` runs in one transaction on `W`. It upserts every entry by `ChatRowID` (`INSERT … ON CONFLICT(id) DO UPDATE SET` every column), then deletes rows of `(machine, projectID)` whose id is not in the list. That keeps `RemoveAll` and every read-modify-write path identical to the file behaviour. `load` reads `(machine, projectID)` on `R` in insertion order (`ORDER BY rowid`), so `List`'s own sort and the file order agree. Pointer fields map NULL to and from nil. `ShellArgv`, `Launch` and `LastSleep` are JSON text.

`ImportFiles` walks `dir/*.json`, one transaction per file. A file whose project has no `projects` row first gets a row with `archived = 1` and `name = id`, so the foreign key holds and nothing is dropped. A file that does not parse goes in `Skipped` and is left alone. Each imported file is recorded as `("sessions", path)` and renamed after commit to `<file>.imported-YYYYMMDD`.

- [ ] **Step 1: Write the failing tests:**
  - `newTestStore(t)` in `testhelpers_test.go` returns `NewStore(t.TempDir())`, or `NewDBStore` over a fresh `db.Open` when `RECK_SESSIONS_BACKEND=db`.
  - `TestDBBackend_RoundTripsEveryField`: an Entry with every field set, including `Awake=&false`, `AutoTitleAtRename=&""`, `LastSleep`, `Launch` and `ShellArgv`, comes back equal with times at millisecond precision. An Entry with nil pointers comes back with nil pointers.
  - `TestDBBackend_RemoveAllDeletesOnlyThatProject`.
  - `TestDBBackend_ConcurrentTouchesLoseNothing`: 20 sessions, with 20 goroutines each doing Touch and SetLive 25 times. Every row ends with its last `LastPaneID`, under `-race`.
  - `TestImportFiles_ImportsRenamesAndIsIdempotent`: two project files, one of them with a shell entry. Rows and chat ids are as expected and the files are renamed. A second run imports 0. A file copied back under the original name after recording is not imported again, because the ledger holds its path.
  - `TestImportFiles_SkipsAnUnparseableFile` (Review Focus 1).
  - `TestImportFiles_OrphanProjectGetsAnArchivedRow`.
  - `TestImportFiles_CrashBeforeRenameReimportsCleanly` (Review Focus 2): import, then rename the file back and delete its `imports` row to simulate a crash after commit and before rename. A second run gives the same row count and no error.
- [ ] **Step 2: Run** `go test ./internal/sessions/ -run 'DBBackend|ImportFiles'` and expect FAIL.
- [ ] **Step 3: Implement** the backend seam, the database backend and `ImportFiles`.
- [ ] **Step 4: Run** the whole existing suite against both backends:
  `go test ./internal/sessions/ -race` and `RECK_SESSIONS_BACKEND=db go test ./internal/sessions/ -race`. Expect PASS on both. A test that fails under `db` only because of sub-millisecond time precision gets its comparison changed to `sameMs(a, b)`. Never change the store to pass it. Any other failure under `db` is a backend bug.
- [ ] **Step 5: Commit** `feat(sessions): entries behind a backend, with a reck.db implementation and a one-time import`

### Task 4: wire the station daemon

**Files:**
- Modify: `daemon/cmd/reck-stationd/main.go`. Move the `orchestrator.MachineID` call (now :631) to before `config.Load` (:402). In station mode, open the database, import, and choose the stores. Close the database on shutdown.
- Create: `daemon/cmd/reck-stationd/storage.go`, holding `openStorage`
- Test: `daemon/cmd/reck-stationd/storage_test.go`

**Interfaces:**
- Consumes: Tasks 1–3.
- Produces:
  - `type storage struct { DB *db.DB; Projects config.ProjectStore; Sessions *sessions.Store }`
  - `func openStorage(logger *slog.Logger, station bool, machine, configPath, sessDir string) storage`. It never fails. In local mode it returns the file stores and `DB == nil`, exactly as today. In station mode it opens `filepath.Dir(configPath)/reck.db`, runs `ImportProjectsFile` and then `sessions.ImportFiles` (projects first, for the foreign key), and returns the database stores. It logs the import counts and each skipped file.
  - Fallback when the open or an import fails (Review Focus 3). It logs at Error level `"reck.db unavailable; running without it"`. Projects come from `FileProjects(configPath)` when that file exists, otherwise from the newest `projects.toml.imported-*` read through a store that refuses writes with a clear error. Sessions are `nil`, which is today's "resume disabled" path.

- [ ] **Step 1: Write the failing tests** in `storage_test.go`:
  - `TestOpenStorage_LocalModeTouchesNoDatabase`: no `reck.db` is created and the file stores are returned.
  - `TestOpenStorage_StationImportsThenUsesTables`: a temp config dir with a `projects.toml` and two session files. Afterwards `reck.db` exists, the sources are renamed, `Projects.Load()` lists the projects, and `Sessions.List` returns the entries.
  - `TestOpenStorage_StationSecondStartImportsNothing`.
  - `TestOpenStorage_UnopenableDatabaseFallsBack`: `reck.db` is a directory. No panic, `DB == nil`, projects load from the file and `Sessions == nil`.
  - `TestOpenStorage_FallbackReadsTheImportedFileReadOnly`: only `projects.toml.imported-20261206` exists and the database is unopenable. Load returns its projects, and `Append` returns an error.
- [ ] **Step 2: Run** `go test ./cmd/reck-stationd/ -run OpenStorage` and expect FAIL.
- [ ] **Step 3: Implement** `openStorage` and switch `main.go` to it. `config.Load(*configPath)` becomes `st.Projects.Load()`, `sessStore` becomes `st.Sessions`, and `NewManager` gets `st.Projects`.
- [ ] **Step 4: Run** `cd daemon && go test ./... -race` and expect PASS, apart from the known pty flake (rerun once).
- [ ] **Step 5: Commit** `feat(stationd): the station keeps projects and sessions in reck.db`

### Task 5: rollback script

**Files:**
- Create: `ops/rollback-db.sh`
- Test: `ops/rollback-db.test.sh` (plain bash in a temp `HOME`)

**Interfaces:**
- Produces: `ops/rollback-db.sh [--dry-run]`. It refuses to run while `reck-stationd` is active (`systemctl --user is-active`). It renames every `*.imported-*` under `~/.config/reck` back to its original name (newest suffix wins, an existing original is never overwritten), moves `reck.db*` to `reck.db.rolledback-<unix>`, and restores `~/.local/bin/reck-stationd.bak-pre-db-1206` if present. It prints each action. Step 9 extends it as more areas move in.

- [ ] **Step 1: Write the failing test.** It sets up a fake `HOME` with `projects.toml.imported-20261206`, `sessions/a.json.imported-20261206` and `reck.db`, then runs the script with a stubbed `systemctl` returning inactive. It asserts that `projects.toml` and `sessions/a.json` are back and `reck.db` is gone. With an `active` stub the script exits 1 and changes nothing.
- [ ] **Step 2: Run** `bash ops/rollback-db.test.sh` and expect FAIL.
- [ ] **Step 3: Implement** the script.
- [ ] **Step 4: Run** it and expect PASS.
- [ ] **Step 5: Commit** `feat(ops): rollback script for the reck.db move`

### Task 6: docs, review, PR

**Files:**
- Modify: `docs/superpowers/specs/2026-12-06-reck-database-design.md`: `projects` keyed `(machine, id)`; the `k:` prefix for shell and codex chat ids; times at millisecond precision
- Modify: `docs/operations.md`: where `reck.db` is, the backups, the import renames and `ops/rollback-db.sh`

- [ ] **Step 1:** Update both docs.
- [ ] **Step 2:** Run the full verification: `cd daemon && go test ./... -race`, `RECK_SESSIONS_BACKEND=db go test ./internal/sessions/ -race`, `go vet ./...`, `pnpm -r test` (nothing in the app changed; this proves it). Expect only the known pre-existing failures.
- [ ] **Step 3:** Independent review (Go reviewer plus database reviewer, Opus). Fix CRITICAL and HIGH findings.
- [ ] **Step 4:** File the issue "Reck database step 1: foundation (projects, chats)", push, and open the PR on the fork with `Closes #<n>`. Merge once green. Do **not** deploy.
