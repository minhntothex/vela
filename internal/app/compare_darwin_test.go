package app

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/engine"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestMatchSteps(t *testing.T) {
	// "id" is a command step; "id:agent" sets the kind, "id@2" a loop round.
	steps := func(specs string) (out []storage.StepDetail) {
		for _, spec := range strings.Fields(specs) {
			step := storage.StepDetail{Kind: "command"}
			if id, kind, ok := strings.Cut(spec, ":"); ok {
				spec, step.Kind = id, kind
			}
			step.StepID, step.SourceID = spec, spec
			if id, round, ok := strings.Cut(spec, "@"); ok {
				step.SourceID, step.Loop, step.Round = id, "fix", int(round[0]-'0')
			}
			if spec == "limit" {
				step.SourceID, step.Loop, step.Limit, step.Kind = "", "fix", true, "loop_limit"
			}
			out = append(out, step)
		}
		return out
	}
	for _, test := range []struct {
		name, earlier, later, want string
		reordered                  bool
	}{
		{"inserted", "a b", "a x b", "a +x b", false},
		{"inserted first", "a", "x y a", "+x +y a", false},
		{"removed", "a b c", "a c", "a -b c", false},
		{"inserted and removed", "a b", "a c", "a +c -b", false},
		{"reordered", "a b c", "b a c", "a b c", true},
		{"later-only follows its own predecessor", "a b", "b x a", "a b +x", true},
		{"kind changed", "p a", "p a:agent", "p +a -a", false},
		{"more rounds", "a@1 a@2 limit z", "a@1 a@2 a@3 limit z", "a@1 a@2 +a@3 limit z", false},
		{"fewer rounds", "a@1 a@2 a@3 limit", "a@1 limit", "a@1 -a@2 -a@3 limit", false},
	} {
		pairs, reordered := matchSteps(steps(test.earlier), steps(test.later))
		var got []string
		for _, pair := range pairs {
			switch {
			case pair.earlier == nil:
				got = append(got, "+"+pair.later.StepID)
			case pair.later == nil:
				got = append(got, "-"+pair.earlier.StepID)
			default:
				got = append(got, pair.earlier.StepID)
			}
		}
		if strings.Join(got, " ") != test.want || reordered != test.reordered {
			t.Errorf("%s: %q, reordered %v", test.name, got, reordered)
		}
	}
}

func (a *recordedApp) rows(t *testing.T, earlier, later string) RunComparison {
	t.Helper()
	got, err := a.execs.CompareRuns(t.Context(), earlier, later)
	check(t, err)
	return got
}

func (a *recordedApp) content(t *testing.T, earlier, later, stepID string) StepComparison {
	t.Helper()
	got, err := a.execs.CompareStep(t.Context(), CompareStepRequest{EarlierRunID: earlier, LaterRunID: later, EarlierStepID: stepID, LaterStepID: stepID})
	check(t, err)
	return got
}

// state is everything a comparison must leave as it was.
func (a *recordedApp) state(t *testing.T) string {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(a.dir, "recorded.db"))
	check(t, err)
	defer db.Close()
	var out strings.Builder
	column := func(query string) (values []string) {
		rows, err := db.QueryContext(t.Context(), query)
		check(t, err)
		defer rows.Close()
		for rows.Next() {
			var value string
			check(t, rows.Scan(&value))
			values = append(values, value)
		}
		check(t, rows.Err())
		return values
	}
	for _, table := range column("SELECT name FROM sqlite_master WHERE type='table' ORDER BY name") {
		rows, err := db.QueryContext(t.Context(), `SELECT * FROM "`+table+`"`)
		check(t, err)
		columns, err := rows.Columns()
		check(t, err)
		for rows.Next() {
			values := make([]any, len(columns))
			for i := range values {
				values[i] = new(any)
			}
			check(t, rows.Scan(values...))
			fmt.Fprint(&out, table)
			for _, value := range values {
				fmt.Fprintf(&out, "|%v", *value.(*any))
			}
			out.WriteByte('\n')
		}
		check(t, rows.Err())
		rows.Close()
	}
	check(t, filepath.WalkDir(filepath.Join(a.dir, "runs"), func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(&out, "%s %x %v %v\n", path, sha256.Sum256(data), info.Mode(), info.ModTime())
		return nil
	}))
	return out.String()
}

