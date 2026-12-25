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

// dropLimitColumns undoes the newest migration, for tests that rewind the schema.
const dropLimitColumns = `ALTER TABLE step_attempts DROP COLUMN limit_kind;
	ALTER TABLE step_attempts DROP COLUMN limit_resets_ms;
	ALTER TABLE step_attempts DROP COLUMN limit_changed_workspace;`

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
	requireOK(t, s.db.QueryRowContext(ctx, `SELECT reason||'|'||limit_kind||'|'||limit_resets_ms||'|'||limit_changed_workspace
		FROM step_attempts WHERE run_id='r' AND attempt_id='a'`).Scan(&got))
	if got != "kept||0|0" {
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
