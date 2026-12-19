package app

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"os"
	"reflect"
	"sync"
	"syscall"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workspace"
)

// Runs accepts only a single-use reference to the preview shown in this desktop.
type Runs struct {
	m               *Management
	store           *artifacts.Store
	confirm         func(context.Context, Review, RunPreview, bool) bool
	mu              sync.Mutex
	hub             *events.Hub
	pending         *ticket
	active          map[string]*worker
	livePermissions map[string]*livePermissionEntry
	closing         bool
	wg              sync.WaitGroup
}

type ticket struct {
	token   string
	request RunRequest
	plan    *launchPlan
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

var errStart = errors.New("run unavailable, cancelled or changed; review a fresh preview")

func NewRuns(m *Management, store *artifacts.Store, confirm func(context.Context, Review, RunPreview, bool) bool) *Runs {
	return &Runs{
		m:               m,
		store:           store,
		confirm:         confirm,
		active:          make(map[string]*worker),
		livePermissions: make(map[string]*livePermissionEntry),
	}
}

func (r *Runs) PreviewRun(ctx context.Context, req RunRequest) (RunPreview, error) {
	req.Inputs = maps.Clone(req.Inputs)
	l, err := r.plan(ctx, req)
	if err != nil {
		return RunPreview{}, err
	}
	files := len(l.review.Project.ContextFiles) > 0
	for _, s := range l.review.Workflow.Definition.Steps {
		files = files || !s.Disabled && s.PromptFile != ""
	}
	// The WebView cannot turn its own trust records into a file reader.
	if r.confirm == nil || files && !r.confirm(ctx, l.review, l.preview, false) {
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
	r.pending = &ticket{token: token, request: req, plan: l, until: time.Now().Add(5 * time.Minute)}
	out := l.preview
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
	if a.key != b.key || !reflect.DeepEqual(a.preview, b.preview) || len(a.binaries) != len(b.binaries) {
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
	if r.closing || t == nil || token == "" || token != t.token || !time.Now().Before(t.until) || len(r.active) >= t.plan.settings.MaxConcurrentRuns {
		r.mu.Unlock()
		return result, errStart
	}
	r.pending = nil
	ctx, cancel := context.WithCancel(ctx)
	scheduler := &engine.Scheduler{
		Snapshots:  r.m.db,
		Artifacts:  r.store,
		LogSecrets: r.m.secrets,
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
	id := rand.Text()
	r.active[token] = &worker{id, scheduler, cancel}
	r.wg.Add(1)
	r.mu.Unlock()
	defer func() {
		cancel()
		r.mu.Lock()
		delete(r.active, token)
		r.mu.Unlock()
		r.wg.Done()
	}()
	if !r.confirm(ctx, t.plan.review, t.plan.preview, true) || ctx.Err() != nil || !time.Now().Before(t.until) {
		return result, errStart
	}
	lease, e := workspace.Acquire(t.plan.frozen.Workspace, id, t.plan.review.Workflow.Definition.Steps, nil)
	if e != nil {
		return result, workspace.ErrBusy
	}
	defer func() {
		if lease.Release(!result.CleanupUncertain) != nil {
			result.CleanupUncertain = true
		}
	}()
	l, e := r.plan(ctx, t.request)
	if e != nil || !samePlan(t.plan, l) || lease.Path() != l.frozen.Workspace || lease.Check() != nil {
		return result, errStart
	}
	r.mu.Lock()
	full := len(r.active) > l.settings.MaxConcurrentRuns
	r.mu.Unlock()
	if full || ctx.Err() != nil {
		return result, errStart
	}
	if e = r.m.db.SaveReviewedSnapshot(ctx, l.key, id, l.frozen); e != nil {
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
	scheduler.Adapter = func(agent, profile string) executor.Adapter { return l.adapters[adapterKey{agent, profile}] }
	scheduler.AllowSkip = func(_, stepID string) bool { return canSkipDefinitionStep(l.review.Workflow.Definition, l.frozen, stepID) }
	active, e := r.m.ActiveProject(ctx)
	if e != nil || active != t.request.ProjectID || lease.Check() != nil || ctx.Err() != nil {
		return result, errStart
	}
	out, runErr := scheduler.Run(ctx, id)
	result = runResultFromExecution(id, out, runErr)
	if gateErr := r.openPendingGate(ctx, id, out); gateErr != nil {
		return result, gateErr
	}
	return result, nil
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
	active := maps.Clone(r.active)
	r.mu.Unlock()
	for token := range active {
		_ = r.CancelRun(context.Background(), token)
	}
	r.wg.Wait()
}