func item(t *testing.T, items []ComparedItem, name string) ComparedItem {
	t.Helper()
	i := slices.IndexFunc(items, func(c ComparedItem) bool { return c.Name == name })
	if i < 0 {
		t.Fatalf("no item %q", name)
	}
	return items[i]
}

func expectResult(t *testing.T, label string, got Comparison, result ComparisonResult, earlier, later ComparisonReason) {
	t.Helper()
	if want := (Comparison{Result: result, EarlierReason: earlier, LaterReason: later}); got != want {
		t.Errorf("%s: got %+v, want %+v", label, got, want)
	}
}

func TestCompareStepContent(t *testing.T) {
	a := newRecordedApp(t, "swordfish-one", "swordfish-two")
	b := "b"
	made := shellStep("made", `if [ "$1" = a ]; then t=one; k=swordfish-one; echo yes > opt; else t=two; k=swordfish-two; fi
printf 'equal\n' > same
head -c 262200 /dev/zero | tr '\000' x > cut
{ cat cut; printf %s "$t"; } > past
printf 'key=%s\n' "$k" > secret
printf '\000%s' "$t" > bin
printf '\000same' > blob
printf 'first\n%s\n' "$t" > plain`, map[string]workflow.Output{
		"same": fileOutput("same"), "cut": fileOutput("cut"), "past": fileOutput("past"), "secret": fileOutput("secret"),
		"bin": fileOutput("bin"), "blob": fileOutput("blob"), "plain": fileOutput("plain"), "opt": {Source: workflow.File, Path: "opt", Filename: "opt"},
	}, "{{ inputs.task }}")
	maybe := shellStep("maybe", "echo ran", stdoutOutput("out"))
	maybe.When = []workflow.Condition{{Ref: "inputs.task", Test: "not_equals", Value: &b}}
	agent := func(id, prompt string) workflow.Step {
		return workflow.Step{ID: id, Type: workflow.Agent, Agent: "claude", Prompt: prompt}
	}
	content := func(name string) string { return "{{ steps.made.outputs." + name + ".content }}" }
	a.context = map[string]string{"notes": "notes.md"}
	a.version(t, "v", "wf",
		made, maybe,
		agent("say_same", "Same: "+content("same")),
		agent("say_cut", content("cut")),
		agent("say_past", content("past")),
		agent("say_secret", content("secret")),
		agent("say_plain", content("plain")),
		agent("say_path", "Read {{ steps.made.outputs.plain.path }} now"),
		shellStep("run_args", "true", nil, "{{ steps.made.outputs.same.content }}", "{{ steps.made.outputs.secret.content }}", "{{ steps.made.outputs.plain.content }}", "{{ steps.made.outputs.plain.path }}"),
		shellStep("run_context", "true", nil, "{{ project.context.notes }}"),
		shellStep("run_bin", "true", nil, "{{ steps.made.outputs.bin.content }}"),
		shellStep("after", "true", stdoutOutput("out")),
	)
	a.run(t, "one", "v", "a")
	a.run(t, "two", "v", "b")
	before := a.state(t)

	overview := a.rows(t, "one", "two")
	if overview.Earlier.RunID != "one" || overview.Later.RunID != "two" || !overview.SameVersion || overview.Reordered || overview.Earlier.ElapsedMS == nil {
		t.Fatalf("overview %+v", overview)
	}
	expectResult(t, "task", item(t, overview.Inputs, "task").Comparison, ComparisonDifferent, "", "")
	if row := overview.Steps[0]; row.Match != MatchBoth || row.Earlier.Status != storage.Completed || row.Earlier.Reused ||
		len(row.Earlier.Attempts) != 1 || row.Earlier.Attempts[0].DurationMS == nil || row.Profile != nil {
		t.Fatalf("command row %+v %+v", row, row.Earlier)
	}
	// Neither run recorded its agents, as a run of an earlier version did not.
	say := overview.Steps[2]
	if say.Earlier.Agent == nil || say.Earlier.Agent.Profile != ProfileNotRecorded || say.Earlier.Agent.Agent != "claude" {
		t.Fatalf("agent row %+v", say.Earlier.Agent)
	}
	for _, setting := range []*Comparison{say.Profile, say.Model, say.Effort} {
		expectResult(t, "setting", *setting, ComparisonUnknown, ReasonNotRecorded, ReasonNotRecorded)
	}

	outputs := a.content(t, "one", "two", "made").Outputs
	for name, want := range map[string]ComparisonResult{
		"same": ComparisonSame, "cut": ComparisonSame, "past": ComparisonHidden, "secret": ComparisonHidden,
		"bin": ComparisonDifferent, "blob": ComparisonSame, "plain": ComparisonDifferent,
	} {
		expectResult(t, name, item(t, outputs, name).Comparison, want, "", "")
	}
	expectResult(t, "opt", item(t, outputs, "opt").Comparison, ComparisonUnknown, "", ReasonNoOutput)
	if got := item(t, outputs, "opt"); got.EarlierText != "yes\n" || got.Lines != nil {
		t.Fatalf("known side %+v", got)
	}
	if got := item(t, outputs, "cut"); !got.EarlierTruncated || !got.LaterTruncated || len(got.Lines) != 1 || got.Lines[0].Op != LineSame {
		t.Fatalf("cut output %v %v %d", got.EarlierTruncated, got.LaterTruncated, len(got.Lines))
	}
	if got := item(t, outputs, "bin"); !got.EarlierBinary || !got.LaterBinary || got.Lines != nil || got.EarlierText+got.LaterText != "" {
		t.Fatalf("binary output %+v", got)
	}
	want := []LineBlock{{LineSame, []string{"first\n"}}, {LineRemoved, []string{"one\n"}}, {LineAdded, []string{"two\n"}}}
	if got := item(t, outputs, "plain").Lines; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("lines %+v", got)
	}

	for stepID, result := range map[string]ComparisonResult{
		"say_same": ComparisonSame, "say_cut": ComparisonSame, "say_past": ComparisonHidden,
		"say_secret": ComparisonHidden, "say_plain": ComparisonDifferent, "say_path": ComparisonSame,
	} {
		got := a.content(t, "one", "two", stepID)
		expectResult(t, stepID, got.Prompt.Comparison, result, "", "")
		raw, err := json.Marshal(got)
		check(t, err)
		if strings.Contains(string(raw), "swordfish") {
			t.Fatalf("%s leaked a secret", stepID)
		}
	}
	path := a.content(t, "one", "two", "say_path").Prompt
	if fmt.Sprint(path.Lines) != fmt.Sprint([]LineBlock{{LineSame, []string{"Read [path of made.plain] now"}}}) {
		t.Fatalf("path label %+v", path.Lines)
	}

	args := a.content(t, "one", "two", "run_args")
	expectResult(t, "executable", args.Executable.Comparison, ComparisonSame, "", "")
	wantArgs := []ComparisonResult{ComparisonSame, ComparisonSame, ComparisonSame, ComparisonSame, ComparisonHidden, ComparisonDifferent, ComparisonSame}
	if len(args.Args) != len(wantArgs) {
		t.Fatalf("args %+v", args.Args)
	}
	for i, result := range wantArgs {
		expectResult(t, fmt.Sprint("arg ", i), args.Args[i].Comparison, result, "", "")
	}
	raw, err := json.Marshal(a.content(t, "one", "two", "made"))
	check(t, err)
	if strings.Contains(string(raw), "swordfish") {
		t.Fatal("outputs or arguments leaked a secret")
	}

	skipped := a.content(t, "one", "two", "maybe")
	expectResult(t, "skipped output", item(t, skipped.Outputs, "out").Comparison, ComparisonUnknown, "", ReasonSkipped)
	expectResult(t, "skipped arg", skipped.Args[1].Comparison, ComparisonUnknown, "", ReasonSkipped)
	rebuild := a.content(t, "one", "two", "run_context")
	expectResult(t, "context", rebuild.Args[len(rebuild.Args)-1].Comparison, ComparisonUnknown, ReasonCannotRebuild, ReasonCannotRebuild)
	expectResult(t, "context executable", rebuild.Executable.Comparison, ComparisonSame, "", "")
	never := a.content(t, "one", "two", "after")
	expectResult(t, "never started", item(t, never.Outputs, "out").Comparison, ComparisonUnknown, ReasonNeverStarted, ReasonNeverStarted)
	expectResult(t, "never started executable", never.Executable.Comparison, ComparisonUnknown, ReasonNeverStarted, ReasonNeverStarted)

	// Naming the later run first changes nothing but the caller's order.
	reversed := a.content(t, "two", "one", "maybe")
	if reversed.EarlierRunID != "one" || reversed.LaterRunID != "two" {
		t.Fatalf("sides %s %s", reversed.EarlierRunID, reversed.LaterRunID)
	}
	if got := a.rows(t, "two", "one"); got.Earlier.RunID != "one" || got.Later.RunID != "two" {
		t.Fatalf("sides %+v %+v", got.Earlier, got.Later)
	}
	if after := a.state(t); after != before {
		t.Fatal("a comparison changed the database or the artifacts")
	}

	// An altered and a missing file are never the same, whatever the record says.
	check(t, os.WriteFile(a.file(t, "two", "made", "same"), []byte("other\n"), 0600))
	check(t, os.Remove(a.file(t, "two", "made", "cut")))
	damaged := a.state(t)
	outputs = a.content(t, "one", "two", "made").Outputs
	for _, name := range []string{"same", "cut"} {
		expectResult(t, "damaged "+name, item(t, outputs, name).Comparison, ComparisonUnknown, "", ReasonFileUnavailable)
		expectResult(t, "damaged prompt "+name, a.content(t, "one", "two", "say_"+name).Prompt.Comparison, ComparisonUnknown, "", ReasonFileUnavailable)
	}
	check(t, os.WriteFile(a.file(t, "two", "made", "plain"), []byte("other\n"), 0600))
	expectResult(t, "damaged path", a.content(t, "one", "two", "say_path").Prompt.Comparison, ComparisonUnknown, "", ReasonFileUnavailable)
	if a.state(t) == damaged {
		t.Fatal("state does not see artifact changes")
	}
}

