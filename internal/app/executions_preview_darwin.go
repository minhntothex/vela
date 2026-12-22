package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

const (
	defaultLogExportMaxBytes       = 4 << 20
	maxLogExportMaxBytes           = 8 << 20
	defaultArtifactPreviewMaxBytes = 256 << 10
	maxArtifactPreviewMaxBytes     = 1 << 20
	maxLogExportPages              = 4096
)

var (
	errSaveUnavailable = errors.New("save dialog unavailable")
	errSaveDialog      = errors.New("could not choose save location")
	errSaveWrite       = errors.New("could not write exported file")
)

// SaveFileFunc prompts the user for a destination path using a native save dialog.
// Returning an empty path with a nil error indicates cancellation.
type SaveFileFunc func(ctx context.Context, suggestedFilename string) (string, error)

// AttachSaveDialog connects a native save-file picker to Executions.
func AttachSaveDialog(e *Executions, pick SaveFileFunc) {
	if e == nil {
		return
	}
	e.mu.Lock()
	e.saveFile = pick
	e.mu.Unlock()
}

func (e *Executions) saveDialog() SaveFileFunc {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.saveFile
}

// FileSaveResult reports the outcome of a native save-file export.
type FileSaveResult struct {
	Saved     bool   `json:"saved"`
	Cancelled bool   `json:"cancelled,omitempty"`
	Path      string `json:"path,omitempty"`
	Filename  string `json:"filename"`
	LineCount int    `json:"lineCount,omitempty"`
	Bytes     int    `json:"bytes"`
	Truncated bool   `json:"truncated,omitempty"`
}

// LogExportRequest bounds a redacted attempt log export.
type LogExportRequest struct {
	RunID     string `json:"runId"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
	Stream    string `json:"stream"`
	Query     string `json:"query"`
	Format    string `json:"format"`
	MaxBytes  int    `json:"maxBytes"`
}

// LogExport holds the bounded, redacted text or JSONL export for one attempt.
type LogExport struct {
	RunID     string `json:"runId"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
	Filename  string `json:"filename"`
	Format    string `json:"format"`
	Content   string `json:"content"`
	LineCount int    `json:"lineCount"`
	Bytes     int    `json:"bytes"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ArtifactPreviewRequest identifies a persisted artifact for safe preview.
type ArtifactPreviewRequest struct {
	RunID     string `json:"runId"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
	Name      string `json:"name"`
	MaxBytes  int    `json:"maxBytes"`
}

// ArtifactPreview is a verified, redacted, bounded preview of one artifact.
type ArtifactPreview struct {
	RunID     string `json:"runId"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Filename  string `json:"filename"`
	Format    string `json:"format"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Content   string `json:"content"`
	Truncated bool   `json:"truncated,omitempty"`
	Binary    bool   `json:"binary,omitempty"`
	Path      string `json:"path,omitempty"`
}

// ResolvedStepInputs exposes redacted frozen inputs and step template resolution.
type ResolvedStepInputs struct {
	RunID      string            `json:"runId"`
	StepID     string            `json:"stepId"`
	Kind       string            `json:"kind"`
	Inputs     map[string]string `json:"inputs"`
	Executable string            `json:"executable,omitempty"`
	Args       []string          `json:"args,omitempty"`
	Prompt     string            `json:"prompt,omitempty"`
	Pending    []string          `json:"pending,omitempty"`
	Feedback   string            `json:"feedback,omitempty"`
	Truncated  bool              `json:"truncated,omitempty"`
	// SkippedByCondition steps never resolve, so nothing is pending for them.
	SkippedByCondition bool   `json:"skippedByCondition,omitempty"`
	Note               string `json:"note,omitempty"`
}

