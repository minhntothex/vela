package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

type diagnosticAgent struct {
	executor.Adapter
	text string
}

func (a diagnosticAgent) Run(_ context.Context, attempt executor.Attempt, emit func(executor.Event)) error {
	emit(executor.Event{Key: attempt.Key, Kind: executor.Diagnostic, Text: a.text})
	emit(executor.Event{Key: attempt.Key, Kind: executor.Terminal, Result: executor.Result{Status: executor.Completed}})
	return nil
}

func TestDesktopAmbientRedaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	const value = "mock=xyz"
	t.Setenv("VELA_tOkEn_TEST", value)
	t.Setenv("VELA_KEY", "short77")
	t.Setenv("VELA_NOTE", "ordinary-note")
	t.Setenv("VELA_PASSWORD", "fixture-pass")
	t.Setenv("VELA_SECRET", "fixture-private")
	t.Setenv("VELA_KEY_LONG", "fixture-long")
	r, execs, req := executionFixtureWith(t, `version: 1
name: Ambient
inputs:
  task: {type: string, required: true}
steps:
  - id: emit
    type: command
    executable: /bin/sh
    args: ["-c", 'echo "out $VELA_tOkEn_TEST $VELA_KEY $VELA_NOTE"; echo "err $VELA_tOkEn_TEST" >&2']
    outputs:
      out: {source: stdout, filename: out.txt, required: true}
`, events.HubConfig{}, NewDesktop)
	for _, sensitive := range []string{value, "fixture-pass", "fixture-private", "fixture-long"} {
		if r.m.public("prefix " + sensitive) {
			t.Fatal("free text accepted an ambient credential")
		}
	}
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	run, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	detail := waitRunSettled(t, ctx, r, execs, run.ID)
	if detail.Status != storage.Completed {
		t.Fatalf("command status %s", detail.Status)
	}
	assertMasked := func(text string, want ...string) {
		t.Helper()
		if strings.Contains(text, value) {
			t.Fatal("ambient credential leaked")
		}
		for _, s := range want {
			if !strings.Contains(text, s) {
				t.Fatalf("missing %q", s)
			}
		}
	}
	checkLogs := func(key executor.AttemptKey, want ...string) {
		t.Helper()
		page, err := execs.store.ReadLogs(key, artifacts.LogReadOptions{Limit: 20})
		check(t, err)
		raw, err := json.Marshal(page.Entries)
		check(t, err)
		assertMasked(string(raw), want...)
		export, err := execs.ExportAttemptLogs(ctx, LogExportRequest{
			RunID: key.RunID, StepID: key.StepID, AttemptID: key.AttemptID, Format: "text",
		})
		check(t, err)
		assertMasked(export.Content, want...)
	}
	id := detail.Steps[0].Attempts[0].ID
	const stdout = "out [REDACTED] short77 ordinary-note"
	checkLogs(executor.AttemptKey{RunID: run.ID, StepID: "emit", AttemptID: id}, stdout, "err [REDACTED]")
	out, err := execs.PreviewArtifact(ctx, ArtifactPreviewRequest{RunID: run.ID, StepID: "emit", AttemptID: id, Name: "out"})
	check(t, err)
	assertMasked(out.Content, stdout)

	// Seed an older snapshot directly, since desktop validation rejects this input.
	db := r.m.db
	ver := storage.WorkflowVersion{ID: "v-agent", WorkflowID: "wf-agent", Definition: workflow.Definition{
		Version: 1, Name: "Diagnostic", Inputs: map[string]workflow.Input{"task": {Type: "string"}},
		Steps: []workflow.Step{{ID: "plan", Type: workflow.Agent, Agent: "claude", Prompt: "plan"}},
	}}
	check(t, db.SaveWorkflowVersion(ctx, ver))
	const runID = "diagnostic"
	_, err = db.CreateRunSnapshot(ctx, runID, ver.ID, t.TempDir(), workflow.NonsecretInputs{"task": value})
	check(t, err)
	scheduler := engine.Scheduler{
		Snapshots: db, Artifacts: execs.store, LogSecrets: r.m.secrets,
		Adapter: func(_, _ string) executor.Adapter { return diagnosticAgent{text: "diagnostic " + value} },
	}
	result, err := scheduler.Run(ctx, runID)
	check(t, err)
	if result.Status != engine.Completed {
		t.Fatalf("agent status %s", result.Status)
	}
	checkLogs(executor.AttemptKey{RunID: runID, StepID: "plan", AttemptID: result.Steps[0].Attempts[0].ID}, "diagnostic [REDACTED]")
	snapshot, err := execs.GetRunSnapshot(ctx, runID)
	check(t, err)
	raw, err := json.Marshal(snapshot)
	check(t, err)
	assertMasked(string(raw), "[REDACTED]")
}

