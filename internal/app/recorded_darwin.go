package app

import (
	"bytes"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// outputGap says why a referenced output has no text.
type outputGap int

const (
	gapNone        outputGap = iota
	gapPending               // The producer has no accepted output.
	gapUnavailable           // The stored file does not verify.
	gapSkippedPath           // A path to a producer that its condition skipped.
	gapBinary
)

type recordedOutput struct {
	name string // As shown to the user.
	gap  outputGap
	path string // The verified file, for a path reference.
	data []byte // The complete text, for a content reference.
}

// conditionSkips returns the steps that a condition or a passed loop skipped. A
// step skipped by hand keeps a "run" outcome, or none.
func conditionSkips(detail storage.RunDetail) map[string]storage.ConditionOutcome {
	skipped := make(map[string]storage.ConditionOutcome)
	for _, step := range detail.Steps {
		if step.Status == storage.Skipped && step.SkipReason == "loop_passed" {
			skipped[step.StepID] = storage.ConditionOwnFalse
		}
		if d := step.ConditionDecision; d != nil && d.Outcome != storage.ConditionRun && step.Status == storage.Skipped {
			skipped[step.StepID] = d.Outcome
		}
	}
	return skipped
}

// resolveRecorded rebuilds a step's templates from a run's records. write gives
// the text that stands for each output reference.
func (e *Executions) resolveRecorded(snap storage.RunSnapshot, detail storage.RunDetail, stepID string, write func(workflow.OutputReference, recordedOutput) (string, error)) (workflow.ResolvedStep, error) {
	skipped := conditionSkips(detail)
	accepted := acceptedArtifactsByStep(detail)
	ran, unsettled := resolutionProgress(detail.Steps, stepID)
	return workflow.ResolveStep(snap.Version.Definition, snap.Frozen, stepID, workflow.ResolveOptions{
		Ran: ran,
		ReadOutput: func(ref workflow.OutputReference) (string, error) {
			out := recordedOutput{name: outputName(snap.Version.Definition, detail.Steps, ref, unsettled)}
			switch {
			case unsettled:
				out.gap = gapPending
			case skipped[ref.StepID] == storage.ConditionOwnFalse:
				if ref.Path {
					out.gap = gapSkippedPath
				}
			default:
				summary, ok := accepted[ref.StepID][ref.Name]
				if !ok {
					out.gap = gapPending
					break
				}
				meta, err := artifactMetaFromSummary(summary)
				switch {
				case err != nil:
				case ref.Path:
					out.path, err = e.store.Path(meta)
				default:
					out.data, err = e.store.Read(meta)
				}
				if err != nil {
					out.gap = gapUnavailable
				} else if !ref.Path && binaryContent(out.data) {
					out.gap = gapBinary
				}
			}
			return write(ref, out)
		},
		AllowPath: func(string, string) bool { return true },
	})
}

func binaryContent(data []byte) bool {
	return !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0
}
