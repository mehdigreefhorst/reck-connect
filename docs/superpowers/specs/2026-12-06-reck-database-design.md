# Reck database — design

Date: 2026-12-06
Status: approved by Mehdi on 2026-12-06 through a three-round grilling on the
decision page (docs/decision-pages/reck-database.json,
https://claude.ai/artifact/MAJ6uDbSnCUaVfYEnYism7). Supersedes the per-chat
JSON artifact store of #290/#304.

## Intent

Reck's state is a dozen stores of JSON files, each read whole, filtered and
joined in Go, with nothing to query across them. Mehdi wants a proper table
setup: the orchestrator's artifact strip should be a search query over
tables, and the same database should answer questions such as what did my
chats do today, how long were they busy, how long did I take to answer, and
which chat made this artifact, from the orchestrator and from his claude.ai
chats.

## Goals

- One SQLite database, `reck.db`, on the station, holding all of Reck's
  records as tables with keys and foreign keys.
- The orchestrator's strip is one SQL query.
- New records Mehdi asked for: every message sent to a chat with its final
  reply; turns with busy and waiting time; chat reports kept across restarts.
- Read-only query tools for the orchestrator (Reck channel) and for claude.ai
  chats (the CyborgStudio connector).
- Everything existing keeps working, and is moved over without loss.

## Non-goals

- A database on the Mac (decided: station only).
- A direct daemon-to-daemon link (decided: the app's bridge).
- Storing tool calls (Claude Code's transcripts already hold them).
- A scheduled daily review job (the tools make it possible; scheduling it is
  a later step).
- Moving secrets, scrollback, or other programs' hook configs into the
  database.

## Anti-goals

- Losing a chat, session, artifact, inbox message or setting in the move.
- A Mac chat's rows silently never reaching the station.
- A query tool that can write.

## Decisions (Mehdi, decision page)

| Question | Answer |
|---|---|
| Core tables | chats, artifacts, chat artifacts, orchestrator chats |
| Where | Only on the station; the Mac writes to it |
| Path for the Mac's rows | Through the app's bridge |
| Mac offline | Queue and send later |
| Mac without station | Existing Mac chats cannot be resumed; new chats may start, rows queued |
| Side panel table | Written by the app, the list it shows; `placed` column replaces the view files |
| Artifact identity | The full link as it was published |
| Removed chips | Kept, marked removed |
| Sessions | Moved fully into the tables now |
| Migrations | Numbered steps in the daemon, backup copy before each upgrade; old files imported once and kept renamed |
| Also tables this round | orchestrators + permissions, inbox, summaries, reports, settings, usage, projects |
| Stay files | tokens, scrollback, other programs' hook configs |
| Projects file | Table is the truth; `projects.toml` imported once, kept as backup |
| One file | Everything in `reck.db`, usage included |
| Messages | What was sent to a chat and its final reply, who and when; no tool calls |
| Turns | One row per turn: busy time, waiting time, who answered; permission waits apart |
| Retention | Keep everything |
| Query access | Read-only, everything, for the orchestrator and claude.ai chats; named tools plus one free SELECT tool |
| Shipping | In steps (one PR each), deployed all together at the end |

## Architecture

```
            Mac                                   Station
  ┌──────────────────────┐   app bridge   ┌──────────────────────────┐
  │ reck-stationd (Mac)  │◀──────────────▶│ reck-stationd (station)  │
  │  dbclient: remote    │  /orchestrator │  db: reck.db (owner)     │
  │  outbox (queue file) │    /peer ws    │  HTTP /db/* routes       │
  └──────────────────────┘                └───────────┬──────────────┘
           ▲  satellite app carries calls             │ localhost
           │                                          ▼
                                         mcp-taskmanager (CyborgStudio)
                                          reck_* read-only tools ──▶ claude.ai
```

### The database (station)

- File `~/.config/reck/reck.db`, `modernc.org/sqlite`, WAL, `foreign_keys=on`,
  `busy_timeout=5000`; one writer connection (`SetMaxOpenConns(1)` on the
  write handle) and a separate read-only handle (`mode=ro`, `query_only=1`)
  for the query routes.
- Package `daemon/internal/db`: `Open`, migrations, and one repository type
  per area (`ProjectsRepo`, `ChatsRepo`, `ArtifactsRepo`, …) behind
  interfaces, so stores can be swapped and tested with an in-memory database.
- **Migrations**: `daemon/internal/db/migrations/NNNN_name.sql`, embedded,
  applied in order at open inside one transaction each, recorded in
  `schema_migrations(version, name, applied_at)`. Before applying any
  pending step the file is copied to `reck.db.bak-<version>-<unix>` (via
  `VACUUM INTO`, which is safe with WAL).
- **Import** (migration-time, once per area): reads the old files, inserts
  rows, then renames the source to `<name>.imported-<date>`. An import is
  idempotent (keyed inserts with `ON CONFLICT DO NOTHING`), and recorded in
  `imports(area, source, rows, imported_at)`.

### The Mac (no database)

- The Mac daemon uses the same repository interfaces through a **remote
  client** (`dbclient`) that sends each read and write to the station's
  `/db/*` routes **through the app's existing peer bridge**
  (`Peers.Call`, the websocket the satellite holds to `/orchestrator/peer`).
- Writes go into an **outbox**: an append-only JSONL file
  `~/.config/reck/outbox.jsonl` on the Mac, each entry an idempotent
  operation with a client id. A sender drains it whenever the bridge is up,
  in order; the station applies each op idempotently by its id and
  acknowledges. Duplicates are harmless.
- Reads that the Mac needs (its sessions for resume, its settings) go to the
  station. When the bridge is down they fail; existing Mac chats then cannot
  be resumed (accepted). New chats start; their rows wait in the outbox.
- At Mac daemon start with no bridge: it runs with the settings defaults and
  restores nothing until the bridge comes up, then restores as today.
- The Mac never holds a second copy of the data beyond the outbox. The
  outbox file is the only Mac-side state besides tokens and scrollback.

### Tables

All times are UTC unix milliseconds (`INTEGER`). Text ids as Reck has them.

```sql
projects(                                -- keyed per machine: both have "reck-connect"
  machine TEXT NOT NULL, id TEXT NOT NULL, name TEXT, cwd TEXT,
  default_pane TEXT, shell TEXT /*json*/, preamble TEXT,
  archived INTEGER NOT NULL DEFAULT 0, display_name TEXT, sort INTEGER,
  created_at INTEGER, updated_at INTEGER,
  removed_at INTEGER,                    -- removed projects keep their row (and chats)
  PRIMARY KEY (machine, id))

chats(                                   -- was sessions/<project>.json
  id TEXT PRIMARY KEY,                   -- "<machine>|<project>|s:<session>"; shell/codex "…|k:<slot>"
  machine TEXT NOT NULL, project_id TEXT NOT NULL,  -- FK (machine, project_id) → projects
  session_id TEXT, slot_id TEXT, kind TEXT NOT NULL,
  name TEXT, display_name TEXT, cwd TEXT, thread_id TEXT,
  launch TEXT /*json*/, keep_awake INTEGER, awake INTEGER,
  last_pane_id TEXT, was_live INTEGER,
  last_sleep TEXT /*json*/,
  created_at INTEGER, last_active_at INTEGER, closed_at INTEGER)
  -- index (project_id, last_active_at), (machine, last_pane_id)

artifacts(
  id INTEGER PRIMARY KEY, url TEXT UNIQUE NOT NULL,  -- full link as published
  slug TEXT, title TEXT, created_at INTEGER, updated_at INTEGER)

chat_artifacts(
  chat_id TEXT NOT NULL REFERENCES chats(id),
  artifact_id INTEGER NOT NULL REFERENCES artifacts(id),
  first_at INTEGER, updated_at INTEGER, removed_at INTEGER,
  PRIMARY KEY (chat_id, artifact_id))
  -- index (chat_id, removed_at, updated_at)

orchestrators(
  id TEXT PRIMARY KEY, machine TEXT, name TEXT, session_id TEXT,
  first INTEGER, adopted INTEGER, closed INTEGER, hidden INTEGER,
  created_at INTEGER, updated_at INTEGER)

orchestrator_permissions(
  orchestrator_id TEXT REFERENCES orchestrators(id),
  kind TEXT,   -- project | tool | launch
  value TEXT, PRIMARY KEY (orchestrator_id, kind, value))

orchestrator_chats(                      -- the side panel
  orchestrator_id TEXT REFERENCES orchestrators(id),
  chat_id TEXT REFERENCES chats(id),
  placed INTEGER NOT NULL DEFAULT 0,     -- placed by it, vs shown because awake
  position INTEGER, updated_at INTEGER,
  PRIMARY KEY (orchestrator_id, chat_id))

inbox_messages(id TEXT PRIMARY KEY /*inb-N*/, seq INTEGER UNIQUE, inbox TEXT,
  sender TEXT, sender_chat TEXT, status TEXT, from_name TEXT, title TEXT,
  body TEXT, url TEXT, ref TEXT, at INTEGER)
  -- index (inbox, at), (inbox, sender, ref)
inboxes(name TEXT PRIMARY KEY, owner TEXT, paused INTEGER, wait TEXT /*json*/,
  formerly TEXT /*json*/)
inbox_subscriptions(inbox TEXT REFERENCES inboxes(name), chat_id TEXT,
  PRIMARY KEY (inbox, chat_id))
inbox_reads(inbox TEXT, chat_id TEXT, seq INTEGER, PRIMARY KEY (inbox, chat_id))
inbox_senders(key_hash TEXT PRIMARY KEY, name TEXT, scopes TEXT /*json*/)
inbox_permissions(chat_id TEXT PRIMARY KEY, perms TEXT /*json*/)

summaries(id INTEGER PRIMARY KEY, chat_id TEXT REFERENCES chats(id),
  at INTEGER, since INTEGER, trigger TEXT, outcome TEXT, kind TEXT,
  text TEXT, model TEXT, tokens INTEGER, anchor TEXT, slot TEXT)
  -- index (chat_id, at)
summary_forks(session_id TEXT PRIMARY KEY, pid INTEGER, cwd TEXT, started_at INTEGER)

reports(id INTEGER PRIMARY KEY, epoch TEXT, seq INTEGER,
  chat_id TEXT, orchestrator_id TEXT, kind TEXT, body TEXT /*json*/, at INTEGER)

messages(id INTEGER PRIMARY KEY, chat_id TEXT REFERENCES chats(id),
  turn_id INTEGER REFERENCES turns(id),
  role TEXT,      -- sent | reply
  sender TEXT,    -- user | orchestrator:<id> | chat:<id> | task | system
  text TEXT, at INTEGER)
  -- index (chat_id, at), (at)

turns(id INTEGER PRIMARY KEY, chat_id TEXT REFERENCES chats(id),
  started_at INTEGER, ended_at INTEGER,        -- busy = ended - started - permission_wait_ms
  permission_wait_ms INTEGER NOT NULL DEFAULT 0,
  next_message_at INTEGER, answered_by TEXT,   -- waiting = next_message_at - ended_at
  outcome TEXT)   -- done | interrupted | error
  -- index (chat_id, started_at), (started_at)

settings(scope TEXT, key TEXT, value TEXT /*json*/, updated_at INTEGER,
  PRIMARY KEY (scope, key))   -- scope = machine id; replaces the settings files

-- usage: the existing usage tables (context_samples, quota_samples,
-- turn_usage, agent_sessions, plan_samples) move in unchanged, plus a
-- machine column; usage settings join `settings`.

outbox_applied(op_id TEXT PRIMARY KEY, machine TEXT, applied_at INTEGER)
schema_migrations(version INTEGER PRIMARY KEY, name TEXT, applied_at INTEGER)
imports(area TEXT, source TEXT, rows INTEGER, imported_at INTEGER,
  PRIMARY KEY (area, source))
```

### The strip queries

Chat strip:
```sql
SELECT a.url, a.title, a.slug, ca.updated_at FROM chat_artifacts ca
JOIN artifacts a ON a.id = ca.artifact_id
WHERE ca.chat_id = ? AND ca.removed_at IS NULL
ORDER BY ca.updated_at DESC LIMIT ?;   -- settings: max_per_chat
```
Orchestrator strip (its own chat is a row in its panel):
```sql
SELECT a.url, a.title, MAX(ca.updated_at) AS last,
       (SELECT chat_id FROM chat_artifacts x WHERE x.artifact_id = a.id
        AND x.chat_id IN (SELECT chat_id FROM orchestrator_chats WHERE orchestrator_id = ?)
        AND x.removed_at IS NULL ORDER BY x.updated_at DESC LIMIT 1) AS from_chat
FROM orchestrator_chats oc
JOIN chat_artifacts ca ON ca.chat_id = oc.chat_id AND ca.removed_at IS NULL
JOIN artifacts a ON a.id = ca.artifact_id
WHERE oc.orchestrator_id = ?
GROUP BY a.id ORDER BY last DESC LIMIT ?;  -- settings: max_per_orchestrator
```
`GET /orchestrator/{id}/artifacts` serves it with the source chat's project
for the tag. The app's in-memory gathering (`orchestrate/artifacts.ts`) is
replaced by this route; the tag and tooltip stay as built.

### Where the new records come from

- **messages (sent)**: the `UserPromptSubmit` hook the daemon already
  receives per pane, plus Reck's own sends (orchestrator `send`, inbox
  delivery, chat start prompt), which know the sender. A prompt typed by
  Mehdi arrives only through the hook: sender `user`. A prompt Reck typed
  for the orchestrator is matched by text+pane within a short window to the
  send that caused it, so it is recorded once with sender
  `orchestrator:<id>`.
- **messages (reply)**: the `Stop` hook; the reply text is the last
  assistant message, read from the transcript path the hook gives.
- **turns**: start at the prompt submit, end at `Stop` (or interrupt /
  `StopFailure`), `permission_wait_ms` summed from the permission-prompt
  state the daemon already tracks, `next_message_at`/`answered_by` filled
  by the next turn's start.
- **reports**: the `ReportLog` ring writes through to the table.

### Query access

- Station daemon routes, bearer-authenticated, on the read-only handle:
  - `GET /db/review?day=YYYY-MM-DD` (messages, turns with busy/waiting time,
    summaries, artifacts of the day, per chat)
  - `GET /db/chat?id=` (a chat's messages, turns, summaries, artifacts)
  - `GET /db/artifacts?chat=|project=|orchestrator=`
  - `POST /db/query {sql, params}`: one statement, must start with `SELECT`
    or `WITH`, run on the read-only handle with `query_only`, a 5 s
    deadline and a 1000-row cap.
- **Reck channel** (orchestrator chats): tools `reck_review`, `reck_chat`,
  `reck_artifacts`, `reck_query`, calling those routes.
- **CyborgStudio connector** (`services/mcp-taskmanager`, station port
  3101): the same four tools, calling `http://127.0.0.1:7315` with the
  station daemon's token from its environment. Separate PR in the
  CyborgStudio repo.

### Moving each store

| Area | Old | Becomes | Readers to switch |
|---|---|---|---|
| projects | `projects.toml` | `projects` | config package, every project lookup |
| chats | `sessions/<project>.json` | `chats` | sessions package (resume, naming, live, sleep record) |
| artifacts | `artifacts/<p>/<s>.json`, `artifacts-settings.json` | `artifacts`, `chat_artifacts`, `settings` | artifacts store, `/chats`, panes |
| orchestrators | `.orchestrator-state/orchestrators.json`, `view*.json` | `orchestrators`, `orchestrator_permissions`, `orchestrator_chats` | orchestrator registry, views |
| inbox | `inbox/log.jsonl`, `inbox/state.json` | the six inbox tables | inbox package |
| summaries | `summaries/<p>/<s>.jsonl`, `summary-forks.json`, settings | `summaries`, `summary_forks`, `settings` | summaries package |
| reports | memory | `reports` | chats.ReportLog |
| settings | `*-settings.json`, `hibernation.json`, orchestrator `settings.json` | `settings` | each settings store |
| usage | `usage/usage.db` | same tables in `reck.db` | usage package (re-pointed; `ATTACH` + copy) |

Each area keeps its package API; only its storage changes, so callers move
little.

## Build steps (one PR each, merged in order, deployed together)

1. **Foundation**: `internal/db` (open, migrations, backup, imports,
   repositories interface), projects table + import, chats table + import,
   with sessions reading and writing through it.
2. **Artifacts**: tables, import, the two strip queries, the orchestrator
   artifacts route; app switches to the route.
3. **Orchestrators**: orchestrators, permissions, side panel table; the app
   writes its panel.
4. **Inbox and reports**.
5. **Summaries, messages and turns** (hooks wiring).
6. **Settings and usage**.
7. **Mac remote client and outbox** over the bridge.
8. **Query routes and tools**: daemon routes, Reck channel tools; CyborgStudio
   connector PR.
9. **Deploy**: backups of every old file and both binaries, station first
   (migration runs, imports), check counts against the old files, then the
   Mac daemon and app; connector service restart.

Each step: tests first, Go and app suites, browser and Electron e2e, a review
by independent reviewers, PR closing its issue.

## Rollback

Old files are renamed, not deleted; the previous binaries are kept as
`.bak-pre-db-1206`. Rolling back is: stop the daemon, put the binaries back,
rename the files back (a script `ops/rollback-db.sh` does both). Rows written
after the deploy exist only in `reck.db` and are lost on rollback; the deploy
note says so.

## Calls made here, not decided by the user

- Step 1 (built): projects are keyed `(machine, id)`; a removed project is
  marked `removed_at`, not deleted, so its chats keep their project; chats
  of a project with no registry row (the orchestrator's own, long-removed
  ones) get a row born removed, so they never appear on the rail.
- Step 1: shell and codex rows use the chat id prefix `k:<slot>`.
- Step 1: times are stored at millisecond precision.
- Step 1: a session save writes only the rows that changed (a project on
  the station has 268 chats, and every Touch saves the list).
- Step 1: if reck.db cannot be opened or upgraded the station still
  starts, without resume, with projects from projects.toml or read-only
  from its imported copy.

- Times as unix milliseconds; JSON columns for nested values that are never
  queried by part (launch options, wait rules).
- A separate read-only database handle for every query route.
- The outbox is a JSONL file with idempotent op ids, not a table, since the
  Mac has no database.
- Usage moves by copying its tables into `reck.db` at migration; the old
  `usage.db` is kept renamed.
- `GET /chats` keeps its shape; it reads from the tables.
- Message sender attribution for orchestrator-typed prompts by matching the
  send to the hook within a short window.
