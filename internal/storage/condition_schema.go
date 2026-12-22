package storage

const conditionSchema = `CREATE TABLE condition_decisions (
 run_id TEXT NOT NULL,
 step_id TEXT NOT NULL,
 outcome TEXT NOT NULL CHECK(outcome IN ('run','own_false','target_false')),
 results BLOB NOT NULL,
 event_sequence INTEGER NOT NULL,
 source_run TEXT NOT NULL DEFAULT '',
 source_digest BLOB NOT NULL,
 digest BLOB NOT NULL CHECK(length(digest)=32),
 PRIMARY KEY(run_id, step_id),
 FOREIGN KEY(run_id, step_id) REFERENCES step_runs(run_id, step_id),
 FOREIGN KEY(run_id, event_sequence) REFERENCES run_events(run_id, sequence)
) STRICT;`