type exportedLogLine struct {
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp"`
	Stream    string `json:"stream"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ExportAttemptLogs returns a bounded, redacted log export for a persisted attempt.
func (e *Executions) ExportAttemptLogs(ctx context.Context, req LogExportRequest) (LogExport, error) {
	key := executor.AttemptKey{
		RunID:     strings.TrimSpace(req.RunID),
		StepID:    strings.TrimSpace(req.StepID),
		AttemptID: strings.TrimSpace(req.AttemptID),
	}
	if key.RunID == "" || key.StepID == "" || key.AttemptID == "" {
		return LogExport{}, errInvalid
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = "text"
	}
	if format != "text" && format != "jsonl" {
		return LogExport{}, errInvalid
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultLogExportMaxBytes
	}
	if maxBytes > maxLogExportMaxBytes {
		maxBytes = maxLogExportMaxBytes
	}

	exists, err := e.m.db.AttemptExists(ctx, key)
	if err != nil || !exists {
		return LogExport{}, errStore
	}

	var buf strings.Builder
	var cursor int64
	lineCount := 0
	truncated := false

	for range maxLogExportPages {
		page, readErr := e.store.ReadLogs(key, artifacts.LogReadOptions{
			Cursor:   cursor,
			Limit:    1000,
			MaxBytes: 1 << 20,
			Stream:   req.Stream,
			Query:    req.Query,
		})
		if readErr != nil {
			return LogExport{}, errInvalid
		}
		for _, entry := range page.Entries {
			redactedText := e.redact(entry.Text)
			var line string
			if format == "jsonl" {
				raw, mErr := json.Marshal(exportedLogLine{
					Seq:       entry.Seq,
					Timestamp: entry.Timestamp,
					Stream:    entry.Stream,
					Text:      redactedText,
					Truncated: entry.Truncated,
				})
				if mErr != nil {
					return LogExport{}, errStore
				}
				line = string(raw) + "\n"
			} else {
				line = fmt.Sprintf("%s [%s] %s\n", entry.Timestamp, entry.Stream, redactedText)
			}
			if buf.Len()+len(line) > maxBytes {
				truncated = true
				break
			}
			buf.WriteString(line)
			lineCount++
		}
		if truncated || !page.HasMore || page.NextCursor <= cursor {
			break
		}
		cursor = page.NextCursor
	}

	ext := ".log"
	if format == "jsonl" {
		ext = ".jsonl"
	}
	filename := fmt.Sprintf("%s-%s-%s%s",
		sanitizeFilenameToken(key.RunID),
		sanitizeFilenameToken(key.StepID),
		sanitizeFilenameToken(key.AttemptID),
		ext,
	)

	content := buf.String()
	return LogExport{
		RunID:     key.RunID,
		StepID:    key.StepID,
		AttemptID: key.AttemptID,
		Filename:  filename,
		Format:    format,
		Content:   content,
		LineCount: lineCount,
		Bytes:     len(content),
		Truncated: truncated,
	}, nil
}

// SaveAttemptLogs exports redacted attempt logs through the native save dialog.
func (e *Executions) SaveAttemptLogs(ctx context.Context, req LogExportRequest) (FileSaveResult, error) {
	exported, err := e.ExportAttemptLogs(ctx, req)
	if err != nil {
		return FileSaveResult{}, err
	}
	pick := e.saveDialog()
	if pick == nil {
		return FileSaveResult{}, errSaveUnavailable
	}
	dest, err := pick(ctx, exported.Filename)
	if err != nil {
		return FileSaveResult{}, errSaveDialog
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return FileSaveResult{
			Cancelled: true,
			Filename:  exported.Filename,
			LineCount: exported.LineCount,
			Bytes:     exported.Bytes,
			Truncated: exported.Truncated,
		}, nil
	}
	if err := writeExportFile(dest, []byte(exported.Content)); err != nil {
		return FileSaveResult{}, errSaveWrite
	}
	return FileSaveResult{
		Saved:     true,
		Path:      e.redact(dest),
		Filename:  filepath.Base(dest),
		LineCount: exported.LineCount,
		Bytes:     exported.Bytes,
		Truncated: exported.Truncated,
	}, nil
}

// SaveArtifact verifies, redacts, and writes one UTF-8 artifact through the native save dialog.
func (e *Executions) SaveArtifact(ctx context.Context, req ArtifactPreviewRequest) (FileSaveResult, error) {
	preview, err := e.PreviewArtifact(ctx, ArtifactPreviewRequest{
		RunID:     req.RunID,
		StepID:    req.StepID,
		AttemptID: req.AttemptID,
		Name:      req.Name,
		MaxBytes:  maxArtifactPreviewMaxBytes,
	})
	if err != nil {
		return FileSaveResult{}, err
	}
	if preview.Binary {
		return FileSaveResult{}, errInvalid
	}
	pick := e.saveDialog()
	if pick == nil {
		return FileSaveResult{}, errSaveUnavailable
	}
	suggested := sanitizeFilenameToken(path.Base(preview.Filename))
	dest, err := pick(ctx, suggested)
	if err != nil {
		return FileSaveResult{}, errSaveDialog
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return FileSaveResult{
			Cancelled: true,
			Filename:  suggested,
			Bytes:     len(preview.Content),
			Truncated: preview.Truncated,
		}, nil
	}
	if err := writeExportFile(dest, []byte(preview.Content)); err != nil {
		return FileSaveResult{}, errSaveWrite
	}
	return FileSaveResult{
		Saved:     true,
		Path:      e.redact(dest),
		Filename:  filepath.Base(dest),
		Bytes:     len(preview.Content),
		Truncated: preview.Truncated,
	}, nil
}

func writeExportFile(dest string, data []byte) error {
	clean := filepath.Clean(dest)
	if !filepath.IsAbs(clean) {
		return errors.New("destination path must be absolute")
	}
	if info, err := os.Lstat(clean); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New("destination must be a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	dir := filepath.Dir(clean)
	tmp, err := os.CreateTemp(dir, ".vela-export-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, clean); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// PreviewArtifact loads, verifies, redacts, and bounds one persisted artifact for display.
func (e *Executions) PreviewArtifact(ctx context.Context, req ArtifactPreviewRequest) (ArtifactPreview, error) {
	runID := strings.TrimSpace(req.RunID)
	stepID := strings.TrimSpace(req.StepID)
	attemptID := strings.TrimSpace(req.AttemptID)
	name := strings.TrimSpace(req.Name)
	if runID == "" || stepID == "" || attemptID == "" || name == "" {
		return ArtifactPreview{}, errInvalid
	}
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultArtifactPreviewMaxBytes
	}
	if maxBytes > maxArtifactPreviewMaxBytes {
		maxBytes = maxArtifactPreviewMaxBytes
	}

	detail, err := e.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidFilter) {
			return ArtifactPreview{}, errInvalid
		}
		return ArtifactPreview{}, mapSafeError(err, errStore)
	}
	summary, found := findArtifactSummary(detail, runID, stepID, attemptID, name)
	if !found {
		return ArtifactPreview{}, errStore
	}
	meta, err := artifactMetaFromSummary(summary)
	if err != nil {
		return ArtifactPreview{}, errStore
	}
	raw, err := e.store.Read(meta)
	if err != nil {
		return ArtifactPreview{}, errStore
	}
	verifiedPath, err := e.store.Path(meta)
	if err != nil {
		verifiedPath = ""
	}

	preview := ArtifactPreview{
		RunID:     summary.RunID,
		StepID:    summary.StepID,
		AttemptID: summary.AttemptID,
		Name:      summary.Name,
		Source:    summary.Source,
		Filename:  summary.Filename,
		Size:      summary.Size,
		SHA256:    summary.SHA256,
		Path:      e.redact(verifiedPath),
	}

	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		preview.Binary = true
		preview.Format = "binary"
		return preview, nil
	}

	// Redact full text before truncating so secrets spanning the byte cap cannot leak.
	redacted := e.redact(string(raw))
	content, truncated := truncateUTF8(redacted, maxBytes)
	preview.Format = detectArtifactFormat(summary.Filename)
	preview.Content = content
	preview.Truncated = truncated
	return preview, nil
}

// GetResolvedStepInputs returns redacted frozen run inputs and resolved step templates.
func (e *Executions) GetResolvedStepInputs(ctx context.Context, runID, stepID string) (ResolvedStepInputs, error) {
	runID = strings.TrimSpace(runID)
	stepID = strings.TrimSpace(stepID)
	if runID == "" || stepID == "" {
		return ResolvedStepInputs{}, errInvalid
	}
	snap, err := e.m.db.LoadRunSnapshot(ctx, runID)
	if err != nil {
		return ResolvedStepInputs{}, mapSafeError(err, errStore)
	}
	detail, err := e.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return ResolvedStepInputs{}, mapSafeError(err, errStore)
	}

	var targetStep *workflow.Step
	for i := range snap.Version.Definition.Steps {
		if snap.Version.Definition.Steps[i].ID == stepID {
			targetStep = &snap.Version.Definition.Steps[i]
			break
		}
	}
	if targetStep == nil {
		return ResolvedStepInputs{}, errInvalid
	}

	inputs := make(map[string]string, len(snap.Frozen.Inputs))
	for k, v := range snap.Frozen.Inputs {
		inputs[k] = e.redact(v)
	}

	out := ResolvedStepInputs{
		RunID:  runID,
		StepID: stepID,
		Kind:   string(targetStep.Type),
		Inputs: inputs,
	}
	if snap.FromStep == stepID && strings.TrimSpace(snap.Feedback) != "" {
		out.Feedback = e.redact(snap.Feedback)
	}

	// A step skipped by hand keeps a "run" outcome, or none.
	skipped := make(map[string]storage.ConditionOutcome)
	for _, step := range detail.Steps {
		if step.Status == storage.Skipped && step.SkipReason == "loop_passed" {
			skipped[step.StepID] = storage.ConditionOwnFalse
		}
		if d := step.ConditionDecision; d != nil && d.Outcome != storage.ConditionRun && step.Status == storage.Skipped {
			skipped[step.StepID] = d.Outcome
		}
	}
	if _, ok := skipped[stepID]; ok {
		out.SkippedByCondition = true
		return out, nil
	}

	if targetStep.Disabled || targetStep.Type == workflow.Approval {
		return out, nil
	}

	accepted := acceptedArtifactsByStep(detail)
	var pending []string
	truncated := false
	ran, unsettled := resolutionProgress(detail.Steps, stepID)
	resolved, err := workflow.ResolveStep(snap.Version.Definition, snap.Frozen, stepID, workflow.ResolveOptions{
		Ran: ran,
		ReadOutput: func(ref workflow.OutputReference) (string, error) {
			if unsettled {
				label := ref.StepID + "." + ref.Name
				pending = append(pending, label)
				return "[Pending output " + label + "]", nil
			}
			if skipped[ref.StepID] == storage.ConditionOwnFalse {
				if ref.Path {
					return "[Unavailable output " + ref.StepID + "." + ref.Name + "]", nil
				}
				return "", nil
			}
			stepArts := accepted[ref.StepID]
			summary, ok := stepArts[ref.Name]
			if !ok {
				label := ref.StepID + "." + ref.Name
				pending = append(pending, label)
				return "[Pending output " + label + "]", nil
			}
			meta, mErr := artifactMetaFromSummary(summary)
			if mErr != nil {
				label := ref.StepID + "." + ref.Name
				pending = append(pending, label)
				return "[Unavailable output " + label + "]", nil
			}
			if ref.Path {
				p, pErr := e.store.Path(meta)
				if pErr != nil {
					label := ref.StepID + "." + ref.Name
					pending = append(pending, label)
					return "[Unavailable output " + label + "]", nil
				}
				return e.redact(p), nil
			}
			data, rErr := e.store.Read(meta)
			if rErr != nil {
				label := ref.StepID + "." + ref.Name
				pending = append(pending, label)
				return "[Unavailable output " + label + "]", nil
			}
			if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
				return "[Binary output " + ref.StepID + "." + ref.Name + "]", nil
			}
			redacted := e.redact(string(data))
			capped, wasTruncated := truncateUTF8(redacted, defaultArtifactPreviewMaxBytes)
			if wasTruncated {
				truncated = true
			}
			return capped, nil
		},
		AllowPath: func(string, string) bool { return true },
	})
	if blankPrompt(err) {
		problem, _ := resolveProblem(err)
		out.Note = problem.Error()
	}
	if err != nil {
		return out, nil
	}

	out.Pending = pending
	if targetStep.Type == workflow.Agent {
		redacted := e.redact(resolved.Prompt)
		prompt, wasTruncated := truncateUTF8(redacted, defaultArtifactPreviewMaxBytes)
		out.Prompt = prompt
		if wasTruncated {
			truncated = true
		}
	} else if targetStep.Type == workflow.Command {
		out.Executable = e.redact(targetStep.Executable)
		out.Args = make([]string, len(resolved.Args))
		remaining := defaultArtifactPreviewMaxBytes
		for i, arg := range resolved.Args {
			redacted := e.redact(arg)
			capped, wasTruncated := truncateUTF8(redacted, remaining)
			out.Args[i] = capped
			if wasTruncated {
				truncated = true
			}
			remaining = max(0, remaining-len(capped))
		}
	}
	out.Truncated = truncated
	return out, nil
}

// resolutionProgress keeps references after unfinished loops pending.
func resolutionProgress(steps []storage.StepDetail, consumer string) (func(string) bool, bool) {
	completed := make(map[string]bool, len(steps))
	unsettled, before := false, true
	for _, step := range steps {
		completed[step.StepID] = step.Status == storage.Completed
		if step.StepID == consumer {
			before = false
		}
		if before && step.Kind == "loop_limit" && step.Status != storage.Completed && step.Status != storage.Skipped {
			unsettled = true
		}
	}
	return func(id string) bool { return completed[id] }, unsettled
}

func acceptedArtifactsByStep(detail storage.RunDetail) map[string]map[string]storage.ArtifactSummary {
	byStep := make(map[string]map[string]storage.ArtifactSummary, len(detail.Steps))
	for _, step := range detail.Steps {
		arts := map[string]storage.ArtifactSummary{}
		for _, art := range step.Artifacts {
			arts[art.Name] = art
		}
		for i := len(step.Attempts) - 1; i >= 0; i-- {
			att := step.Attempts[i]
			if att.Status == storage.Completed {
				for _, art := range att.Artifacts {
					arts[art.Name] = art
				}
				break
			}
		}
		if len(arts) > 0 {
			byStep[step.StepID] = arts
		}
	}
	return byStep
}

func findArtifactSummary(detail storage.RunDetail, runID, stepID, attemptID, name string) (storage.ArtifactSummary, bool) {
	matches := func(a storage.ArtifactSummary) bool {
		return a.RunID == runID && a.StepID == stepID && a.AttemptID == attemptID && a.Name == name
	}
	for _, step := range detail.Steps {
		for _, att := range step.Attempts {
			for _, art := range att.Artifacts {
				if matches(art) {
					return art, true
				}
			}
		}
		for _, art := range step.Artifacts {
			if matches(art) {
				return art, true
			}
		}
	}
	for _, app := range detail.Approvals {
		for _, art := range app.Evidence {
			if matches(art) {
				return art, true
			}
		}
	}
	return storage.ArtifactSummary{}, false
}

func artifactMetaFromSummary(summary storage.ArtifactSummary) (artifacts.Metadata, error) {
	sumBytes, err := hex.DecodeString(summary.SHA256)
	if err != nil || len(sumBytes) != sha256.Size {
		return artifacts.Metadata{}, errors.New("invalid artifact sha256")
	}
	var sum [sha256.Size]byte
	copy(sum[:], sumBytes)
	return artifacts.Metadata{
		Key: executor.AttemptKey{
			RunID:     summary.RunID,
			StepID:    summary.StepID,
			AttemptID: summary.AttemptID,
		},
		Name:     summary.Name,
		Source:   workflow.OutputSource(summary.Source),
		Filename: summary.Filename,
		Size:     summary.Size,
		SHA256:   sum,
	}, nil
}

func detectArtifactFormat(filename string) string {
	switch strings.ToLower(path.Ext(filename)) {
	case ".md", ".markdown":
		return "markdown"
	case ".json":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	default:
		return "text"
	}
}

func truncateUTF8(value string, maxBytes int) (string, bool) {
	if len(value) <= maxBytes {
		return value, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut], true
}

func sanitizeFilenameToken(value string) string {
	var b strings.Builder
	for _, r := range value {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), ".")
	if out == "" {
		return "attempt"
	}
	return out
}