func TestCompareVersionsAndRefusals(t *testing.T) {
	a := newRecordedApp(t, "swordfish-one", "swordfish-two")
	step := func(id string) workflow.Step { return shellStep(id, "echo "+id, stdoutOutput("out")) }
	a.version(t, "v1", "wf", step("first"), step("gone"), step("last"))
	a.version(t, "v2", "wf", step("first"), step("new"), step("last"))
	a.version(t, "other", "wf-other", step("first"))
	a.run(t, "one", "v1", "swordfish-one")
	a.run(t, "two", "v2", "swordfish-two")
	foreign := a.run(t, "foreign", "other", "x").Steps[0].Attempts[0].ID

	got := a.rows(t, "one", "two")
	var rows []string
	for _, row := range got.Steps {
		rows = append(rows, row.SourceID+" "+string(row.Match))
	}
	if want := "first both,new only_later,gone only_earlier,last both"; strings.Join(rows, ",") != want || got.SameVersion {
		t.Fatalf("rows %q, same version %v", rows, got.SameVersion)
	}
	expectResult(t, "secret input", item(t, got.Inputs, "task").Comparison, ComparisonHidden, "", "")

	ctx := t.Context()
	added, err := a.execs.CompareStep(ctx, CompareStepRequest{EarlierRunID: "one", LaterRunID: "two", LaterStepID: "new"})
	check(t, err)
	out := item(t, added.Outputs, "out")
	if out.Match != MatchOnlyLater || out.Comparison.Result != ComparisonDifferent ||
		fmt.Sprint(out.Lines) != fmt.Sprint([]LineBlock{{LineAdded, []string{"new\n"}}}) {
		t.Fatalf("added step %+v", out)
	}

	for _, test := range []struct {
		earlier, later string
		want           error
	}{
		{"one", "one", errCompareSame},
		{"one", " one ", errCompareSame},
		{"one", "foreign", errCompareWorkflow},
		{"one", "missing", errStore},
		{"one", "", errInvalid},
	} {
		if _, err := a.execs.CompareRuns(ctx, test.earlier, test.later); !errors.Is(err, test.want) {
			t.Errorf("CompareRuns(%q, %q) = %v", test.earlier, test.later, err)
		}
	}
	for _, req := range []CompareStepRequest{
		{EarlierStepID: "gone", LaterStepID: "new"},
		{EarlierStepID: "first"},
		{EarlierStepID: "first", LaterStepID: "first", EarlierAttemptID: foreign},
		{LaterStepID: "new", EarlierAttemptID: foreign},
	} {
		req.EarlierRunID, req.LaterRunID = "one", "two"
		if _, err := a.execs.CompareStep(ctx, req); !errors.Is(err, errCompareStep) {
			t.Errorf("CompareStep(%+v) = %v", req, err)
		}
	}
}

