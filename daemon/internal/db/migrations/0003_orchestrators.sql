-- Step 3: orchestrators and the side panel. Rows are per machine: both
-- daemons have an orchestrator "main". permissions is the JSON of
-- proto.OrchestratorPermissions (NULL: from before permissions, allows
-- everything). A removed orchestrator keeps its row, marked removed_at.
CREATE TABLE orchestrators (
  machine     TEXT NOT NULL,
  id          TEXT NOT NULL,
  name        TEXT NOT NULL,
  session_id  TEXT,
  adopted     INTEGER NOT NULL DEFAULT 0,
  closed      INTEGER NOT NULL DEFAULT 0,
  hidden      INTEGER NOT NULL DEFAULT 0,
  permissions TEXT,
  sort        INTEGER NOT NULL DEFAULT 0,
  created_at  INTEGER,
  updated_at  INTEGER,
  removed_at  INTEGER,
  PRIMARY KEY (machine, id)
);

-- The side panel: placed (the orchestrator put the chat there; the daemon
-- writes it) and shown (the app's panel shows it; the app writes it). A
-- row with neither is deleted.
CREATE TABLE orchestrator_chats (
  machine         TEXT NOT NULL,
  orchestrator_id TEXT NOT NULL,
  chat_id         TEXT NOT NULL,
  placed          INTEGER NOT NULL DEFAULT 0,
  shown           INTEGER NOT NULL DEFAULT 0,
  position        INTEGER,
  updated_at      INTEGER,
  PRIMARY KEY (machine, orchestrator_id, chat_id),
  FOREIGN KEY (machine, orchestrator_id) REFERENCES orchestrators(machine, id)
);
CREATE INDEX orchestrator_chats_chat ON orchestrator_chats(chat_id);
