package storage

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

// The literals below were captured before a run could store a loop expansion.
// A workflow without loops must keep these bytes, or its open approvals and
// decision records stop matching.
func TestWorkflowWithoutLoopsKeepsStoredBytes(t *testing.T) {
	ctx := t.Context()
	s := openTestStore(t, filepath.Join(t.TempDir(), "bytes.db"))
	d := workflow.Definition{Version: 1, Name: "bytes", Inputs: map[string]workflow.Input{"x": {Type: "string", Required: true}}, Steps: []workflow.Step{
		{ID: "first", Type: workflow.Command, Executable: "true", When: []workflow.Condition{{Ref: "inputs.x", Test: "present"}}},
		{ID: "ask", Type: workflow.Agent, Agent: "claude", Prompt: "Use {{ inputs.x }}", Outputs: map[string]workflow.Output{"answer": {Source: workflow.FinalResponse, Filename: "answer.md"}}},
	}}
	requireOK(t, s.SaveWorkflowVersion(ctx, WorkflowVersion{ID: "v", WorkflowID: "wf", Definition: d}))
	created, err := s.CreateRunSnapshot(ctx, "run", "v", t.TempDir(), workflow.NonsecretInputs{"x": "value"})
	requireOK(t, err)
	same := func(name, got, want string) {
		t.Helper()
		if got != want {
			t.Errorf("%s changed:\n%s", name, got)
		}
	}

	var stored []byte
	requireOK(t, s.db.QueryRow(`SELECT frozen_json FROM run_snapshots WHERE run_id='run'`).Scan(&stored))
	same("frozen data", string(bytes.ReplaceAll(stored, []byte(created.Frozen.Workspace), []byte("/workspace"))), `{"Workspace":"/workspace","Inputs":{"x":"value"},"Prompts":{"ask":"VXNlIHt7IGlucHV0cy54IH19"}}`)

	// An open approval is bound to the digest of this JSON.
	loaded, err := s.LoadRunSnapshot(ctx, "run")
	requireOK(t, err)
	loaded.Frozen.Workspace = "/workspace"
	data, err := json.Marshal(loaded)
	requireOK(t, err)
	same("snapshot", string(data), `{"RunID":"run","Version":{"ID":"v","WorkflowID":"wf","Definition":{"Version":1,"Name":"bytes","Inputs":{"x":{"Type":"string","Required":true}},"Steps":[{"ID":"first","Type":"command","Disabled":false,"Timeout":0,"Retry":null,"Outputs":null,"When":[{"Ref":"inputs.x","Test":"present","Value":null}],"Agent":"","Profile":"","Prompt":"","PromptFile":"","Executable":"true","Args":null,"AcceptedExitCodes":null,"Action":"","Target":"","Reason":"","Evidence":null},{"ID":"ask","Type":"agent","Disabled":false,"Timeout":0,"Retry":null,"Outputs":{"answer":{"Source":"final_response","Filename":"answer.md","Path":"","Required":false}},"Agent":"claude","Profile":"","Prompt":"Use {{ inputs.x }}","PromptFile":"","Executable":"","Args":null,"AcceptedExitCodes":null,"Action":"","Target":"","Reason":"","Evidence":null}]}},"Frozen":{"Workspace":"/workspace","Inputs":{"x":"value"},"Prompts":{"ask":"VXNlIHt7IGlucHV0cy54IH19"}}}`)

	decisionDigestOf := func(runID string) string {
		t.Helper()
		var digest []byte
		requireOK(t, s.db.QueryRow(`SELECT digest FROM condition_decisions WHERE run_id=? AND step_id='first'`, runID).Scan(&digest))
		return hex.EncodeToString(digest)
	}
	_, err = s.StartRun(ctx, "run")
	requireOK(t, err)
	c, err := s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	key := executor.AttemptKey{RunID: "run", StepID: "first", AttemptID: "a"}
	requireOK(t, s.BeginConditionalAttempt(ctx, key, c.LastSequence, conditionDecision(ConditionRun, true)))
	same("decision digest", decisionDigestOf("run"), "55080c32a3ac2aa9645f989e1fd05b68f5b70c5621abfb508b1aaf0fd37a7cfc")
	requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, nil))
	key = executor.AttemptKey{RunID: "run", StepID: "ask", AttemptID: "b"}
	requireOK(t, s.BeginAttempt(ctx, key))
	requireOK(t, s.FinishAttempt(ctx, key, Completed, nil, nil))
	c, err = s.LoadCheckpoint(ctx, "run")
	requireOK(t, err)
	requireOK(t, s.LinkRun(ctx, RerunRequest{ParentID: "run", RunID: "child", StepID: "ask", Sequence: c.LastSequence}))
	same("linked decision digest", decisionDigestOf("child"), "9f81d7f06e4f63f7734888f26b81a66c3617826f90fe3c3b0eec8cdcddd0ede7")

	frozenOf := func(runID string) string {
		t.Helper()
		var data []byte
		requireOK(t, s.db.QueryRow(`SELECT frozen_json FROM run_snapshots WHERE run_id=?`, runID).Scan(&data))
		return string(data)
	}
	same("linked frozen data", frozenOf("child"), string(stored))
	// A rerun with a record writes it into the child and leaves the parent.
	records := map[string]workflow.AgentRecord{"ask": {Agent: "claude", Level: "read-only"}}
	requireOK(t, s.LinkRun(ctx, RerunRequest{ParentID: "run", RunID: "recorded", StepID: "ask", Sequence: c.LastSequence, Agents: records}))
	same("parent of a recorded child", frozenOf("run"), string(stored))
	same("recorded child", frozenOf("recorded"), strings.TrimSuffix(string(stored), "}")+`,"Agents":{"ask":{"Agent":"claude","Level":"read-only"}}}`)

	// A profile from before the switches loads with them off and keeps its bytes.
	const old = `{"id":"p","name":"Writer","agent":"codex","executable":"","model":"","effort":"","permission":"workspace-write","environmentRefs":null}`
	_, err = s.db.Exec(`INSERT INTO agent_profiles(id,name,config) VALUES('p','Writer',?)`, old)
	requireOK(t, err)
	profiles, err := s.Profiles(ctx)
	requireOK(t, err)
	if len(profiles) != 1 || profiles[0].ProjectInstructions || profiles[0].MCPServers || profiles[0].Skills {
		t.Fatalf("switches are not off: %+v", profiles)
	}
	_, err = s.PutProfile(ctx, profiles[0])
	requireOK(t, err)
	var saved string
	requireOK(t, s.db.QueryRow(`SELECT config FROM agent_profiles WHERE id='p'`).Scan(&saved))
	same("profile", saved, old)
}
