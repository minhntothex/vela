package workflow_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/minhntothex/vela/internal/workflow"
)

func TestFreezeRejectsInvalidWorkspaceAndPrompts(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "prompt.md"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..", filepath.Base(outside)), filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "prompt.md"), filepath.Join(root, "absolute-link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "large.md"), make([]byte, workflow.MaxPromptBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(root, "fifo.md"), 0600); err != nil {
		t.Fatal(err)
	}

	def := workflow.Definition{
		Version: 1, Name: "A workflow",
		Steps: []workflow.Step{{ID: "plan", Type: workflow.Agent, Agent: "claude", PromptFile: "missing.md"}},
	}
	for _, tc := range []struct{ workspace, path, want string }{
		{".", "missing.md", "absolute directory"},
		{filepath.Join(root, "missing"), "missing.md", "resolve workspace"},
		{filepath.Join(root, "large.md"), "missing.md", "open workspace"},
		{root, "../prompt.md", "relative file path"},
		{root, filepath.Join(outside, "prompt.md"), "relative file path"},
		{root, "missing.md", "prompt file"},
		{root, "escape/prompt.md", "prompt file"},
		{root, "absolute-link.md", "prompt file"},
		{root, "large.md", "exceeds"},
		{root, "fifo.md", "regular file"},
	} {
		def.Steps[0].PromptFile = tc.path
		if _, err := workflow.Freeze(def, tc.workspace, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("case %s: got %v, want %q", tc.path, err, tc.want)
		}
	}
	def.Steps[0].PromptFile = ""
	def.Steps[0].Prompt = strings.Repeat("x", workflow.MaxPromptBytes+1)
	if _, err := workflow.Freeze(def, root, nil); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("oversized inline prompt: %v", err)
	}
}
