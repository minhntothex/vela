package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode"

	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

const maxCopySamplesBytes = 4 << 20

var (
	errStepTestRefusal  = errors.New("This is a test of one step. Test it again from the workflow page.")
	errCompareTest      = errors.New("A test of one step cannot be compared.")
	errSampleCredential = errors.New("Remove credentials from the samples.")
	errSampleUTF8       = errors.New("Samples must be UTF-8 text without NUL characters.")
	errTestAutoResume   = errors.New("Automatic resume is not available for a step test.")
)

// StepTestRequest asks PreviewRun/StartRun to run a single-step test.
type StepTestRequest struct {
	StepID  string            `json:"stepId"`
	Samples map[string]string `json:"samples"`
}

// TestPreview carries the single-step test notices shown in preview and confirmation.
type TestPreview struct {
	Step             string          `json:"step"`
	Conditions       []ConditionTest `json:"conditions,omitempty"`
	Loop             string          `json:"loop,omitempty"`
	EarlierApprovals []string        `json:"earlierApprovals,omitempty"`
	StartsNewSession bool            `json:"startsNewSession,omitempty"`
}

type DescribeStepTestRequest struct {
	ProjectID  string `json:"projectId"`
	WorkflowID string `json:"workflowId"`
	VersionID  string `json:"versionId"`
	Digest     string `json:"digest"`
	StepID     string `json:"stepId"`
}

type StepTestInput struct {
	Name     string `json:"name"`
	Required bool   `json:"required,omitempty"`
}

type StepTestSample struct {
	Expression string   `json:"expression"`
	Producer   string   `json:"producer"`
	Output     string   `json:"output"`
	Previous   bool     `json:"previous,omitempty"`
	FinalLine  bool     `json:"finalLine,omitempty"`
	Values     []string `json:"values,omitempty"`
}

type StepTestDescription struct {
	Inputs  []StepTestInput  `json:"inputs"`
	Samples []StepTestSample `json:"samples"`
	Test    TestPreview      `json:"test"`
}

type CopySamplesRequest struct {
	ProjectID  string `json:"projectId"`
	WorkflowID string `json:"workflowId"`
	VersionID  string `json:"versionId"`
	Digest     string `json:"digest"`
	StepID     string `json:"stepId"`
	RunID      string `json:"runId"`
}

type CopiedSample struct {
	Expression string `json:"expression"`
	Text       string `json:"text,omitempty"`
	Found      bool   `json:"found"`
	SourceStep string `json:"sourceStep,omitempty"`
	Round      int    `json:"round,omitempty"`
	Reason     string `json:"reason,omitempty"`
}

func cleanStepExpr(s string) string {
	const limit = 200
	s = strings.ToValidUTF8(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return unicode.ReplacementChar
		}
		return r
	}, s), "")
	if len(s) > limit {
		return strings.ToValidUTF8(s[:limit-3], "") + "..."
	}
	return s
}

func quotedExpr(msg string) string {
	_, rest, ok := strings.Cut(msg, `"`)
	if !ok {
		return ""
	}
	expr, _, ok := strings.Cut(rest, `"`)
	if !ok {
		return ""
	}
	return cleanStepExpr(expr)
}

func mapStepTestError(err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	switch {
	case errors.Is(err, workflow.ErrUnknownStep):
		return errors.New("That step is not in this workflow.")
	case errors.Is(err, workflow.ErrDisabledStep):
		return errors.New("Enable the step and save the workflow before testing it.")
	case errors.Is(err, workflow.ErrApprovalStep):
		return errors.New("Approval steps cannot be tested.")
	case errors.Is(err, workflow.ErrProtectedStep):
		return errors.New("Steps protected by an approval cannot be tested.")
	case strings.Contains(msg, "artifact path access"):
		return errors.New("This step cannot read artifact paths. Reference the output content instead.")
	case strings.Contains(msg, "required input"):
		return errors.New("Fill in every required run input.")
	case strings.Contains(msg, "unknown input"):
		return errors.New("An input is no longer defined. Reopen the workflow.")
	case strings.Contains(msg, "unused input"):
		return errors.New("Remove inputs that this step does not use.")
	case strings.Contains(msg, "missing sample"):
		if expr := quotedExpr(msg); expr != "" {
			return errors.New("Supply a sample for " + expr + ".")
		}
		return errors.New("Supply every required sample.")
	case strings.Contains(msg, "unused sample"):
		if expr := quotedExpr(msg); expr != "" {
			return errors.New("Remove the unused sample " + expr + ".")
		}
		return errors.New("Remove samples that this step does not use.")
	case strings.Contains(msg, "declared values"):
		if expr := quotedExpr(msg); expr != "" {
			return errors.New("Choose a listed value or leave " + expr + " empty.")
		}
		return errors.New("Choose a listed value for the sample.")
	case strings.Contains(msg, "UTF-8"):
		return errSampleUTF8
	default:
		return errPreview
	}
}

