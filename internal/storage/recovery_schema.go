package storage

const recoverySchema = `
ALTER TABLE workflow_runs ADD COLUMN parent_id TEXT REFERENCES workflow_runs(run_id);
ALTER TABLE workflow_runs ADD COLUMN session TEXT NOT NULL DEFAULT '';
ALTER TABLE workflow_runs ADD COLUMN workspace_hash BLOB CHECK(length(workspace_hash)=32);
ALTER TABLE step_attempts ADD COLUMN uncertain INTEGER NOT NULL DEFAULT 1;
UPDATE step_attempts SET uncertain=0 WHERE status='completed';
ALTER TABLE run_snapshots ADD COLUMN from_step TEXT NOT NULL DEFAULT '';
ALTER TABLE run_snapshots ADD COLUMN feedback TEXT NOT NULL DEFAULT '';

-- Reuse immutable source attempts directly. Never invent a local execution.
CREATE TABLE reused_steps (
 run_id TEXT NOT NULL,
 step_id TEXT NOT NULL,
 source_run TEXT NOT NULL,
 source_attempt TEXT NOT NULL,
 PRIMARY KEY(run_id,step_id),
 FOREIGN KEY(run_id,step_id) REFERENCES step_runs(run_id,step_id),
 FOREIGN KEY(source_run,step_id,source_attempt) REFERENCES step_attempts(run_id,step_id,attempt_id)
) STRICT;`
