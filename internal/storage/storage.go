// Package storage owns Vela's local SQLite database.
package storage

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite"
)

type Store struct {
	db       *sql.DB
	session  string
	lockMu   sync.Mutex
	lock     *os.File
	hookMu   sync.RWMutex
	onEvents func([]RunEvent)
}

// Open creates the database if needed and applies pending migrations.
func Open(ctx context.Context, path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("empty database path")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, err
	}
	// Create privately without opening and closing an existing SQLite file,
	// which could release another connection's POSIX locks.
	file, err := os.OpenFile(abs, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err == nil {
		if err := file.Close(); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrExist) {
		return nil, err
	}

	// SQLite pragmas are connection-local. Configure every pooled connection.
	dsn := url.URL{Scheme: "file", Path: abs, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)&_txlock=immediate"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	lockFile, err := acquireStoreLock(abs)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("lock database: %w", err)
	}
	if err := migrate(ctx, db, migrations); err != nil {
		releaseStoreLock(lockFile)
		db.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	return &Store{db: db, session: rand.Text(), lock: lockFile}, nil
}

func (s *Store) Close() error {
	dbErr := s.db.Close()
	s.lockMu.Lock()
	lockFile := s.lock
	s.lock = nil
	s.lockMu.Unlock()
	lockErr := releaseStoreLock(lockFile)
	return errors.Join(dbErr, lockErr)
}

// SetEventHook registers a callback invoked strictly after SQLite commits
// durable run events. Pass nil to detach.
func (s *Store) SetEventHook(fn func([]RunEvent)) {
	s.hookMu.Lock()
	s.onEvents = fn
	s.hookMu.Unlock()
}

func (s *Store) emitEvents(events []RunEvent) {
	if len(events) == 0 {
		return
	}
	s.hookMu.RLock()
	fn := s.onEvents
	s.hookMu.RUnlock()
	if fn != nil {
		fn(events)
	}
}

