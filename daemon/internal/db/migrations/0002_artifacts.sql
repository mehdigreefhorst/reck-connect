-- Step 2: artifacts. One row per artifact (the full link as published),
-- one row per chat that published it. A chip taken off a strip keeps its
-- row, marked removed_at. chat_id is the chat id text (machine|project|
-- s:session) without a foreign key: an artifact can arrive before its chat
-- has a row.
CREATE TABLE artifacts (
  id         INTEGER PRIMARY KEY,
  url        TEXT NOT NULL UNIQUE,
  slug       TEXT,
  title      TEXT,
  created_at INTEGER,
  updated_at INTEGER
);
CREATE INDEX artifacts_slug ON artifacts(slug) WHERE slug IS NOT NULL;

CREATE TABLE chat_artifacts (
  chat_id     TEXT NOT NULL,
  artifact_id INTEGER NOT NULL REFERENCES artifacts(id),
  first_at    INTEGER,
  updated_at  INTEGER,
  removed_at  INTEGER,
  arrival     INTEGER NOT NULL DEFAULT 0, -- equal times: the latest arrival first
  PRIMARY KEY (chat_id, artifact_id)
);
CREATE INDEX chat_artifacts_strip ON chat_artifacts(chat_id, removed_at, updated_at);
CREATE INDEX chat_artifacts_artifact ON chat_artifacts(artifact_id);
