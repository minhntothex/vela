package storage

import (
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/workspace"
)

// dropLimitColumns undoes the newest migrations, for tests that rewind the schema.
const dropLimitColumns = `DROP TRIGGER close_attempt_questions;
	DROP TRIGGER close_run_questions;
	DROP TRIGGER close_requested_questions;
	DROP TABLE agent_questions;
	DROP TABLE run_pushes;
	DROP TABLE run_commits;
	ALTER TABLE step_attempts DROP COLUMN session_id;
	ALTER TABLE step_attempts DROP COLUMN continued_run_id;
	ALTER TABLE step_attempts DROP COLUMN continued_step_id;
	ALTER TABLE step_attempts DROP COLUMN continued_attempt_id;
	ALTER TABLE projects DROP COLUMN identity_id;
	DROP TABLE commit_identities;
	ALTER TABLE step_attempts DROP COLUMN limit_kind;
	ALTER TABLE step_attempts DROP COLUMN limit_resets_ms;
	ALTER TABLE step_attempts DROP COLUMN limit_changed_workspace;
	ALTER TABLE workflow_runs DROP COLUMN auto_resumes;`

func TestUsageLimitUpgradeKeepsAttempts(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "before.db")
	db, err := sql.Open("sqlite", path)
	requireOK(t, err)
	requireOK(t, migrate(ctx, db, migrations[:12]))
	_, err = db.Exec(`INSERT INTO workflow_versions(id,workflow_id,definition_yaml) VALUES('v','w',x'00');
		INSERT INTO run_snapshots(run_id,workflow_version_id,frozen_json) VALUES('r','v',x'7b7d');
		INSERT INTO workflow_runs(run_id,status) VALUES('r','failed');
		INSERT INTO step_runs(run_id,step_id,position,kind,disabled,outputs,status) VALUES('r','s',0,'agent',0,x'7b7d','failed');
		INSERT INTO step_attempts(run_id,step_id,attempt_id,status,reason) VALUES('r','s','a','failed','kept')`)
	requireOK(t, err)
	requireOK(t, db.Close())

	s := openTestStore(t, path)
	var got string
	requireOK(t, s.db.QueryRowContext(ctx, `SELECT a.reason||'|'||a.limit_kind||'|'||a.limit_resets_ms||'|'||a.limit_changed_workspace||'|'||r.auto_resumes
		FROM step_attempts a JOIN workflow_runs r USING(run_id) WHERE a.run_id='r' AND a.attempt_id='a'`).Scan(&got))
	if got != "kept||0|0|0" {
		t.Fatalf("upgraded attempt = %q", got)
	}
}

