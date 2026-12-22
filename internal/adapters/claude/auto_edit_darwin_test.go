package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

type outcome struct {
	allowed, asked bool
	logged         []string
}

// workspace holds the named files; a value starting with "->" makes a link.
func workspace(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if target, link := strings.CutPrefix(data, "->"); link {
			err = os.Symlink(target, path)
		} else {
			err = os.WriteFile(path, []byte(data), 0600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// decide runs one tool request under policy. The user answers answer.
func decide(ctx context.Context, root, tool, name string, mustAsk func(string) bool, answer bool) (got outcome) {
	f := frame{RequestID: "request"}
	f.Request.Tool = tool
	field := "file_path"
	if tool == "Glob" || tool == "Grep" {
		field = "path"
	}
	f.Request.Input, _ = json.Marshal(map[string]string{field: name, "content": "PRIVATE_CONTENT"})
	reply := permissionReply(ctx, executor.Attempt{Workspace: root}, f, func(context.Context, executor.AttemptKey, string, string) bool {
		got.asked = true
		return answer
	}, mustAsk, func(edit string) { got.logged = append(got.logged, edit) })
	got.allowed = strings.Contains(string(reply), `"behavior":"allow"`)
	return got
}

func policy(root string, p *AutoEdit) func(string) bool {
	return func(rel string) bool { return p.mustAsk(root, rel) }
}

func TestEditsWithoutAsking(t *testing.T) {
	root := workspace(t, map[string]string{"demo": "x", "src/main.go": "x", "AGENTS.md": "x", "context.md": "x"})
	on := policy(root, &AutoEdit{Protected: []string{"context.md"}})
	for _, tc := range []struct{ tool, name string }{
		{"Edit", "demo"}, {"Write", "demo"}, {"Edit", "src/main.go"}, {"Write", "new"},
		{"Write", "missing/new"}, {"Write", "src/deep/er/new.go"}, {"Edit", filepath.Join(root, "demo")},
	} {
		rel := strings.TrimPrefix(tc.name, root+"/")
		got := decide(t.Context(), root, tc.tool, tc.name, on, false)
		if !got.allowed || got.asked || !slices.Equal(got.logged, []string{tc.tool + " " + rel}) {
			t.Errorf("%s %s: %+v", tc.tool, tc.name, got)
		}
		// With the option off the same request waits for the user.
		off := decide(t.Context(), root, tc.tool, tc.name, policy(root, nil), true)
		if !off.allowed || !off.asked || off.logged != nil {
			t.Errorf("option off, %s %s: %+v", tc.tool, tc.name, off)
		}
	}
	for _, tool := range []string{"Read", "Glob"} {
		if got := decide(t.Context(), root, tool, "demo", on, false); !got.allowed || got.asked || got.logged != nil {
			t.Errorf("%s: %+v", tool, got)
		}
	}
}

func TestEditsThatStillAsk(t *testing.T) {
	const composed, decomposed = "caf\u00e9.md", "cafe\u0301.md"
	root := workspace(t, map[string]string{
		"AGENTS.md": "->rules.md", "rules.md": "x",
		"sub/CLAUDE.md": "->guide.md", "sub/guide.md": "x", "sub/deep/file": "x",
		"prompts/plan.md": "x", "docs/context.md": "x", composed: "x",
		"linked-prompt.md": "->shared.md", "shared.md": "x",
		".env": "x", ".claude/settings.json": "{}",
	})
	// Every protected file exists, so only the rule under test can make a new
	// file ask.
	on := policy(root, &AutoEdit{Protected: []string{"prompts/plan.md", "docs/context.md", composed, "linked-prompt.md"}})
	for _, name := range []string{"plain-new.txt", "new/dir/plain.go", "cafe.md"} {
		if got := decide(t.Context(), root, "Write", name, on, false); !got.allowed || got.asked {
			t.Errorf("ordinary Write %q: %+v", name, got)
		}
	}
	names := []string{
		".env", "dir/.hidden/file", ".github/workflows/ci.yml", ".claude/settings.json", "new/.config/x", ".new",
		"sub/deep/agents.MD", "new/folder/AGENTS.md", "sub/deep/Claude.md", "claude.md", "deeper/claude.MD",
		"CLAUDE.local.md", "sub/deep/agents.Override.MD",
		"zero\u200cwidth", "bell\a", "tab\there",
		"prompts/plan.md", "PROMPTS/Plan.MD", "docs/context.md", "DOCS/CONTEXT.md",
		"shared.md", "rules.md", "sub/guide.md",
		composed, decomposed,
	}
	for _, name := range names {
		got := decide(t.Context(), root, "Write", name, on, false)
		if got.allowed || !got.asked || got.logged != nil {
			t.Errorf("Write %q: %+v", name, got)
		}
		if got = decide(t.Context(), root, "Write", name, on, true); !got.allowed || got.logged != nil {
			t.Errorf("approved Write %q: %+v", name, got)
		}
	}
	// A path list that cannot be used asks for every edit.
	for _, bad := range []string{"", "../outside", "/absolute"} {
		p := policy(root, &AutoEdit{Protected: []string{bad}})
		if got := decide(t.Context(), root, "Write", "plain", p, false); got.allowed || !got.asked {
			t.Errorf("protected path %q: %+v", bad, got)
		}
	}
	dangling := workspace(t, map[string]string{"prompt.md": "->later.md"})
	p := policy(dangling, &AutoEdit{Protected: []string{"prompt.md"}})
	if got := decide(t.Context(), dangling, "Write", "later.md", p, false); got.allowed || !got.asked {
		t.Errorf("link to nothing: %+v", got)
	}
}

func TestEditsAskWhileAProtectedFileIsMissing(t *testing.T) {
	root := workspace(t, map[string]string{"prompts": "->real", "real/other": "x"})
	on := policy(root, &AutoEdit{Protected: []string{"prompts/plan.md", "gone/\u00fc.md"}})
	// Any new file may be a missing one, also through a linked folder.
	for _, name := range []string{"real/plan.md", "gone/u\u0308.md", "GONE/\u00dc.md", "unrelated"} {
		if got := decide(t.Context(), root, "Write", name, on, false); got.allowed || !got.asked {
			t.Errorf("Write %q: %+v", name, got)
		}
	}
	if got := decide(t.Context(), root, "Edit", "real/other", on, false); !got.allowed || got.asked {
		t.Errorf("existing file: %+v", got)
	}
}

func TestEditsRefused(t *testing.T) {
	outside := workspace(t, map[string]string{"file": "x"})
	root := workspace(t, map[string]string{
		".git/config": "x", "demo": "x", "leaf": "->demo", "escape": "->" + outside, "one": "x",
	})
	if err := os.Link(filepath.Join(root, "one"), filepath.Join(root, "two")); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*AutoEdit{nil, {}} {
		for _, tc := range []struct{ tool, name string }{
			{"Write", filepath.Join(outside, "file")}, {"Write", "../escape"}, {"Write", "a/../../b"},
			{"Write", ".git/config"}, {"Write", ".GiT/new/deeper"}, {"Write", "escape/file"}, {"Write", "escape/new/deeper"},
			{"Edit", "leaf"}, {"Write", "leaf"}, {"Edit", "one"}, {"Write", "two"}, {"Write", "demo/below"},
			{"Bash", "demo"}, {"MultiEdit", "demo"}, {"NotebookEdit", "demo"},
		} {
			if got := decide(t.Context(), root, tc.tool, tc.name, policy(root, p), true); got.allowed || got.asked || got.logged != nil {
				t.Errorf("%s %s: %+v", tc.tool, tc.name, got)
			}
		}
	}
	// Reading a file with two names changes nothing.
	if got := decide(t.Context(), root, "Read", "one", policy(root, nil), false); !got.allowed {
		t.Errorf("Read: %+v", got)
	}
}

func TestUnaskedEditChecksAgain(t *testing.T) {
	outside := workspace(t, map[string]string{"file": "x"})
	// change runs after the first decision to allow without asking.
	after := func(root string, change func()) func(string) bool {
		on, done := policy(root, &AutoEdit{Protected: []string{"protected"}}), false
		return func(rel string) bool {
			ask := on(rel)
			if !done {
				done = true
				change()
			}
			return ask
		}
	}
	link := func(target, path string) {
		t.Helper()
		os.Remove(path)
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}

	root := workspace(t, map[string]string{"demo": "x", "protected": "x"})
	swapped := after(root, func() { link(filepath.Join(outside, "file"), filepath.Join(root, "demo")) })
	if got := decide(t.Context(), root, "Edit", "demo", swapped, true); got.allowed || got.asked || got.logged != nil {
		t.Errorf("swapped target: %+v", got)
	}

	for _, answer := range []bool{false, true} {
		root = workspace(t, map[string]string{"demo": "x", "protected": "x"})
		nowProtected := after(root, func() { link("demo", filepath.Join(root, "protected")) })
		got := decide(t.Context(), root, "Edit", "demo", nowProtected, answer)
		if got.allowed != answer || !got.asked || got.logged != nil {
			t.Errorf("target became protected, answer %v: %+v", answer, got)
		}
	}
}

func TestCancelledEditIsDenied(t *testing.T) {
	root := workspace(t, map[string]string{"demo": "x"})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := decide(ctx, root, "Edit", "demo", policy(root, &AutoEdit{}), true); got.allowed || got.logged != nil {
		t.Errorf("cancelled: %+v", got)
	}

	ctx, cancel = context.WithCancel(t.Context())
	defer cancel()
	f := frame{RequestID: "request"}
	f.Request.Tool = "Edit"
	f.Request.Input = json.RawMessage(`{"file_path":"demo"}`)
	reply := permissionReply(ctx, executor.Attempt{Workspace: root}, f, func(context.Context, executor.AttemptKey, string, string) bool {
		cancel()
		return true
	}, policy(root, nil), nil)
	if !strings.Contains(string(reply), `"behavior":"deny"`) {
		t.Error("cancelled while the question was open")
	}
}
