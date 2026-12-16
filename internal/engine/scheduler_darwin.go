package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// Scheduler executes a fresh, trusted snapshot once. The caller supplies
// configured adapters and owns the workspace for the duration of the run.
type Scheduler struct {
	Snapshots    *storage.Store
	Artifacts    *artifacts.Store
	Adapter      func(agent, profile string) executor.Adapter
	ContextFiles map[string]string
	AllowPath    func(stepID, path string) bool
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
func (s Scheduler) Run(ctx context.Context, runID string) (Execution, error) {
	if s.Snapshots == nil || s.Artifacts == nil {
		return Execution{}, errors.New("snapshot and artifact stores required")
	}
	snap, err := s.Snapshots.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return Execution{}, err
	}
	d := snap.Version.Definition
	out := Execution{
		Run:      Run{ID: snap.RunID, WorkflowVersionID: snap.Version.ID, Status: Running},
		Accepted: make(map[string]AcceptedOutputs),
	}
	resolver := StepResolver{RunID: snap.RunID, Accepted: out.Accepted, Artifacts: s.Artifacts, ContextFiles: s.ContextFiles, AllowPath: s.AllowPath}
	for _, step := range d.Steps {
		out.Steps = append(out.Steps, StepRun{StepID: step.ID, Status: Pending})
	}
	for i, step := range d.Steps {
		record := &out.Steps[i]
		if step.Disabled {
			record.Status = Skipped
			continue
		}
		if err := ctx.Err(); err != nil {
			out.Status = errorStatus(err)
			return out, err
		}
		if step.Type == workflow.Approval {
			evidence, err := verifyEvidence(resolver, d, step)
			if err != nil {
				out.Status, record.Status = Failed, Failed
				return out, fmt.Errorf("step %s: %w", step.ID, err)
			}
			out.Evidence = evidence
			out.Status, record.Status = AwaitingApproval, AwaitingApproval
			return out, nil
		}
		resolved, err := resolver.Resolve(d, snap.Frozen, step.ID)
		if err != nil {
			out.Status, record.Status = Failed, Failed
			return out, fmt.Errorf("step %s: %w", step.ID, err)
		}
		key := executor.AttemptKey{RunID: snap.RunID, StepID: step.ID, AttemptID: rand.Text()}
		record.Status = Running
		record.Attempts = []Attempt{{ID: key.AttemptID, Status: Running}}
		attempt := executor.Attempt{Key: key, Workspace: snap.Frozen.Workspace, Prompt: resolved.Prompt}
		outputs, status, err := s.execute(ctx, step, attempt, resolved.Args)
		record.Status, record.Attempts[0].Status = status, status
		if err != nil {
			record.Attempts[0].Reason = err.Error()
			out.Status = status
			return out, fmt.Errorf("step %s: %w", step.ID, err)
		}
		accepted := AcceptedOutputs{AttemptID: key.AttemptID, Outputs: make(map[string]artifacts.Metadata, len(outputs))}
		for _, meta := range outputs {
			accepted.Outputs[meta.Name] = meta
		}
		out.Accepted[step.ID] = accepted
	}
	out.Status = Completed
	return out, nil
}

func errorStatus(err error) Status {
	if errors.Is(err, context.Canceled) && !errors.Is(err, executor.ErrCleanup) {
		return Cancelled
	}
	return Failed
}

func (s Scheduler) execute(ctx context.Context, step workflow.Step, attempt executor.Attempt, args []string) (outputs []artifacts.Metadata, status Status, err error) {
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
