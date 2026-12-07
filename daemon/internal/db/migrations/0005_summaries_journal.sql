-- Step 5: chat summaries, and every prompt, reply and turn of a chat.
-- chat_id is <machine>|<project>|s:<session>; no foreign key to chats
-- (a chat's row may come after its first event), as chat_artifacts.
CREATE TABLE summaries (
  id           INTEGER PRIMARY KEY,
  machine      TEXT NOT NULL,
  project_id   TEXT NOT NULL,
  chat_id      TEXT NOT NULL,
  at           INTEGER NOT NULL,
  since        INTEGER,
  trigger      TEXT,
  outcome      TEXT,
  kind         TEXT,
  text         TEXT,
  model        TEXT,
  input_tokens INTEGER,
  cache_read   INTEGER,
  anchor       TEXT,
  slot         TEXT
);
CREATE INDEX summaries_chat ON summaries(chat_id, at);
CREATE INDEX summaries_project ON summaries(machine, project_id);

CREATE TABLE turns (
  id                 INTEGER PRIMARY KEY,
  chat_id            TEXT NOT NULL,
  sender             TEXT,            -- who started it: user | orchestrator:<id> | system
  started_at         INTEGER,
  ended_at           INTEGER,         -- busy = ended - started - permission_wait_ms
  permission_wait_ms INTEGER NOT NULL DEFAULT 0,
  next_message_at    INTEGER,         -- waiting = next_message_at - ended_at
  answered_by        TEXT,
  outcome            TEXT             -- done | interrupted | error
);
CREATE INDEX turns_chat ON turns(chat_id, started_at);
CREATE INDEX turns_started ON turns(started_at);

CREATE TABLE messages (
  id      INTEGER PRIMARY KEY,
  chat_id TEXT NOT NULL,
  turn_id INTEGER REFERENCES turns(id),
  role    TEXT NOT NULL,              -- sent | reply
  sender  TEXT,                       -- user | orchestrator:<id> | system | agent
  text    TEXT,
  at      INTEGER NOT NULL
);
CREATE INDEX messages_chat ON messages(chat_id, at);
CREATE INDEX messages_at ON messages(at);