func testPreviewOf(source workflow.Definition, stepID string) TestPreview {
	out := TestPreview{Step: stepID}
	stepIdx := slices.IndexFunc(source.Steps, func(s workflow.Step) bool { return s.ID == stepID })
	if stepIdx < 0 {
		return out
	}
	step := source.Steps[stepIdx]
	if len(step.When) > 0 {
		out.Conditions = conditionTests(step.When)
	}
	for _, loop := range source.Loops {
		first := slices.IndexFunc(source.Steps, func(s workflow.Step) bool { return s.ID == loop.First })
		last := slices.IndexFunc(source.Steps, func(s workflow.Step) bool { return s.ID == loop.Last })
		if first >= 0 && last >= 0 && stepIdx >= first && stepIdx <= last {
			out.Loop = loop.ID
			break
		}
	}
	for _, earlier := range source.Steps[:stepIdx] {
		if !earlier.Disabled && earlier.Type == workflow.Approval {
			out.EarlierApprovals = append(out.EarlierApprovals, earlier.ID)
		}
	}
	out.StartsNewSession = step.Continue != ""
	return out
}

func (r *Runs) isTestRun(ctx context.Context, runID string) bool {
	if runID == "" {
		return false
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	return err == nil && snap.Frozen.Test != nil
}

func (r *Runs) reviewedForStepTest(ctx context.Context, projectID, workflowID, versionID, digest, stepID string) (prepared, []workflow.StepReference, error) {
	if versionID == "" || digest == "" {
		return prepared{}, nil, ErrReviewRequired
	}
	v, err := r.m.prepare(ctx, projectID, workflowID, nil, true)
	if err != nil {
		return prepared{}, nil, err
	}
	if versionID != v.key.VersionID {
		return prepared{}, nil, safeError{ErrReviewRequired, "The workflow version changed. Reopen the saved workflow."}
	}
	if digest != v.key.Digest {
		return prepared{}, nil, safeError{ErrReviewRequired, "Project settings, context or prompt files changed. Reopen and review the workflow."}
	}
	if !v.review.Trusted {
		return prepared{}, nil, ErrReviewRequired
	}
	source := v.review.Workflow.Definition
	var promptText string
	if p, ok := v.frozen.Prompts[stepID]; ok {
		promptText = string(p)
	}
	refs, err := workflow.StepReferences(source, stepID, promptText)
	if err != nil {
		return prepared{}, nil, mapStepTestError(err)
	}
	for _, ref := range refs {
		if ref.Path {
			return prepared{}, nil, errors.New("This step cannot read artifact paths. Reference the output content instead.")
		}
	}
	return v, refs, nil
}

// DescribeStepTest returns the inputs, samples and notices needed to test stepID.
func (r *Runs) DescribeStepTest(ctx context.Context, req DescribeStepTestRequest) (StepTestDescription, error) {
	v, refs, err := r.reviewedForStepTest(ctx, req.ProjectID, req.WorkflowID, req.VersionID, req.Digest, req.StepID)
	if err != nil {
		return StepTestDescription{}, err
	}
	out := StepTestDescription{
		Inputs:  []StepTestInput{},
		Samples: []StepTestSample{},
		Test:    testPreviewOf(v.review.Workflow.Definition, req.StepID),
	}
	for _, ref := range refs {
		switch ref.Root {
		case "inputs":
			out.Inputs = append(out.Inputs, StepTestInput{
				Name:     ref.Name,
				Required: ref.Required,
			})
		case "steps", "previous":
			out.Samples = append(out.Samples, StepTestSample{
				Expression: ref.Expression,
				Producer:   ref.Producer,
				Output:     ref.Name,
				Previous:   ref.Root == "previous",
				FinalLine:  ref.FinalLine,
				Values:     slices.Clone(ref.Values),
			})
		}
	}
	if !r.m.public(out) {
		return StepTestDescription{}, errInvalid
	}
	return out, nil
}

// CopySamples reads accepted outputs from one earlier real run of the same workflow.
func (r *Runs) CopySamples(ctx context.Context, req CopySamplesRequest) ([]CopiedSample, error) {
	v, refs, err := r.reviewedForStepTest(ctx, req.ProjectID, req.WorkflowID, req.VersionID, req.Digest, req.StepID)
	if err != nil {
		return nil, err
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		return nil, errInvalid
	}
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return nil, mapSafeError(err, errStore)
	}
	snap, err := r.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return nil, mapSafeError(err, errStore)
	}
	if detail.WorkflowID != v.review.Workflow.ID || detail.TestStep != "" || snap.Frozen.Test != nil {
		return nil, errors.New("Choose a real run of this workflow.")
	}

	accepted := acceptedArtifactsByStep(detail)
	skipped := conditionSkips(detail)
	totalBytes := 0
	out := []CopiedSample{}

	for _, ref := range refs {
		if ref.Root != "steps" && ref.Root != "previous" {
			continue
		}
		entry := r.copyOneSample(detail, accepted, skipped, req.StepID, ref, &totalBytes)
		out = append(out, entry)
	}
	return out, nil
}

