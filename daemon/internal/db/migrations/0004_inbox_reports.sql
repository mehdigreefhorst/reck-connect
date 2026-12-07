-- Step 4: the inbox and chat reports. Every row carries the machine whose
-- daemon keeps it. Messages are never deleted.
CREATE TABLE inbox_messages (
  machine     TEXT NOT NULL,
  id          TEXT NOT NULL,          -- inb-N
  seq         INTEGER NOT NULL,       -- N
  inbox       TEXT NOT NULL,          -- a name, or @<chat id>
  sender      TEXT NOT NULL,
  sender_chat TEXT,
  status      TEXT,
  from_name   TEXT,
  title       TEXT,
  body        TEXT,
  url         TEXT,
  ref         TEXT,
  at          INTEGER NOT NULL,
  turn_at     INTEGER,
  PRIMARY KEY (machine, id),
  UNIQUE (machine, seq)
);
CREATE INDEX inbox_messages_inbox ON inbox_messages(machine, inbox, at);
CREATE INDEX inbox_messages_ref ON inbox_messages(machine, inbox, sender, ref);

CREATE TABLE inboxes (
  machine TEXT NOT NULL, name TEXT NOT NULL,
  owner TEXT, paused INTEGER NOT NULL DEFAULT 0, wait INTEGER,
  PRIMARY KEY (machine, name)
);
CREATE TABLE inbox_subscriptions (
  machine TEXT NOT NULL, inbox TEXT NOT NULL, chat_id TEXT NOT NULL, position INTEGER NOT NULL,
  PRIMARY KEY (machine, inbox, chat_id)
);
CREATE TABLE inbox_reads (
  machine TEXT NOT NULL, chat_id TEXT NOT NULL, inbox TEXT NOT NULL, seq INTEGER NOT NULL,
  PRIMARY KEY (machine, chat_id, inbox)
);
-- Per chat and inbox: the last notice that went to its stand-ins instead.
CREATE TABLE inbox_covered (
  machine TEXT NOT NULL, chat_id TEXT NOT NULL, inbox TEXT NOT NULL, seq INTEGER NOT NULL,
  PRIMARY KEY (machine, chat_id, inbox)
);
-- The ids a chat had before (/clear, /resume), oldest first.
CREATE TABLE inbox_formerly (
  machine TEXT NOT NULL, chat_id TEXT NOT NULL, old_id TEXT NOT NULL, position INTEGER NOT NULL,
  PRIMARY KEY (machine, chat_id, old_id)
);
CREATE TABLE inbox_senders (
  machine TEXT NOT NULL, id TEXT NOT NULL, label TEXT, key_hash TEXT NOT NULL,
  scopes TEXT NOT NULL,                -- JSON array
  owner TEXT, created_at INTEGER, wait INTEGER, position INTEGER NOT NULL,
  PRIMARY KEY (machine, id)
);
CREATE TABLE inbox_permissions (
  machine TEXT NOT NULL, chat_id TEXT NOT NULL, perm TEXT NOT NULL,
  PRIMARY KEY (machine, chat_id)
);
CREATE TABLE inbox_flags (
  machine TEXT PRIMARY KEY, read_since INTEGER NOT NULL DEFAULT 0
);

-- Every chat report, as the orchestrators got it. body is the report's JSON.
CREATE TABLE reports (
  id              INTEGER PRIMARY KEY,
  machine         TEXT NOT NULL,
  epoch           TEXT NOT NULL,
  seq             INTEGER NOT NULL,
  chat_id         TEXT,
  orchestrator_id TEXT,
  kind            TEXT,
  body            TEXT NOT NULL,
  at              INTEGER,
  UNIQUE (machine, epoch, seq)
);
CREATE INDEX reports_chat ON reports(chat_id, at);
CREATE INDEX reports_at ON reports(at);
