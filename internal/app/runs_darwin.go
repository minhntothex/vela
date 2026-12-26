package app

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/minhntothex/vela/internal/adapters/agy"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/gitrepo"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
	"github.com/minhntothex/vela/internal/workspace"
)

// Runs accepts only a single-use reference to the preview shown in this desktop.
type Runs struct {
	m                  *Management
	store              *artifacts.Store
	confirm            func(context.Context, Review, RunPreview, bool) bool
	mu                 sync.Mutex
	hub                *events.Hub
	pending            *ticket
	active             map[string]*worker
	livePermissions    map[string]*livePermissionEntry
	liveQuestions      map[string]*liveQuestionEntry
	gateErrors         map[string]error
	confirmed          map[string]*launchPlan
	autoResume         map[string]*autoResumePlan
	autoResumeSettling map[string]bool
	autoResumeInFlight map[string]bool
	clock              func() time.Time
	onAutoResumeChange func(runID string)
	onAutoResumeDrop   func(runID string, sequence int64, reason string)
	worktreesDir       string
	agyDir             string
	agySweepMu         sync.Mutex
	agySweepDone       chan struct{}
	confirmWorktree    func(context.Context, WorktreeConfirm) bool
	confirmPublish     func(context.Context, PublishConfirm) bool
	openFolder         func(path string) error
	removing           map[string]context.CancelFunc
	changeReview       *storedChangeReview
	closing            bool
	wg                 sync.WaitGroup
}

// ConfirmAction identifies the desktop action requesting native confirmation.
type ConfirmAction struct {
	Kind        string
	StepID      string
	DisplayStep string
}

type confirmActionKey struct{}
type confirmTooLongKey struct{}

var errLimitReached = errors.New("Loop limit reached. Continue with the last result or cancel the run.")
var errNotAtLimit = errors.New("The loop is not waiting at its limit. Refresh the run.")
var errConfirmationTooLong = errors.New("The run has too much to show in one confirmation. Shorten arguments or split the workflow.")

// ConfirmationTooLong records a native confirmation size refusal.
func ConfirmationTooLong(ctx context.Context) {
	if rejected, ok := ctx.Value(confirmTooLongKey{}).(*bool); ok {
		*rejected = true
	}
}

func confirmationContext(ctx context.Context) (context.Context, *bool) {
	rejected := new(bool)
	return context.WithValue(ctx, confirmTooLongKey{}, rejected), rejected
}

// WithConfirmAction attaches the confirmation action to a confirmation context.
func WithConfirmAction(ctx context.Context, action ConfirmAction) context.Context {
	return context.WithValue(ctx, confirmActionKey{}, action)
}

// ConfirmActionFromContext extracts the confirmation action if present.
func ConfirmActionFromContext(ctx context.Context) ConfirmAction {
	if ctx == nil {
		return ConfirmAction{}
	}
	action, _ := ctx.Value(confirmActionKey{}).(ConfirmAction)
	return action
}

// ConfirmDialogCopy returns the native confirmation title and primary button
// label for the requested action.
func ConfirmDialogCopy(action ConfirmAction, start bool) (title, button string) {
	if !start {
		return "Show reviewed files?", "Show preview"
	}
	stepID := strings.TrimSpace(action.StepID)
	if !validName(stepID) {
		stepID = ""
	} else if action.DisplayStep != "" {
		stepID = action.DisplayStep
	}
	switch action.Kind {
	case "approve":
		return "Approve and continue workflow?", "Approve and continue"
	case "rerun":
		if stepID != "" {
			return "Rerun from step " + stepID + "?", "Rerun"
		}
		return "Rerun this workflow?", "Rerun"
	case "retry":
		if stepID != "" {
			return "Retry step " + stepID + "?", "Retry"
		}
		return "Retry this step?", "Retry"
	case "resume":
		return "Resume this workflow?", "Resume"
	case "continue_limit":
		return "Continue with the last result?", "Continue"
	case "run_again":
		return "Run this workflow again?", "Run again"
	case "test":
		if stepID != "" {
			return "Test step " + stepID + "?", "Test"
		}
		return "Test this step?", "Test"
	default:
		return "Start this workflow?", "Start"
	}
}