func TestExportAttemptLogsRedactsFiltersAndBounds(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	const secret = "VELA_EXPORT_SECRET_991"
	t.Setenv("VELA_EXPORT_SECRET", secret)
	source := `version: 1
name: ExportFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: emit
    type: command
    executable: /bin/sh
    args: ["-c", "echo \"hello $VELA_EXPORT_SECRET\"; echo \"warn match $VELA_EXPORT_SECRET\" >&2; echo \"tail line\""]
`
	r, execs, req := executionFixture(t, source, events.HubConfig{}, secret)
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	if res.Status != "running" {
		t.Fatalf("expected running start result, got %+v", res)
	}
	detail := waitRunSettled(t, ctx, r, execs, res.ID)
	if detail.Status != storage.Completed {
		t.Fatalf("expected completed run, got %+v", detail)
	}
	attemptID := detail.Steps[0].Attempts[0].ID

	textExport, err := execs.ExportAttemptLogs(ctx, LogExportRequest{
		RunID:     res.ID,
		StepID:    "emit",
		AttemptID: attemptID,
		Format:    "text",
	})
	check(t, err)
	if textExport.Format != "text" || textExport.LineCount < 3 || !strings.HasSuffix(textExport.Filename, ".log") {
		t.Fatalf("unexpected text export: %+v", textExport)
	}
	if strings.Contains(textExport.Content, secret) {
		t.Fatalf("secret leaked into text log export: %q", textExport.Content)
	}
	if !strings.Contains(textExport.Content, "[REDACTED]") || !strings.Contains(textExport.Content, "[stderr]") {
		t.Fatalf("expected redacted stderr line in export: %q", textExport.Content)
	}

	filtered, err := execs.ExportAttemptLogs(ctx, LogExportRequest{
		RunID:     res.ID,
		StepID:    "emit",
		AttemptID: attemptID,
		Stream:    "stderr",
		Query:     "match",
		Format:    "jsonl",
	})
	check(t, err)
	if filtered.LineCount != 1 || filtered.Format != "jsonl" || !strings.HasSuffix(filtered.Filename, ".jsonl") {
		t.Fatalf("unexpected filtered jsonl export: %+v", filtered)
	}
	if strings.Contains(filtered.Content, secret) {
		t.Fatalf("secret leaked into jsonl export: %q", filtered.Content)
	}
	var parsed exportedLogLine
	check(t, json.Unmarshal([]byte(strings.TrimSpace(filtered.Content)), &parsed))
	if parsed.Stream != "stderr" || !strings.Contains(parsed.Text, "[REDACTED]") {
		t.Fatalf("unexpected parsed jsonl record: %+v", parsed)
	}

	bounded, err := execs.ExportAttemptLogs(ctx, LogExportRequest{
		RunID:     res.ID,
		StepID:    "emit",
		AttemptID: attemptID,
		MaxBytes:  50,
	})
	check(t, err)
	if !bounded.Truncated || bounded.Bytes > 50 {
		t.Fatalf("expected truncated export within 50 bytes, got truncated=%v bytes=%d", bounded.Truncated, bounded.Bytes)
	}

	if _, err := execs.ExportAttemptLogs(ctx, LogExportRequest{
		RunID:     res.ID,
		StepID:    "emit",
		AttemptID: attemptID,
		Format:    "xml",
	}); err == nil {
		t.Fatal("expected unsupported export format to fail")
	}
	if _, err := execs.ExportAttemptLogs(ctx, LogExportRequest{
		RunID:     res.ID,
		StepID:    "emit",
		AttemptID: "missing-attempt",
	}); err == nil {
		t.Fatal("expected missing attempt export to fail")
	}
}

