package storage

const approvalSchema = `
CREATE TABLE approvals (
 id TEXT PRIMARY KEY,
 run_id TEXT NOT NULL,
 step_id TEXT NOT NULL,
 target TEXT NOT NULL,
 scope BLOB NOT NULL,
 sequence INTEGER NOT NULL,
 expires_ms INTEGER NOT NULL,
 created_ms INTEGER NOT NULL,
 decision TEXT NOT NULL DEFAULT 'pending' CHECK(decision IN ('pending','approved','rejected','superseded','cancelled')),
 feedback TEXT NOT NULL DEFAULT '',
 decided_ms INTEGER,
 FOREIGN KEY(run_id,step_id) REFERENCES step_runs(run_id,step_id),
 FOREIGN KEY(run_id,target) REFERENCES step_runs(run_id,step_id)
) STRICT;
CREATE TRIGGER immutable_gate_scope BEFORE UPDATE OF id,run_id,step_id,target,scope,sequence,created_ms ON approvals
BEGIN
 SELECT RAISE(ABORT,'immutable gate request');
END;
CREATE UNIQUE INDEX pending_gate ON approvals(run_id,step_id) WHERE decision='pending';

CREATE TABLE permission_requests (
 id TEXT NOT NULL UNIQUE,
 run_id TEXT NOT NULL,
 step_id TEXT NOT NULL,
 attempt_id TEXT NOT NULL,
 provider TEXT NOT NULL,
 request_id TEXT NOT NULL,
 expires_ms INTEGER NOT NULL,
 created_ms INTEGER NOT NULL,
 decision TEXT NOT NULL DEFAULT 'pending' CHECK(decision IN ('pending','allowed','denied','cancelled')),
 decided_ms INTEGER,
 PRIMARY KEY(run_id,step_id,attempt_id,provider,request_id),
 FOREIGN KEY(run_id,step_id,attempt_id) REFERENCES step_attempts(run_id,step_id,attempt_id)
) STRICT;

-- A run can still be running while cancellation is being signalled.
CREATE VIEW decision_runs AS
 SELECT r.* FROM workflow_runs r WHERE NOT EXISTS (
 SELECT 1 FROM run_events e WHERE e.run_id=r.run_id AND e.status='cancel_requested'
 AND e.step_id IS NULL AND e.attempt_id IS NULL);
CREATE VIEW active_gates AS
 SELECT r.run_id,r.last_sequence,v.workflow_version_id,g.step_id,t.step_id AS target
 FROM decision_runs r JOIN run_snapshots v USING(run_id)
 JOIN step_runs g ON g.run_id=r.run_id AND g.position=r.next_step
 JOIN step_runs t ON t.run_id=r.run_id AND t.position>g.position
 WHERE r.status='awaiting_approval' AND g.status=r.status AND g.kind='approval' AND g.disabled=0
 AND t.status='pending' AND t.disabled=0 AND t.kind IN ('command','agent');

CREATE TRIGGER close_attempt_permissions AFTER UPDATE OF status ON step_attempts
WHEN NEW.status <> 'running'
BEGIN
 UPDATE permission_requests SET decision='cancelled',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
 WHERE run_id=NEW.run_id AND step_id=NEW.step_id AND attempt_id=NEW.attempt_id AND decision='pending';
END;
CREATE TRIGGER close_run_requests AFTER UPDATE OF status ON workflow_runs
WHEN NEW.status IN ('cancelled','failed','interrupted','completed')
` + cancelPendingRequestsSQL + `
CREATE TRIGGER close_requested_decisions AFTER INSERT ON run_events
WHEN NEW.status='cancel_requested' AND NEW.step_id IS NULL AND NEW.attempt_id IS NULL
` + cancelPendingRequestsSQL

const cancelPendingRequestsSQL = `BEGIN
 UPDATE approvals SET decision='cancelled',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
 WHERE run_id=NEW.run_id AND decision='pending';
 UPDATE permission_requests SET decision='cancelled',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
 WHERE run_id=NEW.run_id AND decision='pending';
END;`
