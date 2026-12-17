package engine

import (
	"context"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
)

func TestRuntimePermissionSubstitution(t *testing.T) {
	ctx := t.Context()
	s, _, _ := setupRun(t, feature(t))
	db := s.Snapshots
	_, err := db.StartRun(ctx, "run")
	check(t, err)
	key := executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "a"}
	check(t, db.BeginAttempt(ctx, key))
	live, disconnect := context.WithCancel(ctx)
	defer disconnect()
	first := NewRuntimePermissions(live, db, key, "claude")
	until := time.Now().Add(time.Hour)
	p, err := first.Open("p", until)
	check(t, err)
	q, err := first.Open("q", until)
	check(t, err)
	disconnect()
	second := NewRuntimePermissions(ctx, db, key, "claude")
	token, err := second.Open("token", until)
	check(t, err)
	copy := token
	copy.Permission = p.Permission
	if err := second.Answer(copy, true); err != storage.ErrStale {
		t.Errorf("substituted answer: %v", err)
	}
	copy.Permission = q.Permission
	if err := second.Close(copy); err != storage.ErrStale {
		t.Errorf("substituted withdrawal: %v", err)
	}
	for _, original := range []PermissionRequest{p, q, token} {
		pending, err := db.PermissionPending(ctx, original.Permission)
		check(t, err)
		if !pending {
			t.Error("substitution modified a request")
		}
	}
	check(t, second.Answer(token, false))
}

func TestRuntimePermissionScope(t *testing.T) {
	ctx := t.Context()
	s, _, _ := setupRun(t, feature(t))
	db := s.Snapshots
	_, err := db.StartRun(ctx, "run")
	check(t, err)
	key := executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "a"}
	live, cancel := context.WithCancel(ctx)
	defer cancel()
	r := NewRuntimePermissions(live, db, key, "claude")
	until := time.Now().Add(time.Hour)
	if _, err := r.Open("0", until); err == nil {
		t.Fatal("request before dispatch")
	}
	check(t, db.BeginAttempt(ctx, key))
	bad := key
	bad.AttemptID = "stale"
	if _, err := db.OpenPermission(ctx, bad, "claude", "0", until); err == nil {
		t.Fatal("inactive attempt")
	}
	if _, err := db.OpenPermission(ctx, key, "codex", "0", until); err == nil {
		t.Fatal("wrong provider")
	}
	if _, err := r.Open("late", time.Now().Add(-time.Hour)); err == nil {
		t.Fatal("expired request")
	}
	p, err := r.Open("0", until)
	check(t, err)
	if _, err := r.Open("0", until); err == nil {
		t.Fatal("duplicate request")
	}
	other := NewRuntimePermissions(ctx, db, key, "claude")
	if other.Answer(p, true) == nil {
		t.Fatal("another session answered")
	}
	for _, mutate := range []func(*PermissionRequest){
		func(v *PermissionRequest) { v.Key.RunID = "another" },
		func(v *PermissionRequest) { v.Key.StepID = "another" },
		func(v *PermissionRequest) { v.Key.AttemptID = "another" },
		func(v *PermissionRequest) { v.Provider = "codex" },
		func(v *PermissionRequest) { v.RequestID = "other" },
		func(v *PermissionRequest) { v.ID = "other" },
		func(v *PermissionRequest) { v.ExpiresMS++ },
	} {
		wrong := p
		mutate(&wrong)
		if r.Answer(wrong, true) == nil {
			t.Fatal("mismatched response")
		}
	}
	check(t, r.Answer(p, false))
	if r.Answer(p, true) == nil {
		t.Fatal("decision replay")
	}
	next, err := r.Open("next", until)
	check(t, err)
	check(t, r.Answer(next, true))
	cp, err := db.LoadCheckpoint(ctx, "run")
	check(t, err)
	if cp.Status != Running || cp.NextStep != 0 || cp.Steps[0].Status != Running {
		t.Fatal("permission advanced workflow")
	}
	withdrawn, err := r.Open("withdrawn", until)
	check(t, err)
	check(t, r.Close(withdrawn))
	if r.Answer(withdrawn, true) == nil {
		t.Fatal("answered withdrawn request")
	}
	last, err := r.Open("last", until)
	check(t, err)
	cancel()
	if r.Answer(last, true) == nil {
		t.Fatal("answered on disconnected session")
	}
	check(t, db.FinishAttempt(ctx, key, storage.Cancelled, context.Canceled, nil))
	if db.AnswerPermission(ctx, last.Permission, true) == nil {
		t.Fatal("cancelled attempt accepted response")
	}
}