// One run's long argument must not move where another run's argument is cut.
func TestCompareCutsEachArgumentOnItsOwn(t *testing.T) {
	a := newRecordedApp(t)
	a.version(t, "v", "wf",
		shellStep("made", `if [ "$1" = a ]; then n=200000; else n=10000; fi
head -c $n /dev/zero | tr '\000' x > varies; head -c 100000 /dev/zero | tr '\000' y > equal`,
			map[string]workflow.Output{"varies": fileOutput("varies"), "equal": fileOutput("equal")}, "{{ inputs.task }}"),
		shellStep("use", "true", nil, "{{ steps.made.outputs.varies.content }}", "{{ steps.made.outputs.equal.content }}"),
	)
	a.run(t, "one", "v", "a")
	a.run(t, "two", "v", "b")
	args := a.content(t, "one", "two", "use").Args
	last := args[len(args)-1]
	expectResult(t, "equal argument", last.Comparison, ComparisonSame, "", "")
	if len(last.Lines) != 1 || last.Lines[0].Op != LineSame || last.EarlierTruncated || last.LaterTruncated {
		t.Fatalf("equal argument: %d blocks, truncated %v %v", len(last.Lines), last.EarlierTruncated, last.LaterTruncated)
	}
}

func TestCompareFailedStepThatWasSkipped(t *testing.T) {
	a := newRecordedApp(t)
	a.version(t, "v", "wf", shellStep("fails", "exit 1", stdoutOutput("out")), shellStep("after", "true", nil))
	scheduler := engine.Scheduler{Snapshots: a.db, Artifacts: a.store, CheckSurvivors: a.noSurvivors}
	for _, runID := range []string{"one", "two"} {
		a.run(t, runID, "v", "go")
		checkpoint, err := a.db.LoadCheckpoint(t.Context(), runID)
		check(t, err)
		_, _ = scheduler.Retry(t.Context(), runID, "fails", checkpoint.LastSequence)
		checkpoint, err = a.db.LoadCheckpoint(t.Context(), runID)
		check(t, err)
		check(t, a.db.SkipStep(t.Context(), runID, "fails", checkpoint.LastSequence, func(string, string) bool { return true }))
	}
	row := a.rows(t, "one", "two").Steps[0]
	if row.Earlier.Status != storage.Skipped || len(row.Earlier.Attempts) != 2 {
		t.Fatalf("side %+v", row.Earlier)
	}
	first := row.Earlier.Attempts[0].ID
	got, err := a.execs.CompareStep(t.Context(), CompareStepRequest{
		EarlierRunID: "one", LaterRunID: "two", EarlierStepID: "fails", LaterStepID: "fails", EarlierAttemptID: first,
	})
	check(t, err)
	if got.EarlierAttemptID != first || got.LaterAttemptID != row.Later.Attempts[1].ID {
		t.Fatalf("attempts %q %q", got.EarlierAttemptID, got.LaterAttemptID)
	}
	expectResult(t, "script", got.Args[1].Comparison, ComparisonSame, "", "")
	expectResult(t, "output", item(t, got.Outputs, "out").Comparison, ComparisonUnknown, ReasonNoOutput, ReasonNoOutput)
}

