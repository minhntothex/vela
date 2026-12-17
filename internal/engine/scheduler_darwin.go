package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// Scheduler must not be copied after first use. The caller supplies
// configured adapters and owns the workspace for the duration of the run.
type Scheduler struct {
	Snapshots    *storage.Store
	Artifacts    *artifacts.Store
	Adapter      func(agent, profile string) executor.Adapter
	ContextFiles map[string]string
	AllowPath    func(stepID, path string) bool
	AllowSkip    func(runID, stepID string) bool
	// Revalidate must verify every enabled approval protecting targetID.
	Revalidate func(ctx context.Context, runID, targetID string) error
	// RevalidateWorkspace checks caller-owned workspace leases and project policy on resume.
	RevalidateWorkspace func(ctx context.Context, runID, workspace string) error
	mu                  sync.Mutex
	active              map[string]context.CancelFunc
}

// Execution is an in-memory checkpoint. Evidence follows declaration order
// and is populated only when the entire gate has been verified.
type Execution struct {
	Run
	Accepted map[string]AcceptedOutputs
	Evidence []artifacts.Metadata
}

// Run stops at the first failure or approval. An ErrCleanup requires the
// caller to retain workspace ownership even after this method returns.
func (s *Scheduler) Run(ctx context.Context, runID string) (Execution, error) {
	if s.Snapshots == nil || s.Artifacts == nil {
		return Execution{}, errors.New("snapshot and artifact stores required")
	}
	s.mu.Lock()
	snap, err := s.Snapshots.StartRun(ctx, runID)
	if err != nil {
		s.mu.Unlock()
		return Execution{}, err
	}
	ctx, done := s.register(ctx, runID)
	s.mu.Unlock()
	defer done()
	d := snap.Version.Definition
	out := Execution{
		Run:      Run{ID: snap.RunID, WorkflowVersionID: snap.Version.ID, Status: Running},
		Accepted: make(map[string]AcceptedOutputs),
	}
	for _, step := range d.Steps {
		out.Steps = append(out.Steps, StepRun{StepID: step.ID, Status: Pending})
	}
	return s.dispatch(ctx, snap, out, 0, nil)
}

func (s *Scheduler) resolver(out Execution) StepResolver {
	return StepResolver{RunID: out.ID, Accepted: out.Accepted, Artifacts: s.Artifacts, ContextFiles: s.ContextFiles, AllowPath: s.AllowPath}
}

var ErrReviewRequired = errors.New("fresh approval review required")

func (s *Scheduler) checkProtection(ctx context.Context, d workflow.Definition, out Execution, target string) error {
	protected := false
	for i, gate := range d.Steps {
		if gate.Disabled || gate.Type != workflow.Approval || gate.Target != target {
			continue
		}
		if out.Steps[i].Status != Completed {
			return ErrReviewRequired
		}
		protected = true
	}
	if !protected {
		return nil
	}
	if s.Revalidate == nil {
		return ErrReviewRequired
	}
	if err := s.Revalidate(ctx, out.ID, target); err != nil {
		return errors.Join(ErrReviewRequired, err)
	}
	return nil
}

func (s *Scheduler) dispatch(ctx context.Context, snap storage.RunSnapshot, out Execution, start int, prepared *workflow.ResolvedStep) (Execution, error) {
	d := snap.Version.Definition
	resolver := s.resolver(out)
	for i := start; i < len(d.Steps); i++ {
		step := d.Steps[i]
		record := &out.Steps[i]
		if err := ctx.Err(); err != nil {
			return out.finishPending(ctx, s.Snapshots, record, errorStatus(err), err)
		}
		if step.Disabled {
			if _, err := out.finishPending(ctx, s.Snapshots, record, Skipped, nil); err != nil || out.Status != Running {
				return out, err
			}
			continue
		}
		if step.Type == workflow.Approval {
			evidence, err := verifyEvidence(resolver, d, step)
			if err != nil {
				return out.finishPending(ctx, s.Snapshots, record, Failed, err)
			}
			if _, err := out.finishPending(ctx, s.Snapshots, record, AwaitingApproval, nil); err != nil || out.Status != AwaitingApproval {
				return out, err
			}
			out.Evidence = evidence
			return out, nil
		}
		var resolved workflow.ResolvedStep
		var err error
		if i == start && prepared != nil {
			resolved = *prepared
		} else {
			resolved, err = resolver.Resolve(d, snap.Frozen, step.ID)
		}
		if err != nil {
			return out.finishPending(ctx, s.Snapshots, record, Failed, err)
		}
		key := executor.AttemptKey{RunID: snap.RunID, StepID: step.ID, AttemptID: rand.Text()}
		if err := ctx.Err(); err != nil {
			return out.finishPending(ctx, s.Snapshots, record, errorStatus(err), err)
		}
		if err := s.checkProtection(ctx, d, out, step.ID); err != nil {
			// Leave the target pending. Only the decision service may approve it.
			if ctx.Err() != nil {
				return out.finishPending(ctx, s.Snapshots, record, errorStatus(ctx.Err()), ctx.Err())
			}
			return out.finishPending(ctx, s.Snapshots, record, Paused, err)
		}
		if err := ctx.Err(); err != nil {
			return out.finishPending(ctx, s.Snapshots, record, errorStatus(err), err)
		}
		beginCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		err = s.Snapshots.BeginAttempt(beginCtx, key)
		stop()
		if err != nil {
			return out.pendingError(record, err)
		}
		record.Status = Running
		record.Attempts = []Attempt{{ID: key.AttemptID, Status: Running}}
		attempt := executor.Attempt{Key: key, Workspace: snap.Frozen.Workspace, Prompt: resolved.Prompt}
		outputs, status, err := s.execute(ctx, step, attempt, resolved.Args)
		if err != nil {
			outputs = nil
		}
		// Persist cancellation too. A failed commit leaves the attempt unresolved
		// and any published files unreferenced, never available to the resolver.
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		runStatus, commitErr := s.Snapshots.CommitAttempt(writeCtx, key, status, err, outputs)
		cancel()
		if commitErr != nil {
			return out, errors.Join(err, fmt.Errorf("commit step %s: %w", step.ID, commitErr))
		}
		if runStatus == Cancelled && status != Cancelled {
			status = Cancelled
			err = errors.Join(context.Canceled, err)
		}
		record.Status, record.Attempts[0].Status = status, status
		if err != nil {
			record.Attempts[0].Reason = storage.AttemptReason(status, err)
			out.Status = status
			return out, fmt.Errorf("step %s: %w", step.ID, err)
		}
		accepted := AcceptedOutputs{AttemptID: key.AttemptID, Outputs: make(map[string]artifacts.Metadata, len(outputs))}
		for _, meta := range outputs {
			accepted.Outputs[meta.Name] = meta
		}
		out.Accepted[step.ID] = accepted
		if runStatus == Paused {
			out.Status = Paused
			return out, nil
		}
	}
	out.Status = Completed
	return out, nil
}

