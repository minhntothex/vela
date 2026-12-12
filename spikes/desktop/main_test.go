package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDiscover(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "CLI tools Δ")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	name := "codex"
	if runtime.GOOS == "windows" {
		t.Setenv("PATHEXT", ".EXE")
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), nil, 0700); err != nil {
		t.Fatal(err)
	}
	if got := discover("codex"); got != "found" {
		t.Errorf("codex = %q, want found", got)
	}
	if got := discover("claude"); got != "missing" {
		t.Errorf("claude = %q, want missing", got)
	}
}
