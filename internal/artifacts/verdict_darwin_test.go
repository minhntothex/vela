package artifacts

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestVerdictCapture(t *testing.T) {
	text := func(v string) Text { return Text{Value: v} }
	cut := func(v string) Text { return Text{Value: v, Truncated: true} }
	const agent, command = workflow.Agent, workflow.Command
	for _, tc := range []struct {
		name             string
		kind             workflow.StepType
		response, stdout Text
		optional         bool
		want             string // Empty with no failure means no verdict is stored.
		failure          error
	}{
		{"trailing blank lines", agent, text("body\nPASS\n \n\n"), text("CHANGES"), false, "PASS", nil},
		{"command CRLF", command, text("CHANGES"), text("body\r\n PASS \r\n\r\n"), false, "PASS", nil},
		{"unicode spaces", agent, text("body\n\u2003PASS\u00a0\n\u3000\n"), Text{}, false, "PASS", nil},
		{"text longer than the artifact limit", agent, text(strings.Repeat("x", 100) + "\nPASS"), Text{}, false, "PASS", nil},
		{"inside a longer line", agent, text("Verdict: PASS"), Text{}, false, "", OutputInvalidVerdict},
		{"different case", agent, text("pass"), Text{}, false, "", OutputInvalidVerdict},
		{"markdown bold", agent, text("**PASS**"), Text{}, false, "", OutputInvalidVerdict},
		{"closing code fence", agent, text("```\nPASS\n```"), Text{}, false, "", OutputInvalidVerdict},
		{"only an earlier line matches", command, Text{}, text("PASS\nmaybe"), false, "", OutputInvalidVerdict},
		{"truncated agent text", agent, cut("PASS"), Text{}, false, "", OutputTruncated},
		{"truncated command text with an unknown line", command, Text{}, cut("maybe"), false, "", OutputTruncated},
		{"agent does not read stdout", agent, Text{}, text("PASS"), false, "", OutputEmpty},
		{"command does not read the response", command, text("PASS"), Text{}, false, "", OutputEmpty},
		{"blank optional verdict is absent", agent, text(" \r\n\n"), Text{}, true, "", nil},
		{"unknown optional verdict", agent, text("maybe"), Text{}, true, "", OutputInvalidVerdict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspace := t.TempDir()
			s, err := Open(t.TempDir(), 64)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			key := executor.AttemptKey{RunID: "run", StepID: "step", AttemptID: "attempt"}
			values := []string{"PASS", "CHANGES"}
			// "report" sorts first, so it is already staged when the verdict fails.
			c, err := s.Begin(executor.Attempt{Key: key, Workspace: workspace}, map[string]workflow.Output{
				"report":  {Source: workflow.File, Path: "report.md", Filename: "report.md", Required: true},
				"verdict": {Source: workflow.FinalLine, Filename: "verdict.txt", Required: !tc.optional, Values: values},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			values[0] = "changed after Begin"
			if err := os.WriteFile(filepath.Join(workspace, "report.md"), []byte("report"), 0600); err != nil {
				t.Fatal(err)
			}
			meta, err := c.Publish(Input{StepType: tc.kind, FinalResponse: tc.response, Stdout: tc.stdout})
			if tc.failure != nil {
				// The exact constant: the error carries none of the text.
				if err != tc.failure || len(meta) != 0 {
					t.Fatalf("got %v, metadata %v", err, meta)
				}
				left, err := fs.ReadDir(s.root.FS(), path.Dir(attemptDir(key)))
				if err != nil || len(left) != 0 {
					t.Fatalf("left behind: %v %v", left, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == "" {
				if len(meta) != 1 || meta[0].Name != "report" {
					t.Fatalf("metadata %+v", meta)
				}
				return
			}
			if len(meta) != 2 || meta[1].Source != workflow.FinalLine {
				t.Fatalf("metadata %+v", meta)
			}
			if data, err := s.Read(meta[1]); err != nil || string(data) != tc.want {
				t.Fatalf("stored %q %v", data, err)
			}
		})
	}
}
