package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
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
	// RevalidateWorkspace checks leases on resume and before each UI-launched attempt.
	RevalidateWorkspace func(ctx context.Context, runID, workspace string) error
	// ReviewedExecutable verifies the previewed binary for a UI launch.
	// Agent transports already hold this path. Commands must use it directly.
	ReviewedExecutable func(stepID string) (string, error)
	// CheckSurvivors must establish that no previous worker or owned process remains after reopen.
	CheckSurvivors func(context.Context, string, string) error
	// Repeatable is independent of the workflow max_attempts budget.
	Repeatable func(runID, stepID string) bool
	// ScanTimeout bounds each outcome or retry scan. Zero defaults to ten seconds.
	ScanTimeout time.Duration
	// OnLog receives redacted log entries as attempts stream output.
	OnLog func(key executor.AttemptKey, entry artifacts.LogEntry)
	// OnStarted runs after the run checkpoint is claimed and active, before step dispatch begins.
	OnStarted func(runID string)
	// LogSecrets are redacted from persisted attempt logs and live log chunks.
	LogSecrets []string
	// Ask delivers an agent's questions to the user when a step has questions: true.
	Ask    func(ctx context.Context, key executor.AttemptKey, provider string, inquiry executor.Inquiry) ([]string, error)
	mu     sync.Mutex
	active map[string]context.CancelFunc
}

// Execution is an in-memory checkpoint. Evidence follows declaration order
// and is populated only when the entire gate has been verified.
type Execution struct {
	Run
	Accepted   map[string]AcceptedOutputs
	Evidence   []artifacts.Metadata
	reused     map[string]executor.AttemptKey
	conditions map[string]storage.ConditionDecision
}