func TestPreviewArtifactFormatsRedactionBinaryAndTamperProtection(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	workspace := t.TempDir()

	db, err := storage.Open(ctx, filepath.Join(dir, "preview.db"))
	check(t, err)
	t.Cleanup(func() { db.Close() })

	const secret = "VELA_ARTIFACT_SECRET_777"
	m := New(db, secret)
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	execs := NewExecutions(m, store, events.NewHub(events.HubConfig{}))
	t.Cleanup(func() { ShutdownExecutions(execs) })

	def := workflow.Definition{
		Version: 1,
		Name:    "ArtifactPreview",
		Inputs:  map[string]workflow.Input{"task": {Type: "string", Required: true}},
		Steps: []workflow.Step{{
			ID:         "produce",
			Type:       workflow.Command,
			Executable: "/usr/bin/true",
			Outputs: map[string]workflow.Output{
				"doc":  {Source: workflow.File, Path: "doc.md", Filename: "doc.md", Required: true},
				"cfg":  {Source: workflow.File, Path: "cfg.json", Filename: "cfg.json", Required: true},
				"spec": {Source: workflow.File, Path: "spec.yaml", Filename: "spec.yaml", Required: true},
				"raw":  {Source: workflow.File, Path: "page.html", Filename: "page.html", Required: true},
				"bin":  {Source: workflow.File, Path: "blob.bin", Filename: "blob.bin", Required: true},
			},
		}},
	}
	ver := storage.WorkflowVersion{ID: "v-art", WorkflowID: "wf-art", Definition: def}
	check(t, db.SaveWorkflowVersion(ctx, ver))

	runID := "run-art-1"
	_, err = db.CreateRunSnapshot(ctx, runID, ver.ID, workspace, workflow.NonsecretInputs{"task": "check"})
	check(t, err)
	_, err = db.StartRun(ctx, runID)
	check(t, err)
	key := executor.AttemptKey{RunID: runID, StepID: "produce", AttemptID: "att-1"}
	check(t, db.BeginAttempt(ctx, key))

	cap, err := store.Begin(executor.Attempt{Key: key, Workspace: workspace}, def.Steps[0].Outputs)
	check(t, err)
	t.Cleanup(func() { cap.Close() })

	// Place secret across a short truncation boundary and include multi-byte UTF-8.
	mdBody := "# Plan — café\nToken: " + secret + "\n<script>alert(1)</script>\n"
	check(t, os.WriteFile(filepath.Join(workspace, "doc.md"), []byte(mdBody), 0600))
	check(t, os.WriteFile(filepath.Join(workspace, "cfg.json"), []byte(`{"ok":true,"token":"`+secret+`"}`), 0600))
	check(t, os.WriteFile(filepath.Join(workspace, "spec.yaml"), []byte("name: demo\n"), 0600))
	check(t, os.WriteFile(filepath.Join(workspace, "page.html"), []byte("<b>plain</b>"), 0600))
	check(t, os.WriteFile(filepath.Join(workspace, "blob.bin"), []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0xff}, 0600))

	published, err := cap.Publish(artifacts.Input{})
	check(t, err)
	check(t, db.FinishAttempt(ctx, key, storage.Completed, nil, published))

	// Markdown preview redacts secret before truncating and preserves valid UTF-8.
	mdPreview, err := execs.PreviewArtifact(ctx, ArtifactPreviewRequest{
		RunID: runID, StepID: "produce", AttemptID: "att-1", Name: "doc", MaxBytes: 34,
	})
	check(t, err)
	if mdPreview.Format != "markdown" || mdPreview.Binary || !mdPreview.Truncated {
		t.Fatalf("unexpected markdown preview: %+v", mdPreview)
	}
	if strings.Contains(mdPreview.Content, secret) || strings.Contains(mdPreview.Content, "VELA_ARTIFACT") {
		t.Fatalf("secret leaked across truncation boundary: %q", mdPreview.Content)
	}
	if !utf8.ValidString(mdPreview.Content) {
		t.Fatalf("truncated preview broke UTF-8: %q", mdPreview.Content)
	}
	if mdPreview.Path == "" {
		t.Fatal("expected verified artifact path")
	}

	// JSON, YAML, and HTML-as-text format detection.
	jsonPreview, err := execs.PreviewArtifact(ctx, ArtifactPreviewRequest{
		RunID: runID, StepID: "produce", AttemptID: "att-1", Name: "cfg",
	})
	check(t, err)
	if jsonPreview.Format != "json" || strings.Contains(jsonPreview.Content, secret) || !strings.Contains(jsonPreview.Content, "[REDACTED]") {
		t.Fatalf("unexpected json preview: %+v", jsonPreview)
	}

	yamlPreview, err := execs.PreviewArtifact(ctx, ArtifactPreviewRequest{
		RunID: runID, StepID: "produce", AttemptID: "att-1", Name: "spec",
	})
	check(t, err)
	if yamlPreview.Format != "yaml" || !strings.Contains(yamlPreview.Content, "name: demo") {
		t.Fatalf("unexpected yaml preview: %+v", yamlPreview)
	}

	htmlPreview, err := execs.PreviewArtifact(ctx, ArtifactPreviewRequest{
		RunID: runID, StepID: "produce", AttemptID: "att-1", Name: "raw",
	})
	check(t, err)
	if htmlPreview.Format != "text" {
		t.Fatalf("expected html artifact to preview strictly as text, got %q", htmlPreview.Format)
	}

	// Binary artifact refuses content preview.
	binPreview, err := execs.PreviewArtifact(ctx, ArtifactPreviewRequest{
		RunID: runID, StepID: "produce", AttemptID: "att-1", Name: "bin",
	})
	check(t, err)
	if !binPreview.Binary || binPreview.Format != "binary" || binPreview.Content != "" {
		t.Fatalf("expected binary refusal, got %+v", binPreview)
	}

	// Tampering with stored file fails SHA-256 verification.
	check(t, os.WriteFile(mdPreview.Path, []byte("tampered"), 0600))
	if _, err := execs.PreviewArtifact(ctx, ArtifactPreviewRequest{
		RunID: runID, StepID: "produce", AttemptID: "att-1", Name: "doc",
	}); err == nil {
		t.Fatal("expected tampered artifact preview to fail integrity check")
	}
}

