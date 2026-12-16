package storage

const runSchema = `
CREATE TABLE workflow_runs (
 run_id TEXT PRIMARY KEY REFERENCES run_snapshots(run_id),
 status TEXT NOT NULL,
 next_step INTEGER NOT NULL DEFAULT 0 CHECK(next_step >= 0),
 last_sequence INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE step_runs (
 run_id TEXT NOT NULL REFERENCES workflow_runs(run_id),
 step_id TEXT NOT NULL,
 position INTEGER NOT NULL,
 kind TEXT NOT NULL,
 disabled INTEGER NOT NULL,
 outputs BLOB NOT NULL,
 status TEXT NOT NULL DEFAULT 'pending',
 PRIMARY KEY(run_id, step_id),
 UNIQUE(run_id, position)
) STRICT;
CREATE TABLE step_attempts (
 run_id TEXT NOT NULL,
 step_id TEXT NOT NULL,
 attempt_id TEXT NOT NULL,
 status TEXT NOT NULL,
 reason TEXT NOT NULL DEFAULT '',
 PRIMARY KEY(run_id, step_id, attempt_id),
 UNIQUE(run_id, attempt_id),
 FOREIGN KEY(run_id, step_id) REFERENCES step_runs(run_id, step_id)
) STRICT;
CREATE TABLE artifacts (
 run_id TEXT NOT NULL,
 step_id TEXT NOT NULL,
 attempt_id TEXT NOT NULL,
 name TEXT NOT NULL,
 source TEXT NOT NULL,
 filename TEXT NOT NULL,
 size INTEGER NOT NULL CHECK(size > 0),
 sha256 BLOB NOT NULL CHECK(length(sha256) = 32),
 PRIMARY KEY(run_id, step_id, attempt_id, name),
 FOREIGN KEY(run_id, step_id, attempt_id) REFERENCES step_attempts(run_id, step_id, attempt_id)
) STRICT;
CREATE TABLE run_events (
 run_id TEXT NOT NULL REFERENCES workflow_runs(run_id),
 sequence INTEGER NOT NULL CHECK(sequence > 0),
 step_id TEXT,
 attempt_id TEXT,
 status TEXT NOT NULL,
 recorded_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
 PRIMARY KEY(run_id, sequence),
 FOREIGN KEY(run_id, step_id) REFERENCES step_runs(run_id, step_id),
 FOREIGN KEY(run_id, step_id, attempt_id) REFERENCES step_attempts(run_id, step_id, attempt_id)
) STRICT;`