func (a *recordedApp) rerun(t *testing.T, parent, child, stepID, feedback string, agents map[string]workflow.AgentRecord) {
	t.Helper()
	checkpoint, err := a.db.LoadCheckpoint(t.Context(), parent)
	check(t, err)
	scheduler := engine.Scheduler{
		Snapshots: a.db, Artifacts: a.store,
		Adapter:        func(_, _ string) executor.Adapter { return answeringAgent{answer: a.answer} },
		CheckSurvivors: a.noSurvivors,
	}
	_, err = scheduler.Rerun(t.Context(), storage.RerunRequest{
		ParentID: parent, RunID: child, StepID: stepID, Sequence: checkpoint.LastSequence, Feedback: feedback, Agents: agents,
	})
	check(t, err)
}

// A reused result keeps the feedback and the settings of the run that made it.
func TestCompareReusedResultFromAnEarlierRerun(t *testing.T) {
	a := newRecordedApp(t)
	a.answer = func(attempt executor.Attempt) string { return attempt.Key.RunID }
	agent := func(id, prompt string) workflow.Step {
		return workflow.Step{ID: id, Type: workflow.Agent, Agent: "claude", Prompt: prompt,
			Outputs: map[string]workflow.Output{"out": {Source: workflow.FinalResponse, Filename: "out.txt"}}}
	}
	a.version(t, "v", "wf", agent("write", "Do {{ inputs.task }}"), agent("review", "Check {{ steps.write.outputs.out.content }}"))
	profile, err := a.db.PutProfile(t.Context(), storage.Profile{Name: "Careful", Agent: "claude"})
	check(t, err)
	records := func(write, review workflow.AgentRecord) map[string]workflow.AgentRecord {
		return map[string]workflow.AgentRecord{"write": write, "review": review}
	}
	first := workflow.AgentRecord{Agent: "claude", Profile: profile.ID, Model: "model-one"}
	second := workflow.AgentRecord{Agent: "claude", Profile: "gone", Effort: "high"}

	a.run(t, "original", "v", "work")
	a.rerun(t, "original", "revised", "write", "Be careful", records(first, first))
	a.rerun(t, "revised", "reviewed", "review", "", records(second, second))

	row := a.rows(t, "revised", "reviewed").Steps[0]
	if !row.Later.Reused || row.Later.ReusedFromRunID != "revised" || len(row.Later.Attempts) != 0 {
		t.Fatalf("reused side %+v", row.Later)
	}
	if want := (ComparisonAgent{Agent: "claude", Profile: ProfileNamed, ProfileName: "Careful", Model: "model-one"}); *row.Later.Agent != want {
		t.Fatalf("reused agent %+v", row.Later.Agent)
	}
	expectResult(t, "reused model", *row.Model, ComparisonSame, "", "")
	review := a.rows(t, "revised", "reviewed").Steps[1]
	if want := (ComparisonAgent{Agent: "claude", Profile: ProfileRemoved, Effort: "high"}); *review.Later.Agent != want {
		t.Fatalf("removed profile %+v", review.Later.Agent)
	}
	expectResult(t, "profile", *review.Profile, ComparisonDifferent, "", "")
	expectResult(t, "effort", *review.Effort, ComparisonDifferent, "", "")
	older := a.rows(t, "original", "revised").Steps[0]
	expectResult(t, "older run", *older.Model, ComparisonUnknown, ReasonNotRecorded, "")

	reused := a.content(t, "revised", "reviewed", "write")
	expectResult(t, "reused prompt", reused.Prompt.Comparison, ComparisonSame, "", "")
	if reused.EarlierAttemptID != reused.LaterAttemptID || reused.LaterAttemptID == "" {
		t.Fatalf("attempts %q %q", reused.EarlierAttemptID, reused.LaterAttemptID)
	}
	expectResult(t, "reused output", item(t, reused.Outputs, "out").Comparison, ComparisonSame, "", "")

	for _, later := range []string{"revised", "reviewed"} {
		got := a.content(t, "original", later, "write").Prompt
		expectResult(t, "feedback "+later, got.Comparison, ComparisonDifferent, "", "")
		if !strings.Contains(fmt.Sprint(got.Lines), "Be careful") {
			t.Fatalf("feedback missing: %+v", got.Lines)
		}
	}
}

