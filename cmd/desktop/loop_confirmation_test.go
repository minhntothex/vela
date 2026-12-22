package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/storage"
)

// A copy of the published loop example.
const loopExample = `version: 1
name: Implement and review
inputs:
  ticket: {type: string, required: true}
steps:
  - id: plan
    type: agent
    agent: codex
    prompt: |
      Inspect the project and make a testable plan for this request.
      {{ inputs.ticket }}
    outputs:
      plan: {source: final_response, filename: plan.md, required: true}
  - id: implement
    type: agent
    agent: codex
    timeout: 30m
    prompt: |
      Implement this plan. Fix every open Critical and Required finding from the
      previous review, if there is one. Leave smaller findings for later.
      Plan: {{ steps.plan.outputs.plan.content }}
      Previous review: {{ previous.review.outputs.report.content }}
  - id: test
    type: command
    executable: go
    args: [test, ./...]
    timeout: 10m
    accepted_exit_codes: [0, 1]
    outputs:
      results: {source: stdout, filename: tests.txt, required: true}
  - id: changes
    type: command
    executable: sh
    args:
      - -c
      - |
        # A copy of the index shows new files without changing yours.
        index=$(mktemp "${TMPDIR:-/tmp}/vela-index.XXXXXX") || exit 1
        cp "$(git rev-parse --git-path index)" "$index" || { rm -f "$index"; exit 1; }
        export GIT_INDEX_FILE="$index"
        git add -N . && echo Changes: && git status --short && git diff HEAD
        result=$?; rm -f "$index"; exit $result
    timeout: 1m
    outputs:
      diff: {source: stdout, filename: changes.diff, required: true}
  - id: review
    type: agent
    agent: claude
    timeout: 15m
    prompt_file: prompts/review.md
    outputs:
      report: {source: final_response, filename: review.md, required: true}
      verdict: {source: final_line, filename: verdict.txt, required: true, values: [CHANGES, MINOR, PASS]}
  - id: polish
    type: agent
    agent: codex
    when: [{ref: steps.review.outputs.verdict.content, test: equals, value: MINOR}]
    timeout: 15m
    prompt: |
      Fix each Consider and Optional finding, or decline it with a reason.
      {{ steps.review.outputs.report.content }}
    outputs:
      answers: {source: final_response, filename: polish.md, required: true}
  - id: final_test
    type: command
    executable: go
    args: [test, ./...]
    when: [{ref: steps.review.outputs.verdict.content, test: equals, value: MINOR}]
    timeout: 15m
loops:
  - id: fix_rounds
    first: implement
    last: review
    until: {output: verdict, not_equals: CHANGES}
    max_rounds: 5
`

func TestLoopExampleConfirmation(t *testing.T) {
	ctx := t.Context()
	long := strings.Repeat("a-long-directory-name/", 8)
	bin, root := filepath.Join(t.TempDir(), long), filepath.Join(t.TempDir(), long)
	for _, dir := range []string{bin, filepath.Join(root, "prompts")} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"claude", "codex", "go", "sh"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "prompts", "review.md"), []byte("Review the changes.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	t.Setenv("HOME", t.TempDir())

	state := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(state, "vela.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	store, err := artifacts.Open(state, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	m := app.NewDesktop(db)
	// Only a text over the limit reaches confirmRun: under it, the dialog opens.
	runs := app.NewRuns(m, store, func(ctx context.Context, review app.Review, preview app.RunPreview, start bool) bool {
		return !start || confirmRun(ctx, review, preview, start)
	})
	t.Cleanup(func() { app.ShutdownRuns(runs) })
	project, err := m.SaveProject(ctx, storage.Project{Name: "Example", Root: root})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SelectProject(ctx, project.ID); err != nil {
		t.Fatal(err)
	}

	preview := func(source string) (app.Review, app.RunPreview) {
		t.Helper()
		w, err := m.ImportWorkflow(ctx, source)
		if err != nil {
			t.Fatal(err)
		}
		review, err := m.ReviewWorkflow(ctx, project.ID, w.ID)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.ConfirmWorkflow(ctx, project.ID, w.ID, w.VersionID, review.Digest); err != nil {
			t.Fatal(err)
		}
		out, err := runs.PreviewRun(ctx, app.RunRequest{ProjectID: project.ID, WorkflowID: w.ID, VersionID: w.VersionID, Digest: review.Digest, Inputs: map[string]string{"ticket": "sample"}})
		if err != nil {
			t.Fatal(err)
		}
		return review, out
	}

	for _, rounds := range []int{5, 10} {
		t.Run(strconv.Itoa(rounds)+" rounds", func(t *testing.T) {
			review, shown := preview(strings.Replace(loopExample, "max_rounds: 5", "max_rounds: "+strconv.Itoa(rounds), 1))
			message := confirmMessage(review, shown, true)
			t.Logf("confirmation is %d bytes", len(message))
			if len(message) > 8192 {
				t.Fatalf("confirmation is %d bytes", len(message))
			}
			commands := 0
			for _, row := range shown.Steps {
				if row.Executable == "" {
					continue
				}
				commands++
				argv, err := json.Marshal(append([]string{row.Executable}, row.Args...))
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(message, row.Policy+" "+string(argv)) || !strings.Contains(row.Executable, long) {
					t.Fatalf("%s is not visible:\n%s", row.ID, message)
				}
			}
			if commands != 4*rounds+3 || !strings.Contains(shown.Workspace, strings.TrimSuffix(long, "/")) || !strings.Contains(message, review.Workspace) {
				t.Fatalf("%d commands in %q", commands, shown.Workspace)
			}
			numbers := make([]string, rounds)
			for i := range numbers {
				numbers[i] = strconv.Itoa(i + 1)
			}
			for _, id := range []string{"implement", "test", "changes", "review"} {
				if line := "\n" + id + " · rounds " + strings.Join(numbers, ",") + " · "; strings.Count(message, line) != 1 {
					t.Fatalf("%s is not shown once:\n%s", id, message)
				}
			}

			i := slices.IndexFunc(shown.Steps, func(row app.StepPreview) bool { return row.ID == "test-r3" })
			shown.Steps[i].Args = append(slices.Clone(shown.Steps[i].Args), "-run=Changed")
			message = confirmMessage(review, shown, true)
			others := slices.Delete(numbers, 2, 3)
			if !strings.Contains(message, "\ntest · rounds 3 · ") || !strings.Contains(message, "\ntest · rounds "+strings.Join(others, ",")+" · ") || !strings.Contains(message, `"-run=Changed"]`) {
				t.Fatalf("the differing round is hidden:\n%s", message)
			}
		})
	}

	t.Run("over the limit", func(t *testing.T) {
		source := strings.Replace(loopExample, "args: [test, ./...]", "args: [test, "+strings.Repeat("x", 9000)+"]", 1)
		_, shown := preview(source)
		_, err := runs.StartRun(ctx, shown.Token)
		if err == nil || err.Error() != "The run has too much to show in one confirmation. Shorten arguments or split the workflow." {
			t.Fatalf("start: %v", err)
		}
	})
}
