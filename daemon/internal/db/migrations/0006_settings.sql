-- Step 6: Reck's own settings, one JSON document per (machine, name).
CREATE TABLE settings (
  scope      TEXT NOT NULL,   -- the machine id
  key        TEXT NOT NULL,   -- the old file's name without .json
  value      TEXT NOT NULL,   -- JSON
  updated_at INTEGER NOT NULL,
  PRIMARY KEY (scope, key)
);
