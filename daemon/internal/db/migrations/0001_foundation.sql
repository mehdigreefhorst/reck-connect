-- 0001: the import ledger, projects and chats (Reck database step 1).
CREATE TABLE imports(
  area TEXT NOT NULL, source TEXT NOT NULL, rows INTEGER NOT NULL,
  imported_at INTEGER NOT NULL,
  PRIMARY KEY (area, source));

CREATE TABLE projects(
  machine TEXT NOT NULL, id TEXT NOT NULL,
  name TEXT NOT NULL, cwd TEXT NOT NULL, default_pane TEXT, shell TEXT,
  preamble TEXT, archived INTEGER NOT NULL DEFAULT 0, display_name TEXT,
  sort INTEGER NOT NULL, created_at INTEGER, updated_at INTEGER,
  -- removed_at: a removed project keeps its row, so its chats keep their
  -- project and their history; adding the id again brings the row back.
  removed_at INTEGER,
  PRIMARY KEY (machine, id));

-- awake and auto_title_at_rename are nullable on purpose: NULL is the nil
-- pointer of sessions.Entry ("not recorded"), distinct from false / "".
CREATE TABLE chats(
  id TEXT PRIMARY KEY, machine TEXT NOT NULL, project_id TEXT NOT NULL,
  kind TEXT NOT NULL, session_id TEXT, slot_id TEXT,
  name TEXT, display_name TEXT, auto_title_at_rename TEXT, cwd TEXT,
  thread_id TEXT, shell_argv TEXT, launch TEXT,
  keep_awake INTEGER NOT NULL DEFAULT 0, awake INTEGER,
  last_pane_id TEXT, was_live INTEGER NOT NULL DEFAULT 0,
  last_sleep TEXT, created_at INTEGER, last_active_at INTEGER,
  FOREIGN KEY (machine, project_id) REFERENCES projects(machine, id));
CREATE INDEX chats_project ON chats(machine, project_id, last_active_at);
CREATE INDEX chats_pane ON chats(machine, project_id, last_pane_id);
