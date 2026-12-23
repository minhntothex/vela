package app

// The published loop example, run end to end through the app layer. The
// workflow and its review prompt are read from docs/examples, and git and sh are
// the real ones. codex, claude and go are synthetic CLIs that record what they
// received outside the repository.

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/storage"
)

// fakeCount is the shell that numbers each start of one fake.
const fakeCount = `n=$(($(cat "$trace/$step.count" 2>/dev/null)+1))
echo $n >"$trace/$step.count"
`

const fakeCodex = `case "$1" in --version) echo 'codex-cli 0.179.0'; exit 0 ;; esac
IFS= read -r line
echo '{"id":0,"result":{"userAgent":"synthetic"}}'
IFS= read -r line
while IFS= read -r line; do
case "$line" in
*'"method":"config/read"'*) echo '{"id":4,"result":{"config":{}}}' ;;
*'"method":"thread/start"'*) echo '{"id":1,"result":{"thread":{"id":"t"},"sandbox":{"type":"readOnly"},"approvalPolicy":"on-request","instructionSources":[]}}' ;;
*'"method":"mcpServerStatus/list"'*) echo '{"id":5,"result":{"data":[]}}' ;;
*) break ;;
esac
done
case "$line" in
*'make a testable plan'*) step=plan ;;
*'Implement this plan'*) step=implement ;;
*'Fix each Consider'*) step=polish ;;
*) step=unknown ;;
esac
` + fakeCount + `printf '%s\n' "$line" >"$trace/$step.$n.prompt"
if [ $step = implement ]; then
	echo NEW-$n >new-$n.txt
	echo STAGED-$n >>staged.txt
	/usr/bin/git add staged.txt
	echo UNSTAGED-$n >>unstaged.txt
fi
echo '{"id":2,"result":{"turn":{"id":"u","status":"inProgress"}}}'
echo '{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"id":"i","type":"agentMessage","phase":"final_answer","text":"ANSWER-'$step-$n'"}}}'
echo '{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}'
while IFS= read -r line; do :; done
`

// The verdicts file holds the last line of each review turn, in order. printf
// leaves the escaped newline for the JSON reader.
const fakeClaude = `case "$1" in
--version) echo '2.1.346 (Claude Code)'; exit 0 ;;
auth) echo '{"loggedIn":true}'; exit 0 ;;
esac
IFS= read -r line
step=review
` + fakeCount + `printf '%s\n' "$line" >"$trace/$step.$n.prompt"
verdict=$(/usr/bin/sed -n ${n}p "$trace/verdicts")
` + fakeInit + `printf '%s\n' '{"type":"result","session_id":"s","subtype":"success","is_error":false,"stop_reason":"end_turn","result":"REPORT-'$n'\n'"$verdict"'"}'
`

// fakeInit prints Claude's first frame with the tools of this start. The value
// of --tools is the last argument.
const fakeInit = `for last; do :; done
[ -z "$last" ] || last="\"$(printf %s "$last" | /usr/bin/sed 's/,/","/g')\""
printf '{"type":"system","subtype":"init","session_id":"s","tools":[%s],"mcp_servers":[],"skills":[]}\n' "$last"
`

const fakeGo = `step=go
` + fakeCount + `case " $(cat "$trace/go.fail" 2>/dev/null) " in *" $n "*) echo "go run $n FAIL"; exit 1 ;; esac
echo "go run $n ok"
`

// writeLoopFakes writes the fakes once for every case: macOS checks a new
// executable on its first start, which is slow. The trace file beside them names
// the directory of the current case.
func writeLoopFakes(t *testing.T) string {
	t.Helper()
	bin := t.TempDir()
	for name, body := range map[string]string{"codex": fakeCodex, "claude": fakeClaude, "go": fakeGo} {
		writeScript(t, filepath.Join(bin, name), "trace=$(/bin/cat \"${0%/*}/trace\")\n"+body)
	}
	return bin
}

// newLoopExample saves and reviews the published example in a disposable
// repository that holds its review prompt.
func newLoopExample(t *testing.T, bin string, verdicts []string, goFails string) *exampleApp {
	t.Helper()
	read := func(name string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("../../docs/examples", name))
		check(t, err)
		return string(data)
	}
	source, prompt := read("loops.yaml"), read("prompts/review.md")
	a := newExampleApp(t, "version: 1\nname: Seed\nsteps: [{id: seed, type: command, executable: \"true\"}]\n")
	check(t, os.WriteFile(filepath.Join(bin, "trace"), []byte(a.trace), 0600))
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	check(t, os.WriteFile(filepath.Join(a.trace, "verdicts"), []byte(strings.Join(verdicts, "\n")+"\n"), 0600))
	check(t, os.WriteFile(filepath.Join(a.trace, "go.fail"), []byte(goFails), 0600))
	check(t, os.Mkdir(filepath.Join(a.repo, "prompts"), 0700))
	for name, content := range map[string]string{"prompts/review.md": prompt, "staged.txt": "committed\n", "unstaged.txt": "committed\n"} {
		check(t, os.WriteFile(filepath.Join(a.repo, name), []byte(content), 0600))
	}
	a.git("add", ".")
	a.git("-c", "user.name=Vela Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "files")
	w, err := a.m.ImportWorkflow(a.ctx, source)
	check(t, err)
	v, err := a.m.ReviewWorkflow(a.ctx, a.req.ProjectID, w.ID)
	check(t, err)
	check(t, a.m.ConfirmWorkflow(a.ctx, a.req.ProjectID, w.ID, w.VersionID, v.Digest))
	a.req = RunRequest{ProjectID: a.req.ProjectID, WorkflowID: w.ID, VersionID: w.VersionID, Digest: v.Digest, Inputs: map[string]string{"ticket": "TICKET-7"}}
	return a
}

