package storage

// A configuration change invalidates open reviews, including reviews in
// another window. Nothing reads settings.active_project since a run names its
// own project; the column stays so that older databases open unchanged.
const catalogSchema = `
CREATE TABLE agent_profiles(
 id TEXT PRIMARY KEY, name TEXT UNIQUE NOT NULL, config TEXT NOT NULL
) STRICT;
CREATE TABLE projects(
 id TEXT PRIMARY KEY, root TEXT UNIQUE NOT NULL,
 profile_id TEXT REFERENCES agent_profiles(id), config TEXT NOT NULL
) STRICT;
ALTER TABLE settings ADD COLUMN active_project TEXT REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE settings ADD COLUMN theme TEXT NOT NULL DEFAULT 'system';
ALTER TABLE settings ADD COLUMN default_workspace TEXT NOT NULL DEFAULT '';
ALTER TABLE settings ADD COLUMN shell TEXT NOT NULL DEFAULT '';
ALTER TABLE settings ADD COLUMN timeout_seconds INTEGER NOT NULL DEFAULT 0;
ALTER TABLE settings ADD COLUMN max_attempts INTEGER NOT NULL DEFAULT 1;
ALTER TABLE settings ADD COLUMN retention_days INTEGER NOT NULL DEFAULT 0;
ALTER TABLE run_snapshots ADD COLUMN project_id TEXT;
ALTER TABLE run_snapshots ADD COLUMN review_digest TEXT;
ALTER TABLE settings ADD COLUMN generation INTEGER NOT NULL DEFAULT 0;
ALTER TABLE workflow_versions ADD COLUMN managed INTEGER NOT NULL DEFAULT 0;
CREATE TABLE workflow_catalog(
 id TEXT PRIMARY KEY, version_id TEXT NOT NULL UNIQUE REFERENCES workflow_versions(id)
) STRICT;
CREATE TABLE workflow_reviews(
 project_id TEXT NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
 version_id TEXT NOT NULL REFERENCES workflow_catalog(version_id) ON DELETE CASCADE,
 digest TEXT NOT NULL, generation INTEGER NOT NULL,
 PRIMARY KEY(project_id,version_id)
) STRICT;
CREATE TRIGGER forget_reviews BEFORE UPDATE OF version_id ON workflow_catalog BEGIN
 DELETE FROM workflow_reviews WHERE version_id=OLD.version_id;
END;
-- A prepared run cannot outlive its authorization. This also covers
-- linked runs, which carry the original project's review scope.
CREATE TRIGGER require_workflow_review BEFORE INSERT ON workflow_runs
WHEN EXISTS (
 SELECT 1 FROM run_snapshots s JOIN workflow_versions v ON v.id=s.workflow_version_id
 WHERE s.run_id=NEW.run_id AND v.managed=1 AND NOT EXISTS (
 SELECT 1 FROM workflow_reviews r JOIN settings c ON c.id=1 AND c.generation=r.generation
 WHERE r.project_id=s.project_id AND r.version_id=v.id AND r.digest=s.review_digest))
BEGIN SELECT RAISE(ABORT,'workflow review required'); END;
CREATE TRIGGER settings_changed AFTER UPDATE OF default_workspace,shell,timeout_seconds,max_attempts ON settings
WHEN OLD.default_workspace!=NEW.default_workspace OR OLD.shell!=NEW.shell
 OR OLD.timeout_seconds!=NEW.timeout_seconds OR OLD.max_attempts!=NEW.max_attempts BEGIN
 UPDATE settings SET generation=generation+1;
END;
CREATE TRIGGER project_changed AFTER UPDATE ON projects BEGIN
 UPDATE settings SET generation=generation+1;
END;
CREATE TRIGGER profile_added AFTER INSERT ON agent_profiles BEGIN
 UPDATE settings SET generation=generation+1;
END;
CREATE TRIGGER profile_changed AFTER UPDATE ON agent_profiles BEGIN
 UPDATE settings SET generation=generation+1;
END;
CREATE TRIGGER profile_removed AFTER DELETE ON agent_profiles BEGIN
 UPDATE settings SET generation=generation+1;
END;`