type safeError struct {
	cause   error
	message string
}

func (e safeError) Error() string { return e.message }
func (e safeError) Unwrap() error { return e.cause }

var (
	errStart       = errors.New("run unavailable, cancelled or changed; review a fresh preview")
	errDeclined    = errors.New("confirmation was cancelled")
	errConcurrency = errors.New("maximum concurrent runs reached; wait for an active run to finish")
)

func mapSafeError(err, fallback error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, workflow.ErrExpansionMismatch):
		return safeError{cause: err, message: "The stored loop rounds do not match. Start a fresh run."}
	case errors.As(err, new(engine.LimitReachedError)):
		return safeError{cause: err, message: errLimitReached.Error()}
	case errors.Is(err, workspace.ErrChanged):
		return safeError{cause: workspace.ErrChanged, message: "Workspace files or Git state changed since the checkpoint. Review the changes or start a fresh run."}
	case errors.Is(err, workspace.ErrBusy):
		return safeError{cause: workspace.ErrBusy, message: "Workspace is busy with another active run."}
	case errors.Is(err, workspace.ErrUnverified):
		return safeError{cause: workspace.ErrUnverified, message: "Workspace state could not be verified. Check the folder and Git repository."}
	case errors.Is(err, engine.ErrUnknownOutcome):
		return safeError{cause: engine.ErrUnknownOutcome, message: "Previous attempt outcome is uncertain. Inspect workspace state before continuing."}
	case errors.Is(err, ErrProjectRemoved):
		return safeError{cause: ErrProjectRemoved, message: ErrProjectRemoved.Error()}
	case errors.Is(err, ErrReviewRequired):
		return safeError{cause: ErrReviewRequired, message: "Workflow review is required before continuing."}
	case errors.Is(err, engine.ErrReviewRequired):
		return safeError{cause: engine.ErrReviewRequired, message: "Approval review is required before continuing."}
	case errors.Is(err, errDeclined):
		return safeError{cause: errors.Join(errStart, errDeclined), message: "Confirmation was cancelled."}
	case errors.Is(err, errConcurrency):
		return safeError{cause: errConcurrency, message: "Maximum concurrent runs reached. Wait for an active run to finish."}
	case errors.Is(err, errControlStale), errors.Is(err, storage.ErrStale):
		return safeError{cause: errControlStale, message: "Execution state changed; refresh before repeating this action."}
	case errors.Is(err, errStart):
		return errStart
	case errors.Is(err, errInvalid):
		return errInvalid
	case errors.Is(err, errStore):
		return errStore
	case errors.Is(err, errPolicy):
		return errPolicy
	case errors.Is(err, errProfileChanged):
		return safeError{cause: errProfileChanged, message: errProfileChanged.Error()}
	case errors.Is(err, errProfileRemoved):
		return safeError{cause: errProfileRemoved, message: errProfileRemoved.Error()}
	case errors.Is(err, errKeptChoice):
		return safeError{cause: errKeptChoice, message: errKeptChoice.Error()}
	case errors.Is(err, errSlashPrompt):
		return safeError{cause: errSlashPrompt, message: errSlashPrompt.Error()}
	case errors.Is(err, errAGYSlashPrompt):
		return safeError{cause: errAGYSlashPrompt, message: errAGYSlashPrompt.Error()}
	case errors.Is(err, errAGYWorkspace):
		return safeError{cause: errAGYWorkspace, message: errAGYWorkspace.Error()}
	case errors.Is(err, errAGYPrivateDir):
		return safeError{cause: errAGYPrivateDir, message: errAGYPrivateDir.Error()}
	case errors.As(err, new(worktreeError)):
		return err
	case errors.Is(err, errPreview):
		return errPreview
	default:
		return fallback
	}
}