// Run stops at the first failure or approval. An ErrCleanup requires the
// caller to retain workspace ownership even after this method returns.
func (s *Scheduler) Run(ctx context.Context, runID string) (Execution, error) {
	if s.Snapshots == nil || s.Artifacts == nil {
		return Execution{}, errors.New("snapshot and artifact stores required")
	}
	claim, err := s.Snapshots.PrepareStart(ctx, runID)
	if err != nil {
		return Execution{}, err
	}
	s.mu.Lock()
	snap, err := claim()
	if err != nil {
		s.mu.Unlock()
		return Execution{}, err
	}
	ctx, done := s.register(ctx, runID)
	s.mu.Unlock()
	defer done()
	if s.OnStarted != nil {
		s.OnStarted(snap.RunID)
	}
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

// reviewedContextOnly reports that live context files must not be read.
func (s *Scheduler) reviewedContextOnly(ctx context.Context, snap storage.RunSnapshot) bool {
	return snap.Frozen.Managed || len(s.ContextFiles) > 0 && !s.Snapshots.AllowsLiveContext(ctx, snap.Version.ID)
}

func (s *Scheduler) resolver(out Execution) StepResolver {
	steps := make(map[string]Status, len(out.Steps))
	for _, step := range out.Steps {
		steps[step.StepID] = step.Status
	}
	return StepResolver{sources: out.reused, RunID: out.ID, Accepted: out.Accepted, Artifacts: s.Artifacts, ContextFiles: s.ContextFiles, AllowPath: s.AllowPath, conditions: out.conditions, steps: steps, ran: func(id string) bool { return steps[id] == Completed }}
}

var ErrReviewRequired = errors.New("fresh approval review required")

func (s *Scheduler) checkProtection(ctx context.Context, d workflow.Definition, out Execution, target string) error {
	c, err := s.Snapshots.LoadCheckpoint(ctx, out.ID)
	if err != nil {
		return err
	}
	protected := false
	for i, gate := range d.Steps {
		if gate.Disabled || gate.Type != workflow.Approval || gate.Target != target {
			continue
		}
		exempt, err := gateExemption(c, i)
		if err != nil {
			return err
		}
		if exempt {
			continue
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

func gateExemption(c storage.Checkpoint, index int) (bool, error) {
	if index < 0 || index >= len(c.Steps) {
		return false, ErrReviewRequired
	}
	step := c.Steps[index]
	if step.Status == Completed {
		return false, nil
	}
	if step.Status == Skipped && c.Conditions[step.StepID].Outcome == storage.ConditionOwnFalse {
		return true, nil
	}
	return false, ErrReviewRequired
}

// decide returns what to record when the step at index advances, or nil when
// no condition applies. A saved decision is reused. A gate is skipped for its
// target only when the target is already known to be ineligible. A target value
// that cannot be read yet, such as a later producer's output, keeps the gate.
func decide(r StepResolver, d workflow.Definition, frozen workflow.Frozen, saved map[string]storage.ConditionDecision, index int) (*storage.ConditionDecision, error) {
	step := d.Steps[index]
	if prior, ok := saved[step.ID]; ok {
		return &prior, nil
	}
	if step.Type == workflow.Approval {
		// Unreviewed live files must neither exempt a gate nor prove its target
		// ineligible: an earlier step can write them.
		r.ContextFiles = nil
	}
	var decision *storage.ConditionDecision
	if len(step.When) != 0 {
		match, results, err := r.conditionsFor(d, frozen, step.ID)
		if err != nil {
			return nil, err
		}
		decision = &storage.ConditionDecision{Outcome: storage.ConditionRun, Results: results}
		if !match {
			decision.Outcome = storage.ConditionOwnFalse
			return decision, nil
		}
	}
	if step.Type == workflow.Approval {
		if match, results, err := r.conditionsFor(d, frozen, step.Target); err == nil && !match {
			decision = &storage.ConditionDecision{Outcome: storage.ConditionTargetFalse, Results: results}
		}
	}
	return decision, nil
}

func (s *Scheduler) scanContext(ctx context.Context) (context.Context, context.CancelFunc) {
	timeout := s.ScanTimeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return context.WithTimeout(ctx, timeout)
}

func (s *Scheduler) dispatch(ctx context.Context, snap storage.RunSnapshot, out Execution, start int, prepared *workflow.ResolvedStep) (Execution, error) {
	d := snap.Version.Definition
	keepSessions := d.KeepSessions()
	reviewedOnly := s.reviewedContextOnly(ctx, snap)
	if reviewedOnly {
		prepared = nil
	}
	for i := start; i < len(d.Steps); i++ {
		step := d.Steps[i]
		record := &out.Steps[i]
		if err := ctx.Err(); err != nil {
			return out.finishPending(ctx, s.Snapshots, record, stopStatus(step, err), err)
		}
		if step.Disabled {
			if _, err := out.finishPending(ctx, s.Snapshots, record, Skipped, nil); err != nil || out.Status != Running {
				return out, err
			}
			continue
		}
		checkpoint, err := s.Snapshots.LoadCheckpoint(ctx, out.ID)
		if err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return out.finishPending(ctx, s.Snapshots, record, stopStatus(step, err), err)
		}
		out.conditions = checkpoint.Conditions
		resolver := s.resolver(out)
		if reviewedOnly {
			resolver.ContextFiles = nil
		}
		decision, err := decide(resolver, d, snap.Frozen, checkpoint.Conditions, i)
		if err != nil {
			status := Failed
			if step.Type.LoopLimit() {
				if ctx.Err() != nil {
					err = ctx.Err()
				}
				status = stopStatus(step, err)
			}
			return out.finishPending(ctx, s.Snapshots, record, status, err)
		}
		if decision != nil && decision.Outcome != storage.ConditionRun {
			writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			err := s.Snapshots.FinishConditionalPending(writeCtx, out.ID, step.ID, Skipped, checkpoint.LastSequence, *decision)
			cancel()
			if err != nil {
				return out.pendingError(record, err)
			}
			// Storage arbitrates a pending request before skipping, so the run
			// is still running or this was the last step.
			record.Status = Skipped
			continue
		}
		if step.Type.LoopLimit() {
			return out.finishPending(ctx, s.Snapshots, record, Paused, nil)
		}
		if step.Type == workflow.Approval {
			evidence, err := verifyEvidence(resolver, d, step)
			if err != nil {
				return out.finishPending(ctx, s.Snapshots, record, Failed, err)
			}
			if decision != nil {
				writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
				err := s.Snapshots.FinishConditionalPending(writeCtx, out.ID, step.ID, AwaitingApproval, checkpoint.LastSequence, *decision)
				cancel()
				if err != nil {
					return out.pendingError(record, err)
				}
				record.Status, out.Status = AwaitingApproval, AwaitingApproval
			} else if _, err := out.finishPending(ctx, s.Snapshots, record, AwaitingApproval, nil); err != nil || out.Status != AwaitingApproval {
				return out, err
			}
			out.Evidence = evidence
			return out, nil
		}
		var resolved workflow.ResolvedStep
		err = nil
		if i == start && prepared != nil {
			resolved = *prepared
		} else {
			resolved, err = resolver.Resolve(d, snap.Frozen, step.ID)
		}
		if err != nil {
			return out.finishPending(ctx, s.Snapshots, record, Failed, err)
		}
		if snap.FromStep == step.ID && snap.Feedback != "" {
			resolved.Prompt += "\nReviewer feedback:\n" + snap.Feedback
			if len(resolved.Prompt) > workflow.MaxInlineBytes {
				return out.finishPending(ctx, s.Snapshots, record, Failed, errors.New("feedback exceeds prompt limit"))
			}
		}
		key := executor.AttemptKey{RunID: snap.RunID, StepID: step.ID, AttemptID: rand.Text()}
		if err := ctx.Err(); err != nil {
			return out.finishPending(ctx, s.Snapshots, record, errorStatus(err), err)
		}
		// Policy callbacks and resolution can change the workspace. Check
		// again against the committed baseline before claiming another attempt.
		if len(record.Attempts) > 0 {
			scanCtx, done := s.scanContext(ctx)
			prior, verifyErr := s.Snapshots.LoadCheckpoint(scanCtx, out.ID)
			if verifyErr == nil {
				verifyErr = errors.Join(workspace.Verify(scanCtx, snap.Frozen.Workspace, prior.Workspace), scanCtx.Err())
			}
			done()
			if verifyErr != nil {
				if ctx.Err() != nil {
					verifyErr = ctx.Err()
				}
				return out.finishPending(ctx, s.Snapshots, record, errorStatus(verifyErr), verifyErr)
			}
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
		if snap.Frozen.UIStart {
			if s.RevalidateWorkspace == nil {
				return out.finishPending(ctx, s.Snapshots, record, Failed, workspace.ErrUnverified)
			}
			if err := s.RevalidateWorkspace(ctx, out.ID, snap.Frozen.Workspace); err != nil {
				return out.finishPending(ctx, s.Snapshots, record, errorStatus(err), err)
			}
			if s.ReviewedExecutable == nil {
				return out.finishPending(ctx, s.Snapshots, record, Failed, errors.New("missing executable review"))
			}
			path, err := s.ReviewedExecutable(step.ID)
			if err != nil || !filepath.IsAbs(path) {
				return out.finishPending(ctx, s.Snapshots, record, Failed, errors.New("reviewed executable unavailable or changed"))
			}
			if step.Type == workflow.Command {
				step.Executable = path
			}
		}
		if step.Timeout == 0 {
			step.Timeout = snap.Frozen.DefaultTimeout
		}
		var session executor.Session
		var continued *executor.AttemptKey
		var sessionLog string
		var sessionUnavailable bool
		if step.Type == workflow.Agent {
			session.Keep = keepSessions[step.ID]
			if step.Continue != "" {
				stepStatus := make(map[string]Status, len(out.Steps))
				for _, sr := range out.Steps {
					stepStatus[sr.StepID] = sr.Status
				}
				sourceStep, srcErr := d.ContinueSource(step.ID, func(id string) bool { return stepStatus[id] == Completed })
				switch {
				case srcErr != nil:
					sessionUnavailable = true
				case sourceStep == "":
					sessionLog = "Starting a new session: no previous round to continue."
				case stepStatus[sourceStep] == Skipped:
					sessionLog = "Starting a new session: step " + sourceStep + " was skipped."
				default:
					sid, srcKey, lookupErr := s.Snapshots.StepSession(context.WithoutCancel(ctx), out.ID, sourceStep)
					if lookupErr != nil {
						return out.finishPending(ctx, s.Snapshots, record, Failed, lookupErr)
					}
					if srcKey.AttemptID != "" {
						continued = &srcKey
					}
					if sid == "" {
						sessionUnavailable = true
					} else {
						session.From = sid
						sessionLog = "Continuing the session of " + sourceStep + "."
					}
				}
			}
		}
		beginCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		err = s.Snapshots.BeginAttemptWithOptions(beginCtx, key, storage.BeginAttemptOptions{
			Decision:  decision,
			Sequence:  checkpoint.LastSequence,
			Continued: continued,
		})
		stop()
		if err != nil {
			return out.pendingError(record, err)
		}
		record.Status = Running
		record.Attempts = append(record.Attempts, Attempt{ID: key.AttemptID, Status: Running})
		latest := &record.Attempts[len(record.Attempts)-1]
		var outputs []artifacts.Metadata
		var status Status
		var sessionID string
		if sessionUnavailable {
			status, err = Failed, fmt.Errorf("%w: %w", errDefiniteFailure, executor.ErrSessionUnavailable)
		} else {
			attempt := executor.Attempt{Key: key, Workspace: snap.Frozen.Workspace, Prompt: resolved.Prompt, Session: session}
			outputs, status, sessionID, err = s.execute(ctx, step, attempt, resolved.Args, sessionLog)
		}
		if err != nil {
			outputs = nil
		}
		// Persist cancellation too. A failed commit leaves the attempt unresolved
		// and any published files unreferenced, never available to the resolver.
		scanCtx, endScan := s.scanContext(context.WithoutCancel(ctx))
		fp, scanErr := workspace.Capture(scanCtx, snap.Frozen.Workspace)
		scanErr = errors.Join(scanErr, scanCtx.Err())
		endScan()
		if scanErr != nil {
			fp = workspace.Fingerprint{}
			status, err, outputs = Failed, errors.Join(err, scanErr), nil
		}
		_, outputFailure := artifacts.OutputFailure(err)
		options := storage.OutcomeOptions{Workspace: fp, Session: sessionID, Uncertain: scanErr != nil || errors.Is(err, executor.ErrCleanup) || err != nil && !errors.Is(err, errDefiniteFailure) && !outputFailure}
		// A limit pauses for Resume instead of retrying. A step that an approval
		// protects cannot be run again in place, so it stays failed.
		var limit storage.UsageLimitError
		limited := status == Failed && !options.Uncertain && errors.As(err, &limit)
		options.PauseAtLimit = limited && !protected(d, step.ID) && snap.Frozen.Test == nil
		if status == Failed && !options.Uncertain && !limited && !errors.Is(err, executor.ErrSessionUnavailable) && step.Retry != nil && countedAttempts(record.Attempts) < step.Retry.MaxAttempts &&
			ctx.Err() == nil && s.Repeatable != nil && s.Repeatable(out.ID, d.SourceID(step.ID)) && !protected(d, step.ID) {
			prior, readErr := s.Snapshots.LoadCheckpoint(ctx, out.ID)
			options.AutoRetry = readErr == nil && prior.Workspace == fp
		}
		// Even a timed-out scan must leave a durable uncertain outcome.
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		runStatus, commitErr := s.Snapshots.CommitOutcome(writeCtx, key, status, err, outputs, options)
		cancel()
		if commitErr != nil {
			return out, errors.Join(err, fmt.Errorf("commit step %s: %w", step.ID, commitErr))
		}
		if runStatus == Cancelled && status != Cancelled {
			status = Cancelled
			err = errors.Join(context.Canceled, err)
		}
		record.Status, latest.Status = status, status
		if limited && status == Failed {
			latest.UsageLimit = limit.Limit.Kind
		}
		if err != nil {
			latest.Reason = storage.AttemptReason(status, err)
			// Paused at a usage limit: the run waits for Resume.
			if runStatus == Paused {
				record.Status, out.Status = Pending, Paused
				return out, nil
			}
			if runStatus == Running && options.AutoRetry {
				record.Status = Pending
				prepared = nil
				i--
				continue
			}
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

// countedAttempts leaves out the ones a usage limit stopped: they use none of
// the configured attempts.
func countedAttempts(attempts []Attempt) (n int) {
	for _, a := range attempts {
		if a.UsageLimit == "" {
			n++
		}
	}
	return n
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

// stopStatus is the state an error before dispatch leaves a step in. A loop
// limit record has no attempt that could fail, so it can only pause.
func stopStatus(step workflow.Step, err error) Status {
	status := errorStatus(err)
	if status == Failed && step.Type.LoopLimit() {
		return Paused
	}
	return status
}

func (s *Scheduler) execute(ctx context.Context, step workflow.Step, attempt executor.Attempt, args []string, sessionLog string) (outputs []artifacts.Metadata, status Status, sessionID string, err error) {
	capture, err := s.Artifacts.Begin(attempt, step.Outputs)
	if err != nil {
		return nil, Failed, "", err
	}
	defer func() {
		if closeErr := capture.Close(); closeErr != nil {
			status = Failed
			err = errors.Join(err, executor.ErrCleanup, closeErr)
		}
	}()
	var onEntry func(artifacts.LogEntry)
	if s.OnLog != nil {
		key := attempt.Key
		cb := s.OnLog
		onEntry = func(entry artifacts.LogEntry) { cb(key, entry) }
	}
	logWriter, err := s.Artifacts.OpenLogWriter(attempt.Key, artifacts.LogWriterOptions{
		Secrets: s.LogSecrets,
		OnEntry: onEntry,
	})
	if err != nil {
		return nil, Failed, "", err
	}
	var logMu sync.Mutex
	var logErr error
	recordLogErr := func(e error) {
		if e == nil {
			return
		}
		logMu.Lock()
		if logErr == nil {
			logErr = e
		}
		logMu.Unlock()
	}
	getLogErr := func() error {
		logMu.Lock()
		defer logMu.Unlock()
		return logErr
	}
	defer func() {
		recordLogErr(logWriter.Close())
		if lerr := getLogErr(); lerr != nil {
			err = errors.Join(err, fmt.Errorf("persist attempt log: %w", lerr))
			if status == Completed {
				status = Failed
				outputs = nil
				sessionID = ""
			}
		}
	}()
	if sessionLog != "" {
		recordLogErr(logWriter.WriteEntry(string(executor.Activity), sessionLog))
	}
	if step.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, step.Timeout)
		defer cancel()
	}
	var result executor.Result
	var diagnostic redact.ProviderError
	known := true
	input := artifacts.Input{StepType: step.Type}
	switch step.Type {
	case workflow.Agent:
		if s.Adapter == nil {
			return nil, Failed, "", errors.New("missing agent configuration")
		}
		if step.Questions {
			if s.Ask == nil {
				return nil, Failed, "", fmt.Errorf("%w: agent questions are unavailable", errDefiniteFailure)
			}
			askFn := s.Ask
			agentName := step.Agent
			attempt.Ask = func(askCtx context.Context, inq executor.Inquiry) ([]string, error) {
				for _, q := range inq.Questions {
					recordLogErr(logWriter.WriteEntry(string(executor.Activity), "Question: "+redact.Text(q.Question, s.LogSecrets...)))
				}
				answers, askErr := askFn(askCtx, attempt.Key, agentName, inq)
				if askErr != nil {
					if errors.Is(askErr, executor.ErrUnanswered) {
						recordLogErr(logWriter.WriteEntry(string(executor.Activity), executor.Unanswered))
					}
					return nil, askErr
				}
				for _, ans := range answers {
					recordLogErr(logWriter.WriteEntry(string(executor.Activity), "Answer: "+redact.Text(ans, s.LogSecrets...)))
				}
				return answers, nil
			}
		}
		secrets := append([]string{attempt.Prompt, attempt.Workspace}, s.LogSecrets...)
		attempt.ProviderError = func(text string) { diagnostic = redact.Provider(text, secrets...) }
		err = executor.RunAdapter(ctx, s.Adapter(step.Agent, step.Profile), attempt, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				result = e.Result
				return
			}
			if e.Text == "" {
				return
			}
			if e.Kind == executor.PartialText {
				recordLogErr(logWriter.WriteChunk(string(e.Kind), []byte(e.Text)))
				return
			}
			recordLogErr(logWriter.WriteEntry(string(e.Kind), e.Text))
		})
		if err != nil {
			if diagnostic.Error() != "" {
				err = fmt.Errorf("%w: %w", err, diagnostic)
			}
			return nil, errorStatus(err), "", err
		}
		// A limit, missing session, or question refusal has a fixed reason of its own.
		if result.Status == executor.Failed && diagnostic.Error() == "" && result.UsageLimit.Kind == "" &&
			result.Reason != executor.SessionUnavailable && result.Reason != executor.Unanswered &&
			result.Reason != executor.UnshowableAsk && result.Reason != executor.QuestionsOff {
			diagnostic = redact.Provider(result.Reason, secrets...)
			result.Reason = "" // Never propagate the unsanitized fallback.
		}
		input.FinalResponse.Value = result.FinalResponse
	case workflow.Command:
		cmd := executor.RunCommand(ctx, attempt, executor.Command{
			Executable:        step.Executable,
			Args:              args,
			AcceptedExitCodes: step.AcceptedExitCodes,
			Secrets:           s.LogSecrets,
			OnOutput: func(stream string, chunk []byte) {
				recordLogErr(logWriter.WriteChunk(stream, chunk))
			},
			StdoutLimit: stdoutLimit(step, s.Artifacts.Limit()),
		})
		result = cmd.Terminal.Result
		known = cmd.ExitCode != nil
		if cmd.CleanupFailed {
			return nil, Failed, "", fmt.Errorf("%w: %s", executor.ErrCleanup, result.Reason)
		}
		input.Stdout = artifacts.Text{Value: cmd.Stdout.Text, Truncated: cmd.Stdout.Truncated}
	default:
		return nil, Failed, "", errors.New("unsupported execution step")
	}
	recordLogErr(logWriter.Close())
	// A limit the provider reported stays definite when the deadline passes
	// after it. A cancel still wins.
	limit := result.UsageLimit
	if err := ctx.Err(); err != nil && (limit.Kind == "" || !errors.Is(err, context.DeadlineExceeded)) {
		return nil, errorStatus(err), "", err
	}
	if limit.Kind != "" {
		err = fmt.Errorf("%w: %w", errDefiniteFailure, storage.UsageLimitError{Limit: limit})
		if diagnostic.Error() != "" {
			err = fmt.Errorf("%w: %w", err, diagnostic)
		}
		return nil, Failed, "", err
	}
	if result.Status != executor.Completed {
		if result.Status == executor.Failed {
			switch result.Reason {
			case executor.SessionUnavailable:
				return nil, Failed, "", fmt.Errorf("%w: %w", errDefiniteFailure, executor.ErrSessionUnavailable)
			case executor.Unanswered:
				return nil, Failed, "", fmt.Errorf("%w: %w", errDefiniteFailure, executor.ErrUnanswered)
			case executor.UnshowableAsk:
				return nil, Failed, "", fmt.Errorf("%w: %w", errDefiniteFailure, executor.ErrUnshowableAsk)
			case executor.QuestionsOff:
				return nil, Failed, "", fmt.Errorf("%w: %w", errDefiniteFailure, executor.ErrQuestionsOff)
			}
		}
		err = fmt.Errorf("%s: %s", result.Status, result.Reason)
		if result.Status == executor.Failed && diagnostic.Error() != "" {
			return nil, Failed, "", fmt.Errorf("%w: %w", errDefiniteFailure, diagnostic)
		}
		if result.Status == executor.Failed && known {
			err = fmt.Errorf("%w: %s", errDefiniteFailure, result.Reason)
		}
		return nil, Status(result.Status), "", err
	}
	if getLogErr() != nil {
		return nil, Failed, "", nil
	}
	outputs, err = capture.Publish(input)
	if err != nil {
		if ctx.Err() != nil {
			return nil, errorStatus(ctx.Err()), "", errors.Join(err, ctx.Err())
		}
		return nil, Failed, "", err
	}
	return outputs, Completed, result.Session, nil
}

// stdoutLimit keeps as much stdout as the artifact store accepts, only for a
// step that publishes it.
func stdoutLimit(step workflow.Step, storeLimit int64) int {
	for _, out := range step.Outputs {
		if out.Source == workflow.Stdout || out.Source == workflow.FinalLine {
			return int(storeLimit)
		}
	}
	return 0
}

func verifyEvidence(r StepResolver, d workflow.Definition, gate workflow.Step) ([]artifacts.Metadata, error) {
	var evidence []artifacts.Metadata
	for _, expr := range gate.Evidence {
		// The stored definition has already validated steps.ID.outputs.NAME.
		parts := strings.Split(strings.TrimSpace(expr), ".")
		id, err := d.Producer(gate.ID, parts[1], false, r.ran)
		if err != nil || id == "" {
			return nil, errors.New("cannot verify evidence")
		}
		name := parts[3]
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