func (r *Runs) copyOneSample(
	detail storage.RunDetail,
	accepted map[string]map[string]storage.ArtifactSummary,
	skipped map[string]storage.ConditionOutcome,
	testedStepID string,
	ref workflow.StepReference,
	totalBytes *int,
) CopiedSample {
	entry := CopiedSample{Expression: ref.Expression}

	// Collect all recorded rows of the producer in detail.Steps.
	var producerRows []storage.StepDetail
	producerLoop := ""
	for _, s := range detail.Steps {
		src := s.SourceID
		if src == "" {
			src = s.StepID
		}
		if src == ref.Producer {
			producerRows = append(producerRows, s)
			if s.Loop != "" {
				producerLoop = s.Loop
			}
		}
	}
	if len(producerRows) == 0 {
		entry.Reason = "That step is not in this run."
		return entry
	}

	var chosen *storage.StepDetail
	if producerLoop == "" {
		if ref.Root == "previous" {
			// A plain non-loop run has no previous round.
			entry.Found = true
			entry.SourceStep = producerRows[0].StepID
			return entry
		}
		chosen = &producerRows[0]
	} else {
		// Determine anchor round in producerLoop.
		anchor := 0
		testedInSameLoop := false
		for _, s := range detail.Steps {
			if s.Loop == producerLoop && s.SourceID == testedStepID {
				testedInSameLoop = true
				if len(s.Attempts) > 0 || s.ReusedFrom != nil || s.Status == storage.Completed {
					if s.Round > anchor {
						anchor = s.Round
					}
				}
			}
		}
		if !testedInSameLoop {
			for _, s := range producerRows {
				if _, ok := accepted[s.StepID][ref.Name]; ok && s.Round > anchor {
					anchor = s.Round
				}
			}
		}

		targetRound := anchor
		if ref.Root == "previous" {
			if anchor == 1 {
				// Before the first round there is nothing, which reads as empty.
				entry.Found = true
				entry.SourceStep = ref.Producer
				return entry
			}
			targetRound = anchor - 1
		}
		if targetRound < 1 {
			// If round 1 of producer was skipped, treat as empty.
			if producerRows[0].Status == storage.Skipped || skipped[producerRows[0].StepID] != "" {
				entry.Found = true
				entry.SourceStep = producerRows[0].SourceID
				entry.Round = producerRows[0].Round
				return entry
			}
			entry.Reason = "That step did not finish in this run."
			return entry
		}
		for i := range producerRows {
			if producerRows[i].Round == targetRound {
				chosen = &producerRows[i]
				break
			}
		}
		if chosen == nil {
			entry.Reason = "That step did not finish in this run."
			return entry
		}
	}

	entry.SourceStep = chosen.StepID
	if chosen.SourceID != "" {
		entry.SourceStep = chosen.SourceID
	}
	entry.Round = chosen.Round

	if chosen.Status == storage.Skipped || skipped[chosen.StepID] != "" {
		entry.Found = true
		return entry
	}
	if chosen.Status != storage.Completed {
		entry.Reason = "That step did not finish in this run."
		return entry
	}
	summary, ok := accepted[chosen.StepID][ref.Name]
	if !ok {
		entry.Reason = "That output is not in this run."
		return entry
	}
	meta, err := artifactMetaFromSummary(summary)
	if err != nil {
		entry.Reason = "The saved output file is missing or changed."
		return entry
	}
	data, err := r.store.Read(meta)
	if err != nil {
		entry.Reason = "The saved output file is missing or changed."
		return entry
	}
	if binaryContent(data) {
		entry.Reason = "The saved output is not text."
		return entry
	}
	if len(data) > workflow.MaxInlineBytes {
		entry.Reason = "The saved output exceeds the size limit."
		return entry
	}
	text := string(data)
	if ref.FinalLine && text != "" && !slices.Contains(ref.Values, text) {
		entry.Reason = "The saved output value is no longer listed for this step."
		return entry
	}
	if redact.Text(text, r.m.secrets...) != text || !r.m.public(text) {
		entry.Reason = "The saved output contains a credential and cannot be copied."
		return entry
	}
	if *totalBytes+len(text) > maxCopySamplesBytes {
		entry.Reason = "The copied samples exceed the size limit."
		return entry
	}
	*totalBytes += len(text)
	entry.Found = true
	entry.Text = text
	return entry
}
