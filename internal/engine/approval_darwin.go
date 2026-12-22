package engine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

// Decisions uses committed run state. The caller retains the workspace lease
// through review, revalidation and protected dispatch.
type Decisions struct {
	Store     *storage.Store
	Artifacts *artifacts.Store
}

func (d Decisions) OpenGate(ctx context.Context, runID, stepID string, expires time.Time) (storage.Gate, error) {
	scope, seq, err := d.pending(ctx, runID, stepID)
	if err != nil {
		return storage.Gate{}, err
	}
	return d.Store.CreateGate(ctx, scope, seq, expires)
}

// DecideGate expects the request shown to the reviewer, including its unique
// ID. Never substitute a new request for a stale response. Feedback is nonsecret.
func (d Decisions) DecideGate(ctx context.Context, request storage.Gate, choice, feedback string) error {
	if request.Decision != "pending" || request.ExpiresMS <= time.Now().UnixMilli() {
		return storage.ErrStale
	}
	scope, seq, err := d.pending(ctx, request.Scope.RunID, request.Scope.StepID)
	if err != nil {
		return err
	}
	if !sameScope(scope, request.Scope) {
		return storage.ErrStale
	}
	request.Scope = scope
	return d.Store.RecordGateDecision(ctx, request, seq, choice, feedback)
}

func sameScope(a, b storage.GateScope) bool {
	return a.RunID == b.RunID && a.VersionID == b.VersionID && a.StepID == b.StepID &&
		a.Action == b.Action && a.Target == b.Target && a.SnapshotSHA256 == b.SnapshotSHA256 &&
		a.Workspace == b.Workspace && slices.Equal(a.Evidence, b.Evidence)
}

func (d Decisions) pending(ctx context.Context, runID, stepID string) (storage.GateScope, int64, error) {
	snap, c, err := d.current(ctx, runID, stepID, AwaitingApproval, AwaitingApproval)
	if err != nil {
		return storage.GateScope{}, 0, err
	}
	scope, err := d.scope(ctx, snap, c, c.NextStep)
	return scope, c.LastSequence, err
}

func (d Decisions) current(ctx context.Context, runID, stepID string, run, step Status) (storage.RunSnapshot, storage.Checkpoint, error) {
	snap, err := d.Store.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return storage.RunSnapshot{}, storage.Checkpoint{}, err
	}
	c, err := d.Store.LoadCheckpoint(ctx, runID)
	if err != nil {
		return storage.RunSnapshot{}, storage.Checkpoint{}, err
	}
	steps := snap.Version.Definition.Steps
	if c.WorkflowVersionID != snap.Version.ID || c.Status != run || c.NextStep < 0 || c.NextStep >= len(steps) ||
		len(c.Steps) != len(steps) || steps[c.NextStep].ID != stepID || c.Steps[c.NextStep].StepID != stepID ||
		c.Steps[c.NextStep].Status != step {
		return storage.RunSnapshot{}, storage.Checkpoint{}, storage.ErrStale
	}
	return snap, c, nil
}

func (d Decisions) scope(ctx context.Context, snap storage.RunSnapshot, c storage.Checkpoint, index int) (storage.GateScope, error) {
	def := snap.Version.Definition
	gate := def.Steps[index]
	if gate.Type != workflow.Approval || gate.ID != c.Steps[index].StepID || d.Artifacts == nil {
		return storage.GateScope{}, storage.ErrStale
	}
	accepted := make(map[string]AcceptedOutputs)
	for _, step := range c.Steps[:index] {
		if step.Status != Completed || len(step.Attempts) == 0 {
			continue
		}
		last := step.Attempts[len(step.Attempts)-1]
		if last.Status == Completed {
			accepted[step.StepID] = AcceptedOutputs{AttemptID: last.ID, Outputs: make(map[string]artifacts.Metadata)}
		}
	}
	for id, key := range c.Reused {
		accepted[id] = AcceptedOutputs{AttemptID: key.AttemptID, Outputs: make(map[string]artifacts.Metadata)}
	}
	for _, m := range c.Artifacts {
		if a, ok := accepted[m.Key.StepID]; ok && a.AttemptID == m.Key.AttemptID {
			a.Outputs[m.Name] = m
		}
	}
	steps := make(map[string]Status, len(c.Steps))
	for _, step := range c.Steps {
		steps[step.StepID] = step.Status
	}
	resolver := StepResolver{RunID: c.ID, Artifacts: d.Artifacts, Accepted: accepted, sources: c.Reused, ran: func(id string) bool { return steps[id] == Completed }}
	evidence, err := verifyEvidence(resolver, def, gate)
	if err != nil {
		return storage.GateScope{}, storage.ErrStale
	}
	fp, err := workspace.Capture(ctx, snap.Frozen.Workspace)
	if err != nil {
		return storage.GateScope{}, err
	}
	// Bind the actual frozen definition and inputs, even if a target keeps
	// its ID but the underlying snapshot is replaced.
	data, err := json.Marshal(snap)
	if err != nil {
		return storage.GateScope{}, err
	}
	return storage.GateScope{RunID: c.ID, StepID: gate.ID, Target: gate.Target, Action: gate.Action,
		VersionID: snap.Version.ID, SnapshotSHA256: sha256.Sum256(data), Evidence: evidence, Workspace: fp}, nil
}

// Revalidate must succeed immediately before BeginAttempt for a protected
// target. Check every gate for that target. This does not dispatch or consume
// an attempt. BeginAttempt still arbitrates cancellation and duplicate starts.
func (d Decisions) Revalidate(ctx context.Context, runID, targetID string) error {
	snap, c, err := d.current(ctx, runID, targetID, Running, Pending)
	if err != nil {
		return err
	}
	var earliest int64
	found := false
	for i, step := range snap.Version.Definition.Steps[:c.NextStep] {
		if step.Disabled || step.Type != workflow.Approval || step.Target != targetID {
			continue
		}
		found = true
		exempt, err := gateExemption(c, i)
		if err != nil {
			return storage.ErrStale
		}
		if exempt {
			continue
		}
		g, err := d.Store.LatestGate(ctx, runID, step.ID)
		if err != nil {
			return err
		}
		if c.Steps[i].Status != Completed || g.Decision != storage.Approved {
			return storage.ErrStale
		}
		fresh, err := d.scope(ctx, snap, c, i)
		if err != nil {
			return err
		}
		if !sameScope(fresh, g.Scope) || g.ExpiresMS <= 0 {
			return storage.ErrStale
		}
		if earliest == 0 || g.ExpiresMS < earliest {
			earliest = g.ExpiresMS
		}
	}
	if !found {
		return storage.ErrStale
	}
	if earliest == 0 {
		return nil
	}
	return d.Store.CheckProtectedTarget(ctx, runID, targetID, c.LastSequence, earliest)
}