func TestGetResolvedStepInputsRedactsAndShowsPendingOrResolvedOutputs(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	workspace := t.TempDir()

	db, err := storage.Open(ctx, filepath.Join(dir, "inputs.db"))
	check(t, err)
	t.Cleanup(func() { db.Close() })

	const secret = "VELA_INPUT_SECRET_314"
	m := New(db, secret)
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	execs := NewExecutions(m, store, events.NewHub(events.HubConfig{}))
	t.Cleanup(func() { ShutdownExecutions(execs) })

	def := workflow.Definition{
		Version: 1,
		Name:    "ResolvedFlow",
		Inputs:  map[string]workflow.Input{"task": {Type: "string", Required: true}},
		Steps: []workflow.Step{
			{
				ID:         "plan",
				Type:       workflow.Command,
				Executable: "/bin/echo",
				Args:       []string{"{{ inputs.task }}"},
				Outputs: map[string]workflow.Output{
					"plan": {Source: workflow.Stdout, Filename: "plan.md", Required: true},
				},
			},
			{
				ID:     "implement",
				Type:   workflow.Agent,
				Agent:  "codex",
				Prompt: "Task: {{ inputs.task }}\nPlan: {{ steps.plan.outputs.plan.content }}",
			},
		},
	}
	ver := storage.WorkflowVersion{ID: "v-inputs", WorkflowID: "wf-inputs", Definition: def}
	check(t, db.SaveWorkflowVersion(ctx, ver))

	runID := "run-inputs-1"
	_, err = db.CreateRunSnapshot(ctx, runID, ver.ID, workspace, workflow.NonsecretInputs{"task": "ship " + secret})
	check(t, err)
	_, err = db.StartRun(ctx, runID)
	check(t, err)

	// Before plan completes, implement shows pending output and redacted inputs.
	before, err := execs.GetResolvedStepInputs(ctx, runID, "implement")
	check(t, err)
	if strings.Contains(before.Inputs["task"], secret) || !strings.Contains(before.Inputs["task"], "[REDACTED]") {
		t.Fatalf("expected redacted run input, got %+v", before.Inputs)
	}
	if len(before.Pending) != 1 || before.Pending[0] != "plan.plan" {
		t.Fatalf("expected pending plan.plan output, got %+v", before.Pending)
	}
	if strings.Contains(before.Prompt, secret) || !strings.Contains(before.Prompt, "[Pending output plan.plan]") {
		t.Fatalf("unexpected pending prompt: %q", before.Prompt)
	}

	// Publish plan artifact containing the secret and verify downstream resolution redacts it.
	key := executor.AttemptKey{RunID: runID, StepID: "plan", AttemptID: "a1"}
	check(t, db.BeginAttempt(ctx, key))
	cap, err := store.Begin(executor.Attempt{Key: key, Workspace: workspace}, def.Steps[0].Outputs)
	check(t, err)
	t.Cleanup(func() { cap.Close() })
	published, err := cap.Publish(artifacts.Input{Stdout: artifacts.Text{Value: "step plan with " + secret}})
	check(t, err)
	check(t, db.FinishAttempt(ctx, key, storage.Completed, nil, published))

	after, err := execs.GetResolvedStepInputs(ctx, runID, "implement")
	check(t, err)
	if len(after.Pending) != 0 {
		t.Fatalf("expected no pending outputs after plan completed, got %+v", after.Pending)
	}
	if strings.Contains(after.Prompt, secret) || !strings.Contains(after.Prompt, "step plan with [REDACTED]") {
		t.Fatalf("unexpected resolved prompt: %q", after.Prompt)
	}

	cmdInputs, err := execs.GetResolvedStepInputs(ctx, runID, "plan")
	check(t, err)
	if cmdInputs.Executable != "/bin/echo" || len(cmdInputs.Args) != 1 || strings.Contains(cmdInputs.Args[0], secret) || !strings.Contains(cmdInputs.Args[0], "[REDACTED]") {
		t.Fatalf("unexpected command resolved inputs: %+v", cmdInputs)
	}
}