func TestUsageLimitOutcome(t *testing.T) {
	resets := time.Unix(1798207200, 0)
	for _, tc := range []struct {
		name            string
		message         string
		resets          time.Time
		changed, cancel bool
	}{
		{name: "message and time", message: "limit reached until later", resets: resets},
		{name: "no message, unknown time, changed", changed: true},
		{name: "after a cancel request", resets: resets, cancel: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s, _, key, _ := runFixture(t)
			_, err := s.StartRun(ctx, "run")
			requireOK(t, err)
			requireOK(t, s.BeginAttempt(ctx, key))
			before, err := s.LoadCheckpoint(ctx, "run")
			requireOK(t, err)
			after := before.Workspace
			if tc.changed {
				after = workspace.Fingerprint{1}
			}
			if tc.cancel {
				requireOK(t, s.RequestControl(ctx, "run", CancelRequested, true))
			}
			var cause error = UsageLimitError{executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: tc.resets}}
			if tc.message != "" {
				cause = fmt.Errorf("%w: %w", cause, redact.Provider(tc.message))
			}
			options := OutcomeOptions{Workspace: after, PauseAtLimit: true}
			want, reason := Paused, "Usage limit reached"
			if tc.message != "" {
				reason = "Agent: " + tc.message
			}
			if tc.cancel {
				want, reason = Cancelled, "cancelled"
			}
			got, err := s.CommitOutcome(ctx, key, Failed, cause, nil, options)
			requireOK(t, err)
			if got != want {
				t.Fatalf("run status = %s, want %s", got, want)
			}
			c, err := s.LoadCheckpoint(ctx, "run")
			requireOK(t, err)
			detail, err := s.LoadRunDetail(ctx, "run")
			requireOK(t, err)
			step := c.Steps[0]
			if tc.cancel {
				if step.Status != Cancelled || step.Attempts[0].UsageLimit != "" || detail.UsageLimit != nil {
					t.Fatalf("cancelled limit: %+v %+v", step, detail.UsageLimit)
				}
				return
			}
			attempt := Attempt{ID: "a", Status: Failed, Reason: reason, UsageLimit: executor.LimitUsage}
			if c.Status != Paused || c.Uncertain || c.NextStep != 0 || step.Status != Pending || step.Attempts[0] != attempt {
				t.Fatalf("checkpoint: %+v", c)
			}
			limit := UsageLimit{StepID: "produce", Kind: executor.LimitUsage, ChangedWorkspace: tc.changed}
			if !tc.resets.IsZero() {
				limit.ResetsMS = tc.resets.UnixMilli()
			}
			if detail.UsageLimit == nil || *detail.UsageLimit != limit {
				t.Fatalf("detail limit = %+v, want %+v", detail.UsageLimit, limit)
			}

			// An exact redelivery changes nothing, a different outcome is refused.
			// The redelivery carries no outputs, like the first one.
			again, err := s.CommitOutcome(ctx, key, Failed, cause, nil, options)
			requireOK(t, err)
			if again != Paused {
				t.Fatalf("redelivered = %s", again)
			}
			if _, err := s.CommitOutcome(ctx, key, Failed, errors.New("other"), nil, options); !errors.Is(err, ErrStale) {
				t.Fatalf("conflicting redelivery: %v", err)
			}
			repeated, err := s.LoadCheckpoint(ctx, "run")
			requireOK(t, err)
			if repeated.LastSequence != c.LastSequence {
				t.Fatal("redelivery added events")
			}
		})
	}
}

func TestUseAutoResume(t *testing.T) {
	ctx := t.Context()
	s, _, key, _ := runFixture(t)
	_, err := s.StartRun(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.BeginAttempt(ctx, key))
	cause := UsageLimitError{executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: time.Unix(1798207200, 0)}}
	got, err := s.CommitOutcome(ctx, key, Failed, cause, nil, OutcomeOptions{PauseAtLimit: true})
	requireOK(t, err)
	if got != Paused {
		t.Fatalf("status = %s", got)
	}
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if c.AutoResumes != 0 {
		t.Fatalf("initial auto_resumes = %d", c.AutoResumes)
	}
	if err := s.UseAutoResume(ctx, "run", c.LastSequence-1, 3); !errors.Is(err, ErrStale) {
		t.Fatalf("stale sequence err = %v", err)
	}
	for want := 1; want <= 3; want++ {
		requireOK(t, s.UseAutoResume(ctx, "run", c.LastSequence, 3))
		c, err = s.LoadCheckpoint(ctx, "run")
		requireOK(t, err)
		if c.AutoResumes != want {
			t.Fatalf("auto_resumes = %d, want %d", c.AutoResumes, want)
		}
	}
	if err := s.UseAutoResume(ctx, "run", c.LastSequence, 3); !errors.Is(err, ErrStale) {
		t.Fatalf("over max err = %v", err)
	}
	requireOK(t, s.ResumeRun(ctx, "run", c.LastSequence))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	if err := s.UseAutoResume(ctx, "run", c.LastSequence, 5); !errors.Is(err, ErrStale) {
		t.Fatalf("running status err = %v", err)
	}
}
