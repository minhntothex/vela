package workflow

import (
	"bytes"
	"crypto/sha256"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestExampleRepositoryCommand(t *testing.T) {
	data, err := os.ReadFile("../../docs/examples/loops.yaml")
	if err != nil {
		t.Fatal(err)
	}
	d, err := Parse(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var script string
	for _, item := range d.Steps {
		if item.Type == Command && item.Executable == "sh" && len(item.Args) == 2 && item.Args[0] == "-c" {
			script = item.Args[1]
		}
	}
	if script == "" {
		t.Fatal("command missing")
	}
	env := []string{}
	for _, item := range os.Environ() {
		if !strings.HasPrefix(item, "GIT_") && !strings.HasPrefix(item, "TMPDIR=") {
			env = append(env, item)
		}
	}
	scratch := t.TempDir()
	env = append(env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_ATTR_NOSYSTEM=1", "TMPDIR="+scratch)
	emptyScratch := func() {
		t.Helper()
		entries, err := os.ReadDir(scratch)
		if err != nil || len(entries) != 0 {
			t.Fatalf("temporary files left: %v %v", entries, err)
		}
	}
	run := func(dir, program string, args ...string) ([]byte, error) {
		t.Helper()
		cmd := exec.Command(program, args...)
		cmd.Dir, cmd.Env = dir, env
		return cmd.CombinedOutput()
	}
	git := func(dir string, args ...string) []byte {
		t.Helper()
		out, err := run(dir, "git", args...)
		if err != nil {
			t.Fatalf("git failed: %v: %s", err, out)
		}
		return out
	}
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	git(dir, "init")
	write(dir, "one.txt", "original one\n")
	write(dir, "two.txt", "original two\n")
	write(dir, ".gitignore", "hidden.txt\n")
	git(dir, "add", ".")
	git(dir, "-c", "user.name=Example", "-c", "user.email=example@example.invalid", "commit", "-m", "initial")
	write(dir, "one.txt", "staged content\n")
	git(dir, "add", "one.txt")
	write(dir, "two.txt", "unstaged content\n")
	write(dir, "new.txt", "new content\n")
	write(dir, "hidden.txt", "ignored content\n")
	status := git(dir, "status", "--porcelain=v1")
	before, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := run(dir, "sh", "-c", script)
	if err != nil {
		t.Fatalf("command failed: %v: %s", err, out)
	}
	for _, want := range []string{"staged content", "unstaged content", "new content"} {
		if !bytes.Contains(out, []byte(want)) {
			t.Fatalf("missing %q", want)
		}
	}
	if bytes.Contains(out, []byte("ignored content")) || bytes.Contains(out, []byte("hidden.txt")) {
		t.Fatal("included ignored content")
	}
	if !bytes.Equal(status, git(dir, "status", "--porcelain=v1")) {
		t.Fatal("status changed")
	}
	after, err := os.ReadFile(filepath.Join(dir, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(before) != sha256.Sum256(after) {
		t.Fatal("index changed")
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	probeDir := t.TempDir()
	probeLog := filepath.Join(t.TempDir(), "observed")
	wrapper := `#!/bin/sh
if [ "$1" = rev-parse ]; then
  for file in "$TMPDIR"/vela-index.*; do
    [ -f "$file" ] && printf '%s\n' "$file" >> "$VELA_TEST_CAPTURE"
  done
fi
exec "$VELA_TEST_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(probeDir, "git"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	probe := exec.Command("sh", "-c", script)
	probe.Dir = dir
	probe.Env = append(env, "PATH="+probeDir+string(os.PathListSeparator)+os.Getenv("PATH"), "VELA_TEST_GIT="+gitPath, "VELA_TEST_CAPTURE="+probeLog)
	if out, err := probe.CombinedOutput(); err != nil {
		t.Fatalf("probe failed: %v: %s", err, out)
	}
	observed, err := os.ReadFile(probeLog)
	if err != nil {
		t.Fatal(err)
	}
	files := strings.Split(strings.TrimSpace(string(observed)), "\n")
	if len(files) != 1 || filepath.Dir(files[0]) != scratch || !strings.HasPrefix(filepath.Base(files[0]), "vela-index.") {
		t.Fatalf("unexpected temporary files: %q", observed)
	}
	emptyScratch()
	if _, err := run(t.TempDir(), "sh", "-c", script); err == nil {
		t.Fatal("accepted non-repository")
	}
	emptyScratch()
	empty := t.TempDir()
	git(empty, "init")
	if _, err := run(empty, "sh", "-c", script); err == nil {
		t.Fatal("accepted missing index")
	}
	emptyScratch()
	if _, err := os.Stat(filepath.Join(empty, ".git", "index")); !os.IsNotExist(err) {
		t.Fatal("created an index")
	}
	write(empty, "one.txt", "content\n")
	git(empty, "add", "one.txt")
	status = git(empty, "status", "--porcelain=v1")
	before, err = os.ReadFile(filepath.Join(empty, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(empty, "sh", "-c", script); err == nil {
		t.Fatal("accepted missing commit")
	}
	emptyScratch()
	if !bytes.Equal(status, git(empty, "status", "--porcelain=v1")) {
		t.Fatal("status changed without a commit")
	}
	after, err = os.ReadFile(filepath.Join(empty, ".git", "index"))
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(before) != sha256.Sum256(after) {
		t.Fatal("index changed without a commit")
	}
}