func (r *Runs) recordGateError(runID string, err error) {
	if r == nil || runID == "" || err == nil {
		return
	}
	r.mu.Lock()
	if r.gateErrors == nil {
		r.gateErrors = make(map[string]error)
	}
	r.gateErrors[runID] = err
	r.mu.Unlock()
}

// LastGateError returns the last approval-gate opening failure observed for runID.
// Deliberately not a bound method.
func LastGateError(r *Runs, runID string) error {
	if r == nil || runID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gateErrors[runID]
}

type ticket struct {
	token   string
	runID   string
	request RunRequest
	plan    *launchPlan
	lacks   *WorktreePreview
	until   time.Time
}
type worker struct {
	id        string
	scheduler *engine.Scheduler
	cancel    context.CancelFunc
}

type RunResult struct {
	ID               string `json:"id"`
	Status           string `json:"status"`
	Step             string `json:"step"`
	CleanupUncertain bool   `json:"cleanupUncertain"`
}

func NewRuns(m *Management, store *artifacts.Store, confirm func(context.Context, Review, RunPreview, bool) bool) *Runs {
	return &Runs{
		m:                  m,
		store:              store,
		confirm:            confirm,
		active:             make(map[string]*worker),
		livePermissions:    make(map[string]*livePermissionEntry),
		liveQuestions:      make(map[string]*liveQuestionEntry),
		gateErrors:         make(map[string]error),
		confirmed:          make(map[string]*launchPlan),
		autoResume:         make(map[string]*autoResumePlan),
		autoResumeSettling: make(map[string]bool),
		autoResumeInFlight: make(map[string]bool),
		removing:           make(map[string]context.CancelFunc),
	}
}

// AttachAGYDir sets the directory where Vela creates per-attempt Antigravity
// private folders. Deliberately not a bound Wails method.
func AttachAGYDir(r *Runs, dir string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.agyDir = dir
	r.mu.Unlock()
}

// ensureAGYDir creates the private base directory (0700) on first start of an
// AGY step and refuses symlinks or non-directories. It returns the resolved
// absolute path because the AGY adapter compares canonical paths.
func (r *Runs) ensureAGYDir() (string, error) {
	r.mu.Lock()
	dir := r.agyDir
	r.mu.Unlock()
	if dir == "" {
		return "", errAGYPrivateDir
	}
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", errAGYPrivateDir
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", errAGYPrivateDir
	}
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", errAGYPrivateDir
	}
	return resolved, nil
}

func (l *launchPlan) hasAGY() bool {
	for _, a := range l.adapters {
		if _, ok := a.(agy.Adapter); ok {
			return true
		}
	}
	return false
}

func (l *launchPlan) setAGYPrivateDir(dir string) {
	for id, a := range l.adapters {
		if ag, ok := a.(agy.Adapter); ok {
			ag.PrivateDir = dir
			l.adapters[id] = ag
		}
	}
}