func (out *Execution) finishPending(ctx context.Context, store *storage.Store, record *StepRun, status Status, cause error) (Execution, error) {
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := store.FinishPending(writeCtx, out.ID, record.StepID, status); err != nil {
		stopped, stopErr := out.pendingError(record, err)
		if status == Paused || stopErr != nil {
			return stopped, errors.Join(cause, stopErr)
		}
		return stopped, nil
	}
	if status != Paused {
		record.Status = status
	}
	if status != Skipped {
		out.Status = status
	}
	if cause != nil {
		return *out, fmt.Errorf("step %s: %w", record.StepID, cause)
	}
	return *out, nil
}

func (out *Execution) pendingError(record *StepRun, err error) (Execution, error) {
	switch err {
	case storage.ErrPaused:
		out.Status = Paused
		return *out, nil
	case context.Canceled:
		out.Status, record.Status = Cancelled, Cancelled
		return *out, context.Canceled
	default:
		return *out, fmt.Errorf("commit step %s: %w", record.StepID, err)
	}
}

func errorStatus(err error) Status {
	if errors.Is(err, context.Canceled) && !errors.Is(err, executor.ErrCleanup) {
		return Cancelled
	}
	return Failed
}

func (s *Scheduler) execute(ctx context.Context, step workflow.Step, attempt executor.Attempt, args []string) (outputs []artifacts.Metadata, status Status, err error) {
	capture, err := s.Artifacts.Begin(attempt, step.Outputs)
	if err != nil {
		return nil, Failed, err
	}
	defer func() {
		if closeErr := capture.Close(); closeErr != nil {
			status = Failed
			err = errors.Join(err, closeErr)
		}
	}()
	if step.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, step.Timeout)
		defer cancel()
	}
	var result executor.Result
	var input artifacts.Input
	switch step.Type {
	case workflow.Agent:
		if s.Adapter == nil {
			return nil, Failed, errors.New("missing agent configuration")
		}
		err = executor.RunAdapter(ctx, s.Adapter(step.Agent, step.Profile), attempt, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				result = e.Result
			}
		})
		if err != nil {
			return nil, errorStatus(err), err
		}
		input.FinalResponse.Value = result.FinalResponse
	case workflow.Command:
		cmd := executor.RunCommand(ctx, attempt, executor.Command{
			Executable: step.Executable, Args: args, AcceptedExitCodes: step.AcceptedExitCodes,
		})
		result = cmd.Terminal.Result
		if cmd.CleanupFailed {
			return nil, Failed, fmt.Errorf("%w: %s", executor.ErrCleanup, result.Reason)
		}
		input.Stdout = artifacts.Text{Value: cmd.Stdout.Text, Truncated: cmd.Stdout.Truncated}
	default:
		return nil, Failed, errors.New("unsupported execution step")
	}
	if err := ctx.Err(); err != nil {
		return nil, errorStatus(err), err
	}
	if result.Status != executor.Completed {
		return nil, Status(result.Status), fmt.Errorf("%s: %s", result.Status, result.Reason)
	}
	outputs, err = capture.Publish(input)
	if err != nil {
		return nil, Failed, err
	}
	return outputs, Completed, nil
}

func verifyEvidence(r StepResolver, d workflow.Definition, gate workflow.Step) ([]artifacts.Metadata, error) {
	var evidence []artifacts.Metadata
	for _, expr := range gate.Evidence {
		// The stored definition has already validated steps.ID.outputs.NAME.
		parts := strings.Split(strings.TrimSpace(expr), ".")
		id, name := parts[1], parts[3]
		var declaration workflow.Output
		for _, producer := range d.Steps {
			if producer.ID == id {
				declaration = producer.Outputs[name]
				break
			}
		}
		if _, err := r.readOutput(workflow.OutputReference{StepID: id, Name: name, Output: declaration}); err != nil {
			return nil, fmt.Errorf("cannot verify evidence %s: %w", expr, err)
		}
		evidence = append(evidence, r.Accepted[id].Outputs[name])
	}
	return evidence, nil
}