// sent returns what a fake received on its nth start.
func (a *exampleApp) sent(step string, n int) string {
	a.t.Helper()
	data, err := os.ReadFile(filepath.Join(a.trace, step+"."+strconv.Itoa(n)+".prompt"))
	check(a.t, err)
	return string(data)
}

// roundID is the generated ID of a loop step.
func roundID(id string, round int) string {
	if round == 1 {
		return id
	}
	return id + "-r" + strconv.Itoa(round)
}

// attempted lists the attempts of a run that reached the given round.
func attempted(rounds int, after ...string) map[string]int {
	out := map[string]int{"plan": 1}
	for round := 1; round <= rounds; round++ {
		for _, id := range []string{"implement", "test", "changes", "review"} {
			out[roundID(id, round)] = 1
		}
	}
	for _, id := range after {
		out[id] = 1
	}
	return out
}

func (a *exampleApp) limitAction(id string, cancel bool) {
	a.t.Helper()
	paused := a.settled(id)
	if paused.Status != storage.Paused || !paused.LimitReached {
		a.t.Fatal(paused.Status, steps(paused))
	}
	a.notified(id, "loop_limit")
	if cancel {
		check(a.t, a.r.CancelActiveRun(a.ctx, id))
		return
	}
	control := a.control(id, "continue_limit")
	_, err := a.r.ContinuePastLimit(a.ctx, StepControlRequest{RunID: id, StepID: "fix_rounds-limit", Sequence: control.Sequence})
	check(a.t, err)
}