func (r *Runs) PreviewRun(ctx context.Context, req RunRequest) (RunPreview, error) {
	// The ticket keeps what was previewed, whatever the caller does later.
	req.Inputs, req.ModelChoices = maps.Clone(req.Inputs), maps.Clone(req.ModelChoices)
	if req.Test != nil {
		req.Test = &StepTestRequest{StepID: req.Test.StepID, Samples: maps.Clone(req.Test.Samples)}
	}
	runID := rand.Text()
	req.runID = runID
	l, err := r.plan(ctx, req)
	if err != nil {
		return RunPreview{}, err
	}
	lacks, err := fillWorktreeLacks(ctx, l.repo, l.preview.Worktree)
	if err != nil {
		return RunPreview{}, err
	}
	shown := l.preview
	shown.Worktree = lacks
	files := len(l.review.Project.ContextFiles) > 0
	for _, s := range l.review.Workflow.Definition.Steps {
		files = files || !s.Disabled && s.PromptFile != ""
	}
	// The WebView cannot turn its own trust records into a file reader.
	confirmCtx, tooLong := confirmationContext(ctx)
	if r.confirm == nil || files && !r.confirm(confirmCtx, l.review, shown, false) {
		if *tooLong {
			return RunPreview{}, errConfirmationTooLong
		}
		return RunPreview{}, errStart
	}
	if files {
		checked, err := r.plan(ctx, req)
		if err != nil || !samePlan(l, checked) {
			return RunPreview{}, ErrReviewRequired
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing || ctx.Err() != nil {
		return RunPreview{}, errStart
	}
	token := rand.Text()
	r.pending = &ticket{token: token, runID: runID, request: req, plan: l, lacks: lacks, until: time.Now().Add(5 * time.Minute)}
	out := shown
	out.Token = token
	return out, nil
}

func sameBinary(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() &&
		a.ModTime().Equal(b.ModTime()) && a.Sys().(*syscall.Stat_t).Ctimespec == b.Sys().(*syscall.Stat_t).Ctimespec
}

func (l *launchPlan) reviewedExecutable(stepID string) (string, error) {
	for _, row := range l.preview.Steps {
		if row.ID == stepID {
			current, err := os.Stat(row.Executable)
			if err == nil && sameBinary(l.binaries[row.Executable], current) {
				return row.Executable, nil
			}
			break
		}
	}
	return "", errPolicy
}

func samePlan(a, b *launchPlan) bool {
	if a.key != b.key || !reflect.DeepEqual(a.preview, b.preview) || len(a.binaries) != len(b.binaries) ||
		!reflect.DeepEqual(a.frozen.Agents, b.frozen.Agents) || a.frozen.AutoResumeMax != b.frozen.AutoResumeMax ||
		a.frozen.Workspace != b.frozen.Workspace || !reflect.DeepEqual(a.frozen.Worktree, b.frozen.Worktree) ||
		!reflect.DeepEqual(a.frozen.Test, b.frozen.Test) || !reflect.DeepEqual(a.frozen.Inputs, b.frozen.Inputs) {
		return false
	}
	for path, info := range a.binaries {
		if !sameBinary(info, b.binaries[path]) {
			return false
		}
	}
	return true
}

func (r *Runs) StartRun(ctx context.Context, token string) (result RunResult, err error) {
	r.mu.Lock()
	t := r.pending
	if r.closing || t == nil || token == "" || token != t.token || !time.Now().Before(t.until) {
		r.mu.Unlock()
		return result, errStart
	}
	if len(r.active) >= t.plan.settings.MaxConcurrentRuns {
		r.mu.Unlock()
		return result, mapSafeError(errConcurrency, errStart)
	}
	r.pending = nil
	preCtx, preCancel := context.WithCancel(ctx)
	runCtx, runCancel := context.WithCancel(context.Background())
	cancelAll := func() {
		preCancel()
		runCancel()
	}
	scheduler := &engine.Scheduler{
		Snapshots:  r.m.db,
		Artifacts:  r.store,
		LogSecrets: r.m.secrets,
		Ask:        r.askQuestion,
	}
	if r.hub != nil {
		hub := r.hub
		scheduler.OnLog = func(key executor.AttemptKey, entry artifacts.LogEntry) {
			hub.PublishLog(events.LogChunk{
				RunID:     key.RunID,
				StepID:    key.StepID,
				AttemptID: key.AttemptID,
				Seq:       entry.Seq,
				Timestamp: entry.Timestamp,
				Stream:    entry.Stream,
				Text:      entry.Text,
				Offset:    entry.Offset,
				EndOffset: entry.EndOffset,
				Truncated: entry.Truncated,
			})
		}
	}
	id := t.runID
	if id == "" {
		id = rand.Text()
	}
	r.active[token] = &worker{id, scheduler, cancelAll}
	r.wg.Add(1)
	r.mu.Unlock()

	launched := false
	var lease *workspace.Lease
	var createdWT *gitrepo.Worktree
	defer func() {
		preCancel()
		if launched {
			return
		}
		runCancel()
		if lease != nil {
			_ = lease.Release(true)
		}
		r.undoWorktreeIfUnstarted(id, createdWT)
		r.mu.Lock()
		delete(r.active, token)
		r.mu.Unlock()
		r.wg.Done()
	}()

	survivors, err := r.survivorRuns(preCtx, t.plan.frozen.Workspace, "")
	if err != nil {
		return result, mapSafeError(err, errStart)
	}
	shown := t.plan.preview
	if t.lacks != nil {
		shown.Worktree = t.lacks
	}
	if len(survivors) > 0 {
		addWarning(&shown, survivorWarning)
	}
	action := ConfirmAction{Kind: "start"}
	if t.plan.preview.Test != nil {
		action = ConfirmAction{Kind: "test", StepID: t.plan.preview.Test.Step}
	}
	confirmCtx, tooLong := confirmationContext(WithConfirmAction(preCtx, action))
	if r.confirm == nil || !r.confirm(confirmCtx, t.plan.review, shown, true) {
		if *tooLong {
			return result, errConfirmationTooLong
		}
		if preCtx.Err() != nil {
			return result, errStart
		}
		return result, mapSafeError(errDeclined, errStart)
	}
	if preCtx.Err() != nil || !time.Now().Before(t.until) {
		return result, errStart
	}
	var e error
	var l *launchPlan
	if t.plan.frozen.Worktree != nil {
		l, e = r.plan(preCtx, t.request)
		if e != nil {
			return result, mapSafeError(e, errStart)
		}
		if !samePlan(t.plan, l) {
			return result, errStart
		}
		r.mu.Lock()
		full := len(r.active) > l.settings.MaxConcurrentRuns || r.closing
		r.mu.Unlock()
		if full {
			return result, mapSafeError(errConcurrency, errStart)
		}
		if preCtx.Err() != nil {
			return result, errStart
		}
		wt, wtErr := r.createWorktree(preCtx, l)
		if wtErr != nil {
			return result, mapSafeError(wtErr, errStart)
		}
		createdWT = &wt
		lease, e = workspace.Acquire(l.frozen.Workspace, id, l.definition.Steps, nil)
		if e != nil {
			return result, mapSafeError(e, errStart)
		}
		if lease.Path() != l.frozen.Workspace {
			return result, errStart
		}
	} else {
		lease, e = workspace.Acquire(t.plan.frozen.Workspace, id, t.plan.definition.Steps, nil)
		if e != nil {
			return result, mapSafeError(e, errStart)
		}
		l, e = r.plan(preCtx, t.request)
		if e != nil {
			return result, mapSafeError(e, errStart)
		}
		if !samePlan(t.plan, l) || lease.Path() != l.frozen.Workspace {
			return result, errStart
		}
	}
	if lease.Check() != nil {
		return result, mapSafeError(workspace.ErrUnverified, errStart)
	}
	if err := r.acknowledgeSurvivors(preCtx, l.frozen.Workspace, "", survivors); err != nil {
		return result, mapSafeError(err, errStart)
	}
	r.mu.Lock()
	full := len(r.active) > l.settings.MaxConcurrentRuns || r.closing
	r.mu.Unlock()
	if full {
		return result, mapSafeError(errConcurrency, errStart)
	}
	if preCtx.Err() != nil {
		return result, errStart
	}
	if l.hasAGY() {
		if err := r.waitAGYSweep(preCtx); err != nil {
			return result, errStart
		}
		agyDir, err := r.ensureAGYDir()
		if err != nil {
			return result, mapSafeError(err, errStart)
		}
		l.setAGYPrivateDir(agyDir)
	}
	if e = r.m.db.SaveReviewedSnapshot(preCtx, l.key, id, l.frozen); e != nil {
		return result, errStart
	}
	scheduler.Revalidate = engine.Decisions{Store: r.m.db, Artifacts: r.store}.Revalidate
	scheduler.RevalidateWorkspace = func(_ context.Context, runID, path string) error {
		if runID != id || path != lease.Path() {
			return workspace.ErrUnverified
		}
		return lease.Check()
	}
	scheduler.ReviewedExecutable = l.reviewedExecutable
	scheduler.Adapter = func(_, _ string) executor.Adapter { return l.adapters }
	scheduler.AllowSkip = func(_, stepID string) bool {
		return canSkipDefinitionStep(l.definition, l.frozen, stepID)
	}
	if _, e = r.m.project(preCtx, t.request.ProjectID); e != nil {
		return result, mapSafeError(e, errStart)
	}
	if lease.Check() != nil || preCtx.Err() != nil {
		return result, errStart
	}

	var startOnce sync.Once
	started := make(chan struct{})
	signalStarted := func() {
		startOnce.Do(func() { close(started) })
	}
	scheduler.OnStarted = func(string) {
		if l.frozen.AutoResumeMax > 0 {
			r.setConfirmedPlan(id, l)
		}
		signalStarted()
	}
	earlyErr := make(chan error, 1)
	workerDone := make(chan struct{})

	launched = true
	heldLease := lease
	go func() {
		cleanupUncertain := false
		defer func() {
			runCancel()
			if heldLease.Release(!cleanupUncertain) != nil {
				cleanupUncertain = true
			}
			r.undoWorktreeIfUnstarted(id, createdWT)
			r.mu.Lock()
			delete(r.active, token)
			r.autoResumeSettling[id] = true
			r.mu.Unlock()
			r.afterWorkerEnd(id)
			close(workerDone)
			r.wg.Done()
		}()

		out, runErr := scheduler.Run(runCtx, id)
		cleanupUncertain = errors.Is(runErr, executor.ErrCleanup)
		if runErr == nil || out.ID != "" {
			if gateErr := r.openPendingGate(runCtx, id, out); gateErr != nil {
				r.recordGateError(id, gateErr)
				runErr = errors.Join(runErr, gateErr)
			}
		}
		select {
		case <-started:
		default:
			if runErr != nil {
				earlyErr <- runErr
			} else {
				signalStarted()
			}
		}
	}()

	select {
	case <-started:
		return RunResult{ID: id, Status: string(storage.Running)}, nil
	case err := <-earlyErr:
		<-workerDone
		return RunResult{}, mapSafeError(err, errStart)
	}
}

func (r *Runs) CancelRun(ctx context.Context, token string) error {
	r.mu.Lock()
	if r.pending != nil && r.pending.token == token {
		r.pending = nil
		r.mu.Unlock()
		return nil
	}
	w := r.active[token]
	r.mu.Unlock()
	if w == nil {
		return errStart
	}
	// Once claimed, the scheduler records cancellation before signalling.
	// A pre-claim cancellation instead prevents the initial transaction.
	if err := w.scheduler.Cancel(ctx, w.id); err != nil {
		w.cancel()
	}
	return nil
}

// ShutdownRuns is deliberately not a bound method.
func ShutdownRuns(r *Runs) {
	r.mu.Lock()
	r.closing = true
	r.pending = nil
	r.changeReview = nil
	clear(r.confirmed)
	clear(r.autoResume)
	active := maps.Clone(r.active)
	removing := maps.Clone(r.removing)
	r.mu.Unlock()
	for token := range active {
		_ = r.CancelRun(context.Background(), token)
	}
	for _, cancel := range removing {
		cancel()
	}
	r.wg.Wait()
}