// Append only. The number of applied migrations is SQLite's user_version.
var migrations = []string{
	`CREATE TABLE settings (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		max_concurrent_runs INTEGER NOT NULL CHECK (max_concurrent_runs > 0),
		notifications INTEGER NOT NULL CHECK (notifications IN (0, 1))
	) STRICT;
	INSERT INTO settings (id, max_concurrent_runs, notifications) VALUES (1, 1, 0);`,
	`CREATE TABLE workflow_versions (
		id TEXT PRIMARY KEY NOT NULL,
		workflow_id TEXT NOT NULL,
		definition_yaml BLOB NOT NULL
	) STRICT;
	CREATE TABLE run_snapshots (
		run_id TEXT PRIMARY KEY NOT NULL,
		workflow_version_id TEXT NOT NULL REFERENCES workflow_versions(id),
		frozen_json BLOB NOT NULL
	) STRICT;`,
	runSchema,
	approvalSchema,
	recoverySchema,
	catalogSchema,
	retentionSchema,
	`ALTER TABLE step_attempts ADD COLUMN survivor_cleared INTEGER NOT NULL DEFAULT 0;`,
	conditionSchema,
	// No table changes. A run with loops keeps its rounds in frozen_json, which
	// an older app would run as the unexpanded workflow, so it must refuse.
	`SELECT 1;`,
	// No table changes. Profiles and snapshots gained levels and switches that
	// an older app would ignore and so run wider than reviewed; it must refuse.
	`SELECT 1;`,
	// No table changes. Profiles and snapshots gained a list of chosen MCP
	// servers that an older app would ignore and so start every server.
	`SELECT 1;`,
	// The usage limit that stopped an attempt. A reset time of 0 is unknown.
	`ALTER TABLE step_attempts ADD COLUMN limit_kind TEXT NOT NULL DEFAULT '';
	ALTER TABLE step_attempts ADD COLUMN limit_resets_ms INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE step_attempts ADD COLUMN limit_changed_workspace INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE workflow_runs ADD COLUMN auto_resumes INTEGER NOT NULL DEFAULT 0;`,
	// Commit identities stored in Settings and optionally chosen per project.
	`CREATE TABLE commit_identities(
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		email TEXT NOT NULL,
		UNIQUE(name,email)
	) STRICT;
	ALTER TABLE projects ADD COLUMN identity_id TEXT REFERENCES commit_identities(id);`,
	// Session ID and source attempt for agent session continuity.
	`ALTER TABLE step_attempts ADD COLUMN session_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE step_attempts ADD COLUMN continued_run_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE step_attempts ADD COLUMN continued_step_id TEXT NOT NULL DEFAULT '';
	ALTER TABLE step_attempts ADD COLUMN continued_attempt_id TEXT NOT NULL DEFAULT '';`,
	// Questions asked by an agent during an attempt.
	`CREATE TABLE agent_questions (
		id TEXT NOT NULL UNIQUE,
		run_id TEXT NOT NULL,
		step_id TEXT NOT NULL,
		attempt_id TEXT NOT NULL,
		provider TEXT NOT NULL,
		request_id TEXT NOT NULL,
		questions_json TEXT NOT NULL,
		answers_json TEXT NOT NULL DEFAULT '',
		state TEXT NOT NULL DEFAULT 'pending' CHECK(state IN ('pending','answered','expired','cancelled')),
		created_ms INTEGER NOT NULL,
		expires_ms INTEGER NOT NULL,
		decided_ms INTEGER,
		PRIMARY KEY(run_id,step_id,attempt_id,provider,request_id),
		FOREIGN KEY(run_id,step_id,attempt_id) REFERENCES step_attempts(run_id,step_id,attempt_id)
	) STRICT;
	CREATE TRIGGER close_attempt_questions AFTER UPDATE OF status ON step_attempts
	WHEN NEW.status <> 'running'
	BEGIN
		UPDATE agent_questions SET state='cancelled',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
		WHERE run_id=NEW.run_id AND step_id=NEW.step_id AND attempt_id=NEW.attempt_id AND state='pending';
	END;
	CREATE TRIGGER close_run_questions AFTER UPDATE OF status ON workflow_runs
	WHEN NEW.status IN ('cancelled','failed','interrupted','completed')
	BEGIN
		UPDATE agent_questions SET state='cancelled',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
		WHERE run_id=NEW.run_id AND state='pending';
	END;
	CREATE TRIGGER close_requested_questions AFTER INSERT ON run_events
	WHEN NEW.status='cancel_requested' AND NEW.step_id IS NULL AND NEW.attempt_id IS NULL
	BEGIN
		UPDATE agent_questions SET state='cancelled',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
		WHERE run_id=NEW.run_id AND state='pending';
	END;`,
	// Approved commits and pushes recorded for runs in Git worktrees.
	`CREATE TABLE run_commits(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id TEXT NOT NULL REFERENCES run_snapshots(run_id) ON DELETE CASCADE,
		commit_hash TEXT NOT NULL,
		parent_hash TEXT NOT NULL,
		tree_hash TEXT NOT NULL,
		branch TEXT NOT NULL,
		author_name TEXT NOT NULL,
		author_email TEXT NOT NULL,
		message TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
	) STRICT;
	CREATE INDEX idx_run_commits_run ON run_commits(run_id, id);
	CREATE TABLE run_pushes(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		run_id TEXT NOT NULL REFERENCES run_snapshots(run_id) ON DELETE CASCADE,
		commit_hash TEXT NOT NULL,
		branch TEXT NOT NULL,
		remote TEXT NOT NULL,
		remote_url TEXT NOT NULL,
		result TEXT NOT NULL CHECK(result IN ('pushed','failed','unknown')),
		failure_kind TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
	) STRICT;
	CREATE INDEX idx_run_pushes_run ON run_pushes(run_id, id);`,
}

func migrate(ctx context.Context, db *sql.DB, steps []string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var version int
	if err := tx.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > len(steps) {
		return fmt.Errorf("unsupported schema version %d", version)
	}
	for i := version; i < len(steps); i++ {
		if _, err := tx.ExecContext(ctx, steps[i]); err != nil {
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", i+1)); err != nil {
			return err
		}
	}
	return tx.Commit()
}
