package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

func TestPermissionRechecksTargetAfterApproval(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	f := frame{RequestID: "request"}
	f.Request.Tool = "Write"
	f.Request.Input = json.RawMessage(`{"file_path":"demo"}`)
	asked := false
	reply := permissionReply(t.Context(), executor.Attempt{Workspace: root}, f, func(context.Context, executor.AttemptKey, string, string) bool {
		asked = true
		if err := os.Symlink(outside, filepath.Join(root, "demo")); err != nil {
			t.Fatal(err)
		}
		return true
	}, askAll, nil)
	if !asked || !strings.Contains(string(reply), `"behavior":"deny"`) {
		t.Fatal("target changed while waiting for approval")
	}
}

func TestPermissionBoundary(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".git", filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "demo"), []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool, name string
		allow      bool
	}{
		{"Write", "", false}, {"Write", "missing/new", true}, {"Write", "../escape", false},
		{"Write", filepath.Join(outside, "new"), false}, {"Write", "escape/new", false},
		{"Write", ".git/config", false}, {"Write", ".GIT/config", false}, {"Write", "alias/config", false},
		{"Edit", "absent", false}, {"Bash", "demo", false}, {"Write", "new", true}, {"Edit", "demo", true},
	} {
		f := frame{RequestID: "request"}
		f.Request.Tool = tc.tool
		f.Request.Input, _ = json.Marshal(map[string]string{"file_path": tc.name})
		asked := false
		reply := permissionReply(t.Context(), executor.Attempt{Workspace: root}, f, func(context.Context, executor.AttemptKey, string, string) bool {
			asked = true
			return true
		}, askAll, nil)
		if asked != tc.allow || strings.Contains(string(reply), `"behavior":"allow"`) != tc.allow {
			t.Errorf("unexpected permission for %s %s", tc.tool, tc.name)
		}
	}
}

func askAll(string) bool { return true }