func TestLoopExample(t *testing.T) {
	bin := writeLoopFakes(t)
	changes := slices.Repeat([]string{"CHANGES"}, 5)
	retried := attempted(2, "polish", "final_test")
	retried["review-r2"] = 2
	for _, tc := range []struct {
		name     string
		verdicts []string
		goFails  string
		then     func(*exampleApp, string)
		status   storage.Status
		record   storage.Status
		rounds   int
		attempts map[string]int
		// export names a later round's command and the go run whose output it holds.
		export, output string
		notes          []string
	}{
		{
			name: "pass in the first round", verdicts: []string{"PASS"},
			status: storage.Completed, record: storage.Skipped, rounds: 1, attempts: attempted(1),
			notes: []string{"completed"},
		},
		{
			name: "changes then minor", verdicts: []string{"CHANGES", "MINOR"},
			status: storage.Completed, record: storage.Skipped, rounds: 2, attempts: attempted(2, "polish", "final_test"),
			export: "test-r2", output: "go run 2 ok", notes: []string{"completed"},
		},
		{
			name: "limit then continue", verdicts: changes,
			then:   func(a *exampleApp, id string) { a.limitAction(id, false) },
			status: storage.Completed, record: storage.Completed, rounds: 5, attempts: attempted(5),
			export: "test-r5", output: "go run 5 ok", notes: []string{"loop_limit", "completed"},
		},
		{
			name: "limit then cancel", verdicts: changes,
			then:   func(a *exampleApp, id string) { a.limitAction(id, true) },
			status: storage.Cancelled, record: storage.Cancelled, rounds: 5, attempts: attempted(5),
			export: "test-r5", output: "go run 5 ok", notes: []string{"loop_limit"},
		},
		{
			// The first run is the test of round 1, the third is the final test.
			name: "failing tests", verdicts: []string{"CHANGES", "MINOR"}, goFails: "1 3",
			status: storage.Failed, record: storage.Skipped, rounds: 2, attempts: attempted(2, "polish", "final_test"),
			export: "test-r2", output: "go run 2 ok", notes: []string{"failed"},
		},
		{
			name: "wrong verdict in the second round", verdicts: []string{"CHANGES", "**PASS**", "MINOR"},
			then: func(a *exampleApp, id string) {
				t := a.t
				failed := a.settled(id)
				i := slices.IndexFunc(failed.Steps, func(s storage.StepDetail) bool { return s.StepID == "review-r2" })
				if failed.Status != storage.Failed || failed.Uncertain || failed.Steps[i].Status != storage.Failed ||
					len(failed.Steps[i].Attempts) != 1 || failed.Steps[i].Attempts[0].Uncertain || failed.Steps[i].Attempts[0].Reason == "" {
					t.Fatal(failed.Status, failed.Uncertain, failed.Steps[i])
				}
				a.notified(id, "failed")
				control := a.control(id, "retry")
				_, err := a.r.RetryStep(a.ctx, StepControlRequest{RunID: id, StepID: "review-r2", Sequence: control.Sequence})
				check(t, err)
			},
			status: storage.Completed, record: storage.Skipped, rounds: 2, attempts: retried,
			export: "test-r2", output: "go run 2 ok", notes: []string{"failed", "completed"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := newLoopExample(t, bin, tc.verdicts, tc.goFails)
			_, detail := a.run()
			id := detail.RunID
			if tc.then != nil {
				tc.then(a, id)
				detail = a.settled(id)
			}
			if detail.Status != tc.status {
				t.Fatal(detail.Status, steps(detail))
			}
			got := map[string]int{}
			for _, step := range detail.Steps {
				// Cancelling leaves the steps after the current one pending.
				unrun := storage.Skipped
				if tc.status == storage.Cancelled {
					unrun = storage.Pending
				}
				if n := len(step.Attempts); n > 0 {
					got[step.StepID] = n
				} else if step.StepID != "fix_rounds-limit" && step.Status != unrun {
					t.Errorf("%s did not run and is %s", step.StepID, step.Status)
				}
				if step.StepID == "fix_rounds-limit" && step.Status != tc.record {
					t.Errorf("limit record is %s", step.Status)
				}
			}
			if !reflect.DeepEqual(got, tc.attempts) {
				t.Fatalf("attempts %v, want %v", got, tc.attempts)
			}

			// Each round reads the report before it, and its review reads what
			// that round changed: a new file, a staged and an unstaged line.
			if first := a.sent("implement", 1); !strings.Contains(first, "ANSWER-plan-1") || strings.Contains(first, "REPORT-") {
				t.Errorf("first implement prompt: %s", first)
			}
			for round := 1; round <= tc.rounds; round++ {
				if round > 1 {
					if got := a.sent("implement", round); !strings.Contains(got, "Previous review: REPORT-"+strconv.Itoa(round-1)+`\n`) {
						t.Errorf("implement prompt %d: %s", round, got)
					}
				}
				review := a.sent("review", round)
				n := strconv.Itoa(round)
				for _, want := range []string{"+NEW-" + n, "+STAGED-" + n, "+UNSTAGED-" + n, "new-" + n + ".txt", "ANSWER-plan-1"} {
					if !strings.Contains(review, want) {
						t.Errorf("review prompt %d lacks %s", round, want)
					}
				}
				run := "go run " + n + " ok"
				if strings.Contains(" "+tc.goFails+" ", " "+n+" ") {
					run = "go run " + n + " FAIL"
				}
				if !strings.Contains(review, run) {
					t.Errorf("review prompt %d lacks %q", round, run)
				}
			}
			if got := a.notified(id, tc.notes...); tc.status == storage.Failed && got[0].StepID != "final_test" {
				t.Errorf("failed at %s", got[0].StepID)
			}

			// seen is everything a user can read about the run.
			type seen struct {
				detail  storage.RunDetail
				history storage.RunSummary
				export  LogExport
			}
			read := func() seen {
				t.Helper()
				detail, err := a.execs.GetRunSnapshot(a.ctx, id)
				check(t, err)
				page, err := a.execs.ListRuns(a.ctx, storage.HistoryFilter{})
				check(t, err)
				if len(page.Items) != 1 {
					t.Fatalf("history %+v", page.Items)
				}
				out := seen{detail: detail, history: page.Items[0]}
				for _, step := range detail.Steps {
					if step.StepID == tc.export {
						attempt := step.Attempts[0].ID
						out.export, err = a.execs.ExportAttemptLogs(a.ctx, LogExportRequest{RunID: id, StepID: step.StepID, AttemptID: attempt})
						check(t, err)
						if out.export.Filename != id+"-"+step.StepID+"-"+attempt+".log" || !strings.Contains(out.export.Content, tc.output) {
							t.Fatalf("export %+v", out.export)
						}
					}
				}
				if (tc.export != "") != (out.export.Filename != "") {
					t.Fatalf("no export of %s", tc.export)
				}
				return out
			}
			before := read()
			h := before.history
			total := 0
			for _, step := range detail.Steps {
				if !step.Limit {
					total++
				}
			}
			if h.RunID != id || h.Status != tc.status || h.TotalSteps != total ||
				tc.status == storage.Completed && h.CompletedSteps != h.TotalSteps {
				t.Fatalf("history %+v", h)
			}

			a.close()
			a.open()
			summary, err := RecoverAbandonedRuns(context.Background(), a.r)
			check(t, err)
			if len(summary.Interrupted) != 0 {
				t.Fatalf("%+v", summary)
			}
			if after := read(); !reflect.DeepEqual(after, before) {
				t.Fatalf("after reopen:\n%+v\nbefore:\n%+v", after, before)
			}
			// A repeated notification would arrive within one flush of the hub.
			time.Sleep(50 * time.Millisecond)
			a.notified(id, tc.notes...)
		})
	}
}