// A linked rerun made the way the monitor makes one, compared with its parent.
func TestCompareLinkedRerunWithParent(t *testing.T) {
	r, execs, req := executionFixture(t, `version: 1
name: Linked
inputs:
  task: {type: string, required: true}
steps:
  - id: first
    type: command
    executable: /bin/echo
    args: ["{{ inputs.task }}"]
    outputs:
      out: {source: stdout, filename: out.txt}
  - id: second
    type: command
    executable: /bin/sh
    args: ["-c", "echo $$; cat \"$1\" >/dev/null", "sh", "{{ steps.first.outputs.out.content }}"]
    outputs:
      out: {source: stdout, filename: out.txt}
`, events.HubConfig{})
	ctx := t.Context()
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	parent, err := r.StartRun(ctx, preview.Token)
	check(t, err)
	// The second step fails on a missing file, so it can be rerun.
	detail := waitRunSettled(t, ctx, r, execs, parent.ID)
	child, err := r.RerunFromStep(ctx, LinkedRerunRequest{ParentRunID: parent.ID, StepID: "second", Sequence: detail.LastSequence})
	check(t, err)
	waitRunSettled(t, ctx, r, execs, child.ID)

	got, err := execs.CompareRuns(ctx, child.ID, parent.ID)
	check(t, err)
	if got.Earlier.RunID != parent.ID || got.Later.ParentRunID != parent.ID || len(got.Steps) != 2 {
		t.Fatalf("overview %+v", got)
	}
	if first := got.Steps[0]; first.Earlier.Reused || !first.Later.Reused || first.Later.ReusedFromRunID != parent.ID || got.Steps[1].Later.Reused {
		t.Fatalf("reuse %+v %+v", first.Earlier, first.Later)
	}
	compare := func(stepID string) StepComparison {
		t.Helper()
		content, err := execs.CompareStep(ctx, CompareStepRequest{EarlierRunID: parent.ID, LaterRunID: child.ID, EarlierStepID: stepID, LaterStepID: stepID})
		check(t, err)
		return content
	}
	expectResult(t, "reused output", item(t, compare("first").Outputs, "out").Comparison, ComparisonSame, "", "")
	second := compare("second")
	for _, arg := range second.Args {
		expectResult(t, "rerun arg", arg.Comparison, ComparisonSame, "", "")
	}
	expectResult(t, "failed output", item(t, second.Outputs, "out").Comparison, ComparisonUnknown, ReasonNoOutput, ReasonNoOutput)
}