func TestGetResolvedStepInputsCapsOversizedAndBlocksBinaryArtifacts(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	workspace := t.TempDir()

	db, err := storage.Open(ctx, filepath.Join(dir, "inputs-cap.db"))
	check(t, err)
	t.Cleanup(func() { db.Close() })

	const secret = "VELA_CAP_SECRET_999"
	m := New(db, secret)
	store, err := artifacts.Open(dir, 1<<20)
	check(t, err)
	t.Cleanup(func() { store.Close() })
	execs := NewExecutions(m, store, events.NewHub(events.HubConfig{}))
	t.Cleanup(func() { ShutdownExecutions(execs) })

	def := workflow.Definition{
		Version: 1,
		Name:    "CappedInputs",
		Steps: []workflow.Step{
			{
				ID:         "produce",
				Type:       workflow.Command,
				Executable: "/usr/bin/true",
				Outputs: map[string]workflow.Output{
					"big": {Source: workflow.File, Path: "big.txt", Filename: "big.txt", Required: true},
					"bin": {Source: workflow.File, Path: "blob.bin", Filename: "blob.bin", Required: true},
				},
			},
			{
				ID:     "consume_big",
				Type:   workflow.Agent,
				Agent:  "codex",
				Prompt: "Data: {{ steps.produce.outputs.big.content }}",
			},
			{
				ID:     "consume_bin",
				Type:   workflow.Agent,
				Agent:  "codex",
				Prompt: "Binary: {{ steps.produce.outputs.bin.content }}",
			},
		},
	}
	ver := storage.WorkflowVersion{ID: "v-cap", WorkflowID: "wf-cap", Definition: def}
	check(t, db.SaveWorkflowVersion(ctx, ver))

	runID := "run-cap-1"
	_, err = db.CreateRunSnapshot(ctx, runID, ver.ID, workspace, nil)
	check(t, err)
	_, err = db.StartRun(ctx, runID)
	check(t, err)
	key := executor.AttemptKey{RunID: runID, StepID: "produce", AttemptID: "a1"}
	check(t, db.BeginAttempt(ctx, key))

	cap, err := store.Begin(executor.Attempt{Key: key, Workspace: workspace}, def.Steps[0].Outputs)
	check(t, err)
	t.Cleanup(func() { cap.Close() })

	// Place secret straddling the 256 KiB preview cap so redaction must run before truncation.
	bigContent := strings.Repeat("a", defaultArtifactPreviewMaxBytes-8) + secret + strings.Repeat("b", 1024)
	check(t, os.WriteFile(filepath.Join(workspace, "big.txt"), []byte(bigContent), 0600))
	check(t, os.WriteFile(filepath.Join(workspace, "blob.bin"), []byte{0x89, 0x50, 0x00, 0xff}, 0600))

	published, err := cap.Publish(artifacts.Input{})
	check(t, err)
	check(t, db.FinishAttempt(ctx, key, storage.Completed, nil, published))

	bigRes, err := execs.GetResolvedStepInputs(ctx, runID, "consume_big")
	check(t, err)
	if !bigRes.Truncated {
		t.Fatal("expected oversized resolved prompt to be marked truncated")
	}
	if len(bigRes.Prompt) > defaultArtifactPreviewMaxBytes {
		t.Fatalf("expected prompt capped at %d bytes, got %d", defaultArtifactPreviewMaxBytes, len(bigRes.Prompt))
	}
	if strings.Contains(bigRes.Prompt, secret) || strings.Contains(bigRes.Prompt, "VELA_CAP") {
		t.Fatalf("secret leaked across preview cap: %q", bigRes.Prompt[max(0, len(bigRes.Prompt)-64):])
	}
	if !utf8.ValidString(bigRes.Prompt) {
		t.Fatal("truncated resolved prompt broke UTF-8")
	}

	binRes, err := execs.GetResolvedStepInputs(ctx, runID, "consume_bin")
	check(t, err)
	if !strings.Contains(binRes.Prompt, "[Binary output produce.bin]") {
		t.Fatalf("expected binary output placeholder, got %q", binRes.Prompt)
	}
}

