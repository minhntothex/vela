package app

import (
	"context"
	"crypto/rand"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// ComparisonResult is how one value of two runs compares.
type ComparisonResult string

const (
	ComparisonSame      ComparisonResult = "same"
	ComparisonDifferent ComparisonResult = "different"
	// ComparisonHidden differs only in removed secrets or past the shown part.
	ComparisonHidden  ComparisonResult = "hidden"
	ComparisonUnknown ComparisonResult = "unknown"
)

// ComparisonReason says why one side cannot be compared.
type ComparisonReason string

const (
	ReasonNeverStarted    ComparisonReason = "never_started"
	ReasonSkipped         ComparisonReason = "skipped"
	ReasonNoOutput        ComparisonReason = "no_output"
	ReasonFileUnavailable ComparisonReason = "file_unavailable"
	ReasonCannotRebuild   ComparisonReason = "cannot_rebuild"
	ReasonNotRecorded     ComparisonReason = "not_recorded"
)

// ComparisonMatch says which runs have a step, an input or an argument.
type ComparisonMatch string

const (
	MatchBoth        ComparisonMatch = "both"
	MatchOnlyEarlier ComparisonMatch = "only_earlier"
	MatchOnlyLater   ComparisonMatch = "only_later"
)

// ComparisonProfile says what a run recorded about an agent step's profile.
type ComparisonProfile string

const (
	ProfileNotRecorded ComparisonProfile = "not_recorded"
	ProfileCLIDefault  ComparisonProfile = "cli_default"
	ProfileNamed       ComparisonProfile = "named"
	ProfileRemoved     ComparisonProfile = "removed"
)

var (
	errCompareSame     = errors.New("Choose two different runs.")
	errCompareWorkflow = errors.New("Choose two runs of the same workflow.")
	errCompareStep     = errors.New("That step or attempt is not in this comparison.")
)

// Comparison is the result for one value.
type Comparison struct {
	Result        ComparisonResult `json:"result"`
	EarlierReason ComparisonReason `json:"earlierReason,omitempty"`
	LaterReason   ComparisonReason `json:"laterReason,omitempty"`
}

// ComparedItem is one compared text. Its parts are redacted and bounded.
type ComparedItem struct {
	Name       string          `json:"name,omitempty"`
	Match      ComparisonMatch `json:"match"`
	Comparison Comparison      `json:"comparison"`
	// Lines is set when both sides are known and neither is binary.
	Lines  []LineBlock `json:"lines,omitempty"`
	Coarse bool        `json:"coarse,omitempty"`
	// EarlierText and LaterText show a known side that has no Lines.
	EarlierText      string `json:"earlierText,omitempty"`
	LaterText        string `json:"laterText,omitempty"`
	EarlierTruncated bool   `json:"earlierTruncated,omitempty"`
	LaterTruncated   bool   `json:"laterTruncated,omitempty"`
	EarlierBinary    bool   `json:"earlierBinary,omitempty"`
	LaterBinary      bool   `json:"laterBinary,omitempty"`
}

// ComparisonRun is the overview of one side. Elapsed time runs from the start to
// the last event, so it includes waiting.
type ComparisonRun struct {
	RunID             string         `json:"runId"`
	ParentRunID       string         `json:"parentRunId,omitempty"`
	WorkflowName      string         `json:"workflowName"`
	WorkflowVersionID string         `json:"workflowVersionId"`
	Status            storage.Status `json:"status"`
	StartedAt         string         `json:"startedAt"`
	ElapsedMS         *int64         `json:"elapsedMs,omitempty"`
}

// ComparisonAttempt is one attempt that a side can show.
type ComparisonAttempt struct {
	ID         string         `json:"id"`
	Number     int            `json:"number"`
	Status     storage.Status `json:"status"`
	DurationMS *int64         `json:"durationMs,omitempty"`
}

// ComparisonAgent is what the run that produced a step recorded for it. An empty
// Model or Effort of a recorded step is the CLI default.
type ComparisonAgent struct {
	Agent       string            `json:"agent"`
	Profile     ComparisonProfile `json:"profile"`
	ProfileName string            `json:"profileName,omitempty"`
	Model       string            `json:"model,omitempty"`
	Effort      string            `json:"effort,omitempty"`
}

// ComparisonStepSide is a matched step in one run.
type ComparisonStepSide struct {
	StepID     string         `json:"stepId"`
	Status     storage.Status `json:"status"`
	SkipReason string         `json:"skipReason,omitempty"`
	Reused     bool           `json:"reused"`
	// ReusedFromRunID names the run that a reused result came from. Its
	// attempts are not repeated here.
	ReusedFromRunID string              `json:"reusedFromRunId,omitempty"`
	Attempts        []ComparisonAttempt `json:"attempts"`
	Agent           *ComparisonAgent    `json:"agent,omitempty"`
}

// ComparisonStep is one row. Profile, Model and Effort are set for an agent step
// that both runs have.
type ComparisonStep struct {
	SourceID string              `json:"sourceId,omitempty"`
	Loop     string              `json:"loop,omitempty"`
	Round    int                 `json:"round,omitempty"`
	Limit    bool                `json:"limit,omitempty"`
	Kind     string              `json:"kind"`
	Match    ComparisonMatch     `json:"match"`
	Earlier  *ComparisonStepSide `json:"earlier,omitempty"`
	Later    *ComparisonStepSide `json:"later,omitempty"`
	Profile  *Comparison         `json:"profile,omitempty"`
	Model    *Comparison         `json:"model,omitempty"`
	Effort   *Comparison         `json:"effort,omitempty"`
}

// RunComparison is the overview and the matched steps of two runs, without file
// content. Earlier is the run that started first.
type RunComparison struct {
	Earlier     ComparisonRun    `json:"earlier"`
	Later       ComparisonRun    `json:"later"`
	SameVersion bool             `json:"sameVersion"`
	Inputs      []ComparedItem   `json:"inputs"`
	Steps       []ComparisonStep `json:"steps"`
	// Reordered reports that the matched steps run in another order.
	Reordered bool `json:"reordered,omitempty"`
}

// CompareStepRequest names a row of RunComparison. A step ID is empty for the
// side that lacks the step, and an attempt ID is empty for the last attempt.
type CompareStepRequest struct {
	EarlierRunID     string `json:"earlierRunId"`
	LaterRunID       string `json:"laterRunId"`
	EarlierStepID    string `json:"earlierStepId"`
	LaterStepID      string `json:"laterStepId"`
	EarlierAttemptID string `json:"earlierAttemptId"`
	LaterAttemptID   string `json:"laterAttemptId"`
}

// StepComparison is the content of one row for the chosen attempts.
type StepComparison struct {
	EarlierRunID     string         `json:"earlierRunId"`
	LaterRunID       string         `json:"laterRunId"`
	Step             ComparisonStep `json:"step"`
	EarlierAttemptID string         `json:"earlierAttemptId,omitempty"`
	LaterAttemptID   string         `json:"laterAttemptId,omitempty"`
	Prompt           *ComparedItem  `json:"prompt,omitempty"`
	Executable       *ComparedItem  `json:"executable,omitempty"`
	Args             []ComparedItem `json:"args"`
	Outputs          []ComparedItem `json:"outputs"`
}

type comparedRun struct {
	snap   storage.RunSnapshot
	detail storage.RunDetail
}

// comparison reads two runs, and the runs that their reused results came from.
type comparison struct {
	e              *Executions
	ctx            context.Context
	runs           map[string]*comparedRun
	profiles       map[string]string
	earlier, later *comparedRun
	swapped        bool // The caller named the later run first.
}

// CompareRuns matches the steps of two runs of one workflow. It only reads.
func (e *Executions) CompareRuns(ctx context.Context, earlierRunID, laterRunID string) (RunComparison, error) {
	c, err := e.compare(ctx, earlierRunID, laterRunID)
	if err != nil {
		return RunComparison{}, err
	}
	pairs, reordered := matchSteps(c.earlier.detail.Steps, c.later.detail.Steps)
	out := RunComparison{
		Earlier:     e.comparisonRun(c.earlier.detail),
		Later:       e.comparisonRun(c.later.detail),
		SameVersion: c.earlier.detail.WorkflowVersionID == c.later.detail.WorkflowVersionID,
		Inputs:      e.compareInputs(c.earlier.snap.Frozen.Inputs, c.later.snap.Frozen.Inputs),
		Steps:       make([]ComparisonStep, 0, len(pairs)),
		Reordered:   reordered,
	}
	for _, pair := range pairs {
		row, err := c.row(pair)
		if err != nil {
			return RunComparison{}, err
		}
		out.Steps = append(out.Steps, row)
	}
	return out, nil
}

// CompareStep compares the prompt, the command and the outputs of one row.
func (e *Executions) CompareStep(ctx context.Context, req CompareStepRequest) (StepComparison, error) {
	c, err := e.compare(ctx, req.EarlierRunID, req.LaterRunID)
	if err != nil {
		return StepComparison{}, err
	}
	if c.swapped {
		req.EarlierStepID, req.LaterStepID = req.LaterStepID, req.EarlierStepID
		req.EarlierAttemptID, req.LaterAttemptID = req.LaterAttemptID, req.EarlierAttemptID
	}
	shownID := func(step *storage.StepDetail) string {
		if step == nil {
			return ""
		}
		return e.redact(step.StepID)
	}
	pairs, _ := matchSteps(c.earlier.detail.Steps, c.later.detail.Steps)
	i := slices.IndexFunc(pairs, func(p stepPair) bool {
		return shownID(p.earlier) == strings.TrimSpace(req.EarlierStepID) && shownID(p.later) == strings.TrimSpace(req.LaterStepID)
	})
	if i < 0 {
		return StepComparison{}, errCompareStep
	}
	row, err := c.row(pairs[i])
	if err != nil {
		return StepComparison{}, err
	}
	out := StepComparison{
		EarlierRunID: c.earlier.detail.RunID, LaterRunID: c.later.detail.RunID,
		Step: row, Args: []ComparedItem{}, Outputs: []ComparedItem{},
	}
	a, err := c.side(c.earlier, pairs[i].earlier, strings.TrimSpace(req.EarlierAttemptID))
	if err != nil {
		return StepComparison{}, err
	}
	b, err := c.side(c.later, pairs[i].later, strings.TrimSpace(req.LaterAttemptID))
	if err != nil {
		return StepComparison{}, err
	}
	out.EarlierAttemptID, out.LaterAttemptID = a.attemptID, b.attemptID

	switch workflow.StepType(row.Kind) {
	case workflow.Agent:
		item := e.compareValues("", e.promptValue(a), e.promptValue(b))
		out.Prompt = &item
	case workflow.Command:
		exeA, argsA := e.commandValues(a)
		exeB, argsB := e.commandValues(b)
		item := e.compareValues("", exeA, exeB)
		out.Executable = &item
		for j := range max(len(argsA), len(argsB)) {
			var x, y comparedValue
			if j < len(argsA) {
				x = argsA[j]
			}
			if j < len(argsB) {
				y = argsB[j]
			}
			out.Args = append(out.Args, e.compareValues("", x, y))
		}
	}
	names := map[string]bool{}
	for _, side := range []comparedStep{a, b} {
		if side.def != nil {
			for name := range side.def.Outputs {
				names[name] = true
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		out.Outputs = append(out.Outputs, e.compareValues(e.redact(name), e.outputValue(a, name), e.outputValue(b, name)))
	}
	return out, nil
}

// compare loads both runs and puts the one that started first on the left.
func (e *Executions) compare(ctx context.Context, earlierRunID, laterRunID string) (*comparison, error) {
	earlierRunID, laterRunID = strings.TrimSpace(earlierRunID), strings.TrimSpace(laterRunID)
	if earlierRunID == "" || laterRunID == "" {
		return nil, errInvalid
	}
	if earlierRunID == laterRunID {
		return nil, errCompareSame
	}
	c := &comparison{e: e, ctx: ctx, runs: map[string]*comparedRun{}, profiles: map[string]string{}}
	var err error
	if c.earlier, err = c.load(earlierRunID); err != nil {
		return nil, err
	}
	if c.later, err = c.load(laterRunID); err != nil {
		return nil, err
	}
	if c.earlier.snap.Frozen.Test != nil || c.later.snap.Frozen.Test != nil {
		return nil, errCompareTest
	}
	if c.earlier.detail.WorkflowID != c.later.detail.WorkflowID {
		return nil, errCompareWorkflow
	}
	// Timestamps share one fixed layout, so they order as text.
	if c.later.detail.StartedAt < c.earlier.detail.StartedAt {
		c.earlier, c.later, c.swapped = c.later, c.earlier, true
	}
	profiles, err := e.m.db.Profiles(ctx)
	if err != nil {
		return nil, mapSafeError(err, errStore)
	}
	for _, profile := range profiles {
		c.profiles[profile.ID] = profile.Name
	}
	return c, nil
}

func (c *comparison) load(runID string) (*comparedRun, error) {
	if run := c.runs[runID]; run != nil {
		return run, nil
	}
	snap, err := c.e.m.db.LoadRunSnapshot(c.ctx, runID)
	if err != nil {
		return nil, mapSafeError(err, errStore)
	}
	detail, err := c.e.m.db.LoadRunDetail(c.ctx, runID)
	if err != nil {
		return nil, mapSafeError(err, errStore)
	}
	run := &comparedRun{snap: snap, detail: detail}
	c.runs[runID] = run
	return run, nil
}

// producer is the run that executed a step. A reused result belongs to another
// run, whose feedback and agent record can differ from this one's.
func (c *comparison) producer(run *comparedRun, step *storage.StepDetail) (*comparedRun, error) {
	if step.ReusedFrom == nil {
		return run, nil
	}
	return c.load(step.ReusedFrom.RunID)
}

func (e *Executions) comparisonRun(detail storage.RunDetail) ComparisonRun {
	return ComparisonRun{
		RunID:             detail.RunID,
		ParentRunID:       detail.ParentRunID,
		WorkflowName:      e.redact(detail.WorkflowName),
		WorkflowVersionID: detail.WorkflowVersionID,
		Status:            detail.Status,
		StartedAt:         detail.StartedAt,
		ElapsedMS:         elapsedMS(detail.StartedAt, detail.UpdatedAt),
	}
}

func elapsedMS(from, to string) *int64 {
	start, err := time.Parse(time.RFC3339Nano, from)
	if err != nil {
		return nil
	}
	end, err := time.Parse(time.RFC3339Nano, to)
	if err != nil {
		return nil
	}
	ms := end.Sub(start).Milliseconds()
	return &ms
}

func (e *Executions) compareInputs(earlier, later workflow.NonsecretInputs) []ComparedItem {
	names := map[string]bool{}
	for name := range earlier {
		names[name] = true
	}
	for name := range later {
		names[name] = true
	}
	value := func(inputs workflow.NonsecretInputs, name string) comparedValue {
		raw, present := inputs[name]
		shown := e.shownValue(raw, defaultArtifactPreviewMaxBytes)
		shown.present = present
		return shown
	}
	out := []ComparedItem{}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		out = append(out, e.compareValues(e.redact(name), value(earlier, name), value(later, name)))
	}
	return out
}

type stepPair struct{ earlier, later *storage.StepDetail }

type stepKey struct {
	loop, source string
	round        int
	kind         string
}

func keyOf(step storage.StepDetail) stepKey {
	return stepKey{loop: step.Loop, source: step.SourceID, round: step.Round, kind: step.Kind}
}

// matchSteps lists the steps in the order of the earlier run. A step that only
// the later run has follows the step it follows there.
func matchSteps(earlier, later []storage.StepDetail) (pairs []stepPair, reordered bool) {
	index := make(map[stepKey]int, len(later))
	for j, step := range later {
		index[keyOf(step)] = j
	}
	matched := make([]bool, len(later))
	last := -1
	for i := range earlier {
		pair := stepPair{earlier: &earlier[i]}
		if j, ok := index[keyOf(earlier[i])]; ok {
			pair.later, matched[j] = &later[j], true
			reordered = reordered || j < last
			last = j
		}
		pairs = append(pairs, pair)
	}
	at := 0 // Where the next later-only step goes.
	for j := range later {
		if matched[j] {
			at = slices.IndexFunc(pairs, func(p stepPair) bool { return p.later == &later[j] }) + 1
			continue
		}
		pairs = slices.Insert(pairs, at, stepPair{later: &later[j]})
		at++
	}
	return pairs, reordered
}

func (c *comparison) row(pair stepPair) (ComparisonStep, error) {
	step, match := pair.earlier, MatchBoth
	switch {
	case pair.earlier == nil:
		step, match = pair.later, MatchOnlyLater
	case pair.later == nil:
		match = MatchOnlyEarlier
	}
	row := ComparisonStep{
		Loop: c.e.redact(step.Loop), Round: step.Round, Limit: step.Limit,
		SourceID: c.e.redact(step.SourceID), Kind: step.Kind, Match: match,
	}
	var err error
	var rawA, rawB agentValues
	if pair.earlier != nil {
		if row.Earlier, rawA, err = c.stepSide(c.earlier, pair.earlier); err != nil {
			return ComparisonStep{}, err
		}
	}
	if pair.later != nil {
		if row.Later, rawB, err = c.stepSide(c.later, pair.later); err != nil {
			return ComparisonStep{}, err
		}
	}
	if match == MatchBoth && row.Earlier.Agent != nil {
		row.Profile = c.e.compareSetting(rawA.profile, rawB.profile)
		row.Model = c.e.compareSetting(rawA.model, rawB.model)
		row.Effort = c.e.compareSetting(rawA.effort, rawB.effort)
	}
	return row, nil
}

type agentValues struct{ profile, model, effort comparedValue }

func (c *comparison) stepSide(run *comparedRun, step *storage.StepDetail) (*ComparisonStepSide, agentValues, error) {
	side := &ComparisonStepSide{
		StepID: c.e.redact(step.StepID), Status: step.Status, SkipReason: step.SkipReason,
		Attempts: []ComparisonAttempt{},
	}
	if step.ReusedFrom != nil {
		side.Reused, side.ReusedFromRunID = true, step.ReusedFrom.RunID
	}
	for _, attempt := range step.Attempts {
		side.Attempts = append(side.Attempts, ComparisonAttempt{
			ID: attempt.ID, Number: attempt.Number, Status: attempt.Status,
			DurationMS: elapsedMS(attempt.StartedAt, attempt.FinishedAt),
		})
	}
	var raw agentValues
	if workflow.StepType(step.Kind) != workflow.Agent {
		return side, raw, nil
	}
	producer, err := c.producer(run, step)
	if err != nil {
		return nil, raw, err
	}
	var agent string
	if def := stepDefinition(producer, step.StepID); def != nil {
		agent = def.Agent
	}
	side.Agent = &ComparisonAgent{Agent: agent, Profile: ProfileNotRecorded}
	record, recorded := producer.snap.Frozen.Agents[step.SourceID]
	if !recorded {
		missing := comparedValue{present: true, reason: ReasonNotRecorded}
		return side, agentValues{profile: missing, model: missing, effort: missing}, nil
	}
	side.Agent.Agent = record.Agent
	side.Agent.Profile = ProfileCLIDefault
	if record.Profile != "" {
		if name, ok := c.profiles[record.Profile]; ok {
			side.Agent.Profile, side.Agent.ProfileName = ProfileNamed, c.e.redact(name)
		} else {
			side.Agent.Profile = ProfileRemoved
		}
	}
	side.Agent.Model, side.Agent.Effort = c.e.redact(record.Model), c.e.redact(record.Effort)
	value := func(raw, shown string) comparedValue {
		return comparedValue{present: true, raw: raw, shown: shown}
	}
	// The CLI default of one agent is not that of another.
	profile := record.Agent + "\x00" + record.Profile
	return side, agentValues{
		profile: value(profile, c.e.redact(profile)),
		model:   value(record.Model, side.Agent.Model),
		effort:  value(record.Effort, side.Agent.Effort),
	}, nil
}

func (e *Executions) compareSetting(a, b comparedValue) *Comparison {
	result := e.compareValues("", a, b).Comparison
	return &result
}

func stepDefinition(run *comparedRun, stepID string) *workflow.Step {
	steps := run.snap.Version.Definition.Steps
	if i := slices.IndexFunc(steps, func(s workflow.Step) bool { return s.ID == stepID }); i >= 0 {
		return &steps[i]
	}
	return nil
}

// comparedStep is one side of the row whose content is compared.
type comparedStep struct {
	step      *storage.StepDetail // Nil when this run lacks the step.
	def       *workflow.Step
	producer  *comparedRun
	attemptID string
	artifacts []storage.ArtifactSummary
	reason    ComparisonReason // Why the step has no content at all.
}

func (c *comparison) side(run *comparedRun, step *storage.StepDetail, attemptID string) (comparedStep, error) {
	if step == nil {
		if attemptID != "" {
			return comparedStep{}, errCompareStep
		}
		return comparedStep{}, nil
	}
	producer, err := c.producer(run, step)
	if err != nil {
		return comparedStep{}, err
	}
	side := comparedStep{step: step, producer: producer, def: stepDefinition(producer, step.StepID)}
	switch {
	case step.ReusedFrom != nil:
		side.attemptID, side.artifacts = step.ReusedFrom.AttemptID, step.Artifacts
		if attemptID != "" && attemptID != side.attemptID {
			return comparedStep{}, errCompareStep
		}
	case attemptID != "":
		i := slices.IndexFunc(step.Attempts, func(a storage.AttemptDetail) bool { return a.ID == attemptID })
		if i < 0 {
			return comparedStep{}, errCompareStep
		}
		side.attemptID, side.artifacts = attemptID, step.Attempts[i].Artifacts
	case len(step.Attempts) > 0:
		last := step.Attempts[len(step.Attempts)-1]
		side.attemptID, side.artifacts = last.ID, last.Artifacts
	}
	// A failed step that was then skipped by hand keeps attempts to compare.
	if side.attemptID == "" {
		side.reason = ReasonNeverStarted
		if step.Status == storage.Skipped {
			side.reason = ReasonSkipped
		}
	}
	return side, nil
}

// comparedValue is one side of a comparison. raw decides equality and never
// leaves the backend.
type comparedValue struct {
	present   bool
	reason    ComparisonReason
	raw       string
	shown     string // Redacted, then cut.
	truncated bool
	binary    bool
}

// shownValue bounds the redacted text of raw to limit bytes. It redacts the
// whole text first, so that a secret across the cut cannot leak.
func (e *Executions) shownValue(raw string, limit int) comparedValue {
	shown, truncated := truncateUTF8(e.redact(raw), limit)
	return comparedValue{present: true, raw: raw, shown: shown, truncated: truncated}
}

func (e *Executions) compareValues(name string, a, b comparedValue) ComparedItem {
	item := ComparedItem{
		Name: name, Match: MatchBoth,
		Comparison:       Comparison{Result: ComparisonDifferent, EarlierReason: a.reason, LaterReason: b.reason},
		EarlierTruncated: a.truncated, LaterTruncated: b.truncated,
		EarlierBinary: a.binary, LaterBinary: b.binary,
	}
	switch {
	case !a.present:
		item.Match = MatchOnlyLater
	case !b.present:
		item.Match = MatchOnlyEarlier
	}
	switch {
	case a.reason != "" || b.reason != "":
		item.Comparison.Result = ComparisonUnknown
	case item.Match != MatchBoth:
	case a.binary == b.binary && a.raw == b.raw:
		item.Comparison.Result = ComparisonSame
	case !a.binary && !b.binary && a.shown == b.shown:
		item.Comparison.Result = ComparisonHidden
	}
	if item.Comparison.Result != ComparisonUnknown && !a.binary && !b.binary {
		item.Lines, item.Coarse = diffLines(a.shown, b.shown)
		return item
	}
	// A value with a reason or binary content has nothing to show.
	item.EarlierText, item.LaterText = a.shown, b.shown
	return item
}

// promptValue rebuilds the prompt as the run sent it, except that each output
// path, which differs in every run, is written as a label.
func (e *Executions) promptValue(side comparedStep) comparedValue {
	if side.step == nil {
		return comparedValue{}
	}
	if side.reason != "" {
		return comparedValue{present: true, reason: side.reason}
	}
	resolved, reason := e.rebuild(side)
	if reason != "" {
		return comparedValue{present: true, reason: reason}
	}
	prompt := resolved.Prompt
	snap := side.producer.snap
	// The scheduler appends feedback after resolving the prompt.
	if snap.FromStep == side.step.StepID && snap.Feedback != "" {
		prompt += "\nReviewer feedback:\n" + snap.Feedback
		if len(prompt) > workflow.MaxInlineBytes {
			return comparedValue{present: true, reason: ReasonCannotRebuild}
		}
	}
	return e.shownValue(prompt, defaultArtifactPreviewMaxBytes)
}

// commandValues returns the executable and each argument. Each argument has its
// own bound, so that one run's long argument cannot move the cut of another.
func (e *Executions) commandValues(side comparedStep) (comparedValue, []comparedValue) {
	if side.step == nil || side.def == nil {
		return comparedValue{}, nil
	}
	executable := comparedValue{present: true, reason: side.reason}
	args := make([]comparedValue, len(side.def.Args))
	reason := side.reason
	var resolved workflow.ResolvedStep
	if reason == "" {
		executable = e.shownValue(side.def.Executable, defaultArtifactPreviewMaxBytes)
		resolved, reason = e.rebuild(side)
	}
	for i := range args {
		if reason != "" {
			args[i] = comparedValue{present: true, reason: reason}
			continue
		}
		args[i] = e.shownValue(resolved.Args[i], defaultArtifactPreviewMaxBytes)
	}
	return executable, args
}

// rebuild resolves a step's templates with complete output text. It has no
// placeholders: a missing part is a reason.
func (e *Executions) rebuild(side comparedStep) (workflow.ResolvedStep, ComparisonReason) {
	var reason ComparisonReason
	var labels []string // Pairs of a stand-in path and its label.
	resolved, err := e.resolveRecorded(side.producer.snap, side.producer.detail, side.step.StepID, func(ref workflow.OutputReference, o recordedOutput) (string, error) {
		switch {
		case o.gap == gapUnavailable:
			reason = ReasonFileUnavailable
		case o.gap != gapNone:
			reason = ReasonCannotRebuild
		case ref.Path:
			// The resolver accepts only an absolute path, and output text may
			// hold the real one.
			stand := "/" + rand.Text()
			labels = append(labels, stand, "[path of "+o.name+"]")
			return stand, nil
		default:
			return string(o.data), nil
		}
		return "", errors.New("unavailable output")
	})
	if reason == "" && err != nil {
		reason = ReasonCannotRebuild
	}
	if reason != "" {
		return workflow.ResolvedStep{}, reason
	}
	replace := strings.NewReplacer(labels...)
	resolved.Prompt = replace.Replace(resolved.Prompt)
	for i := range resolved.Args {
		resolved.Args[i] = replace.Replace(resolved.Args[i])
	}
	return resolved, ""
}

// outputValue reads an output of the chosen attempt. The store verifies size and
// SHA-256, so equal text means equal files.
func (e *Executions) outputValue(side comparedStep, name string) comparedValue {
	if side.step == nil {
		return comparedValue{}
	}
	missing := func(reason ComparisonReason) comparedValue { return comparedValue{present: true, reason: reason} }
	if side.reason != "" {
		return missing(side.reason)
	}
	i := slices.IndexFunc(side.artifacts, func(a storage.ArtifactSummary) bool { return a.Name == name })
	if i < 0 {
		return missing(ReasonNoOutput)
	}
	meta, err := artifactMetaFromSummary(side.artifacts[i])
	if err != nil {
		return missing(ReasonFileUnavailable)
	}
	data, err := e.store.Read(meta)
	if err != nil {
		return missing(ReasonFileUnavailable)
	}
	if binaryContent(data) {
		return comparedValue{present: true, raw: string(data), binary: true}
	}
	return e.shownValue(string(data), defaultArtifactPreviewMaxBytes)
}