func TestCompareLoopRounds(t *testing.T) {
	r, execs, req := executionFixture(t, `version: 1
name: Rounds
inputs:
  task: {type: string, required: true}
steps:
  - id: check
    type: command
    executable: /bin/sh
    timeout: 30s
    args: ["-c", 'echo x >> "$1.seen"; if [ "$(wc -l < "$1.seen")" -ge "$1" ]; then echo go; else echo again; fi', sh, "{{ inputs.task }}"]
    outputs:
      verdict: {source: final_line, filename: verdict.txt, values: [go, again], required: true}
loops:
  - {id: fix, first: check, last: check, until: {output: verdict, equals: go}, max_rounds: 3}
`, events.HubConfig{})
	ctx := t.Context()
	start := func(rounds string) string {
		t.Helper()
		req.Inputs = map[string]string{"task": rounds}
		preview, err := r.PreviewRun(ctx, req)
		check(t, err)
		run, err := r.StartRun(ctx, preview.Token)
		check(t, err)
		if detail := waitRunSettled(t, ctx, r, execs, run.ID); detail.Status != storage.Completed {
			t.Fatalf("status %s", detail.Status)
		}
		return run.ID
	}
	short, long := start("1"), start("2")
	got, err := execs.CompareRuns(ctx, short, long)
	check(t, err)
	var rows []string
	for _, row := range got.Steps {
		if row.Match != MatchBoth || row.Loop != "fix" {
			t.Fatalf("row %+v", row)
		}
		rows = append(rows, fmt.Sprintf("%s/%d %s %s", row.SourceID, row.Round, row.Earlier.Status, row.Later.Status))
	}
	want := []string{"check/1 completed completed", "check/2 skipped completed", "check/3 skipped skipped", "/0 skipped skipped"}
	if !slices.Equal(rows, want) {
		t.Fatalf("rows %q", rows)
	}
	second := got.Steps[1]
	content, err := execs.CompareStep(ctx, CompareStepRequest{
		EarlierRunID: short, LaterRunID: long, EarlierStepID: second.Earlier.StepID, LaterStepID: second.Later.StepID,
	})
	check(t, err)
	expectResult(t, "second round", item(t, content.Outputs, "verdict").Comparison, ComparisonUnknown, ReasonSkipped, "")
}