func TestSaveAttemptLogsAndArtifactDialogCancelAndWriteErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	const secret = "VELA_SAVE_SECRET_808"
	t.Setenv("VELA_SAVE_SECRET", secret)
	source := `version: 1
name: SaveFlow
inputs:
  task: {type: string, required: true}
steps:
  - id: emit
    type: command
    executable: /bin/sh
    args: ["-c", "echo \"saved line $VELA_SAVE_SECRET\""]
    outputs:
      out: {source: stdout, filename: out.txt, required: true}
`
	r, execs, req := executionFixture(t, source, events.HubConfig{}, secret)
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	res, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	detail := waitRunSettled(t, ctx, r, execs, res.ID)
	attemptID := detail.Steps[0].Attempts[0].ID

	// Without a save dialog attached, SaveAttemptLogs fails cleanly.
	if _, err := execs.SaveAttemptLogs(ctx, LogExportRequest{
		RunID: res.ID, StepID: "emit", AttemptID: attemptID,
	}); !errors.Is(err, errSaveUnavailable) {
		t.Fatalf("expected errSaveUnavailable, got %v", err)
	}

	// User cancels the native save dialog (empty path, nil error).
	var gotSuggested string
	AttachSaveDialog(execs, func(_ context.Context, filename string) (string, error) {
		gotSuggested = filename
		return "", nil
	})
	cancelled, err := execs.SaveAttemptLogs(ctx, LogExportRequest{
		RunID: res.ID, StepID: "emit", AttemptID: attemptID,
	})
	check(t, err)
	if !cancelled.Cancelled || cancelled.Saved || !strings.HasSuffix(gotSuggested, ".log") {
		t.Fatalf("unexpected cancel result: %+v suggested=%q", cancelled, gotSuggested)
	}

	// Native save dialog returns an error.
	AttachSaveDialog(execs, func(context.Context, string) (string, error) {
		return "", errors.New("dialog failed")
	})
	if _, err := execs.SaveAttemptLogs(ctx, LogExportRequest{
		RunID: res.ID, StepID: "emit", AttemptID: attemptID,
	}); !errors.Is(err, errSaveDialog) {
		t.Fatalf("expected errSaveDialog, got %v", err)
	}

	// Write failure when destination directory does not exist.
	AttachSaveDialog(execs, func(context.Context, string) (string, error) {
		return filepath.Join(t.TempDir(), "missing-subdir", "out.log"), nil
	})
	if _, err := execs.SaveAttemptLogs(ctx, LogExportRequest{
		RunID: res.ID, StepID: "emit", AttemptID: attemptID,
	}); !errors.Is(err, errSaveWrite) {
		t.Fatalf("expected errSaveWrite for missing parent dir, got %v", err)
	}

	// Refuse writing over a symlink destination.
	symDir := t.TempDir()
	realTarget := filepath.Join(symDir, "target.log")
	check(t, os.WriteFile(realTarget, []byte("original"), 0600))
	symPath := filepath.Join(symDir, "link.log")
	check(t, os.Symlink(realTarget, symPath))
	AttachSaveDialog(execs, func(context.Context, string) (string, error) {
		return symPath, nil
	})
	if _, err := execs.SaveAttemptLogs(ctx, LogExportRequest{
		RunID: res.ID, StepID: "emit", AttemptID: attemptID,
	}); !errors.Is(err, errSaveWrite) {
		t.Fatalf("expected errSaveWrite for symlink destination, got %v", err)
	}

	// Successful save writes redacted logs to chosen path.
	outDir := t.TempDir()
	logDest := filepath.Join(outDir, "exported.log")
	AttachSaveDialog(execs, func(context.Context, string) (string, error) {
		return logDest, nil
	})
	savedLog, err := execs.SaveAttemptLogs(ctx, LogExportRequest{
		RunID: res.ID, StepID: "emit", AttemptID: attemptID,
	})
	check(t, err)
	if !savedLog.Saved || savedLog.Cancelled || savedLog.LineCount < 1 || savedLog.Filename != "exported.log" {
		t.Fatalf("unexpected saved log result: %+v", savedLog)
	}
	rawLog, err := os.ReadFile(logDest)
	check(t, err)
	if strings.Contains(string(rawLog), secret) || !strings.Contains(string(rawLog), "[REDACTED]") {
		t.Fatalf("expected redacted saved log file, got %q", string(rawLog))
	}

	// Successful artifact save writes redacted verified artifact content.
	artDest := filepath.Join(outDir, "saved-out.txt")
	AttachSaveDialog(execs, func(_ context.Context, filename string) (string, error) {
		gotSuggested = filename
		return artDest, nil
	})
	savedArt, err := execs.SaveArtifact(ctx, ArtifactPreviewRequest{
		RunID: res.ID, StepID: "emit", AttemptID: attemptID, Name: "out",
	})
	check(t, err)
	if !savedArt.Saved || savedArt.Cancelled || gotSuggested != "out.txt" {
		t.Fatalf("unexpected saved artifact result: %+v suggested=%q", savedArt, gotSuggested)
	}
	rawArt, err := os.ReadFile(artDest)
	check(t, err)
	if strings.Contains(string(rawArt), secret) || !strings.Contains(string(rawArt), "[REDACTED]") {
		t.Fatalf("expected redacted saved artifact file, got %q", string(rawArt))
	}
}
