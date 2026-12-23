package process

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const systemPath = "/usr/bin:/bin:/usr/sbin:/sbin"

// printPath sets PATH as startup files would, then runs Vela's own script.
func printPath(value string) string {
	return "PATH='" + value + "'; export PATH\n/bin/sh -c \"$4\"\n"
}

func script(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// loadPath runs LoadShellPath against a stand-in shell, with current as PATH.
func loadPath(t *testing.T, current, body string) (stop func()) {
	t.Helper()
	home := t.TempDir()
	body = "[ \"$1 $2 $3\" = '-l -i -c' ] || exit 9\n" + body
	t.Setenv("SHELL", script(t, filepath.Join(home, "shell"), body))
	t.Setenv("HOME", home)
	t.Setenv("PATH", current)
	stop = LoadShellPath()
	// Runs before Setenv restores PATH.
	t.Cleanup(func() {
		stop()
		pathReady = nil
	})
	return stop
}

func loadedPath(t *testing.T) string {
	t.Helper()
	if err := waitPath(t.Context()); err != nil {
		t.Fatal(err)
	}
	return os.Getenv("PATH")
}

func TestShellPath(t *testing.T) {
	for _, tc := range []struct{ name, current, body, want string }{
		{"replaced and merged", systemPath, printPath("/opt/tools/bin:/usr/bin"),
			"/opt/tools/bin:/usr/bin:/bin:/usr/sbin:/sbin"},
		{"empty current", "", printPath("/opt/tools/bin:/usr/bin"), "/opt/tools/bin:/usr/bin"},
		{"usr local is a system folder", "/usr/local/bin:/usr/bin", printPath("/opt/tools/bin"),
			"/opt/tools/bin:/usr/local/bin:/usr/bin"},
		{"noise", "/usr/bin", "printf 'Welcome\\nPATH=/noise/bin\\n/noise/bin\\n'\nprintf 'no newline'\n" +
			printPath("/opt/tools/bin") + "printf 'PATH=/noise/bin\\n/noise/bin\\n'\n",
			"/opt/tools/bin:/usr/bin"},
		{"relative, empty and duplicate entries", "/usr/bin:/usr/bin",
			printPath("relative::.:/opt/a:/opt/a:/usr/bin:../b:/opt/b:"), "/opt/a:/usr/bin:/opt/b"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			loadPath(t, tc.current, tc.body)
			if got := loadedPath(t); got != tc.want {
				t.Fatalf("PATH = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestShellPathFailures(t *testing.T) {
	for _, tc := range []struct{ name, body string }{
		{"no marker", "echo /opt/tools/bin\n"},
		{"non-zero exit", printPath("/opt/tools/bin") + "exit 3\n"},
		{"over the limit", "/usr/bin/head -c 70000 /dev/zero\n" + printPath("/opt/tools/bin")},
		{"newline", printPath("/opt/a\n/opt/b")},
		{"no absolute entry", printPath("bin:.")},
		{"empty", printPath("")},
		{"hang", "/bin/sleep 30\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "hang" {
				limit := shellLimit
				shellLimit = 500 * time.Millisecond
				t.Cleanup(func() { shellLimit = limit })
			}
			var logged bytes.Buffer
			flags := log.Flags()
			log.SetOutput(&logged)
			log.SetFlags(0)
			t.Cleanup(func() { log.SetOutput(os.Stderr); log.SetFlags(flags) })
			started := time.Now()
			loadPath(t, systemPath, tc.body)
			if got := loadedPath(t); got != systemPath {
				t.Fatalf("PATH = %q", got)
			}
			if elapsed := time.Since(started); tc.name == "hang" && elapsed > 5*time.Second {
				t.Fatalf("waited %s", elapsed)
			}
			// One fixed line: nothing the shell printed.
			if got := logged.String(); got != "cannot read PATH from the login shell; keeping the current PATH\n" {
				t.Fatalf("log = %q", got)
			}
		})
	}
}

func TestShellPathLeftChild(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	loadPath(t, systemPath, "/bin/sleep 30 &\necho $! > '"+pidFile+"'\n"+printPath("/opt/tools/bin"))
	if got := loadedPath(t); !strings.HasPrefix(got, "/opt/tools/bin:") {
		t.Fatalf("PATH = %q", got)
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("child still there: %v", err)
	}
}

func TestShellPathRicherPath(t *testing.T) {
	ran := filepath.Join(t.TempDir(), "ran")
	current := t.TempDir() + ":" + systemPath
	loadPath(t, current, ": > '"+ran+"'\n")
	if pathReady != nil || os.Getenv("PATH") != current {
		t.Fatal("a PATH beyond the system folders started a shell")
	}
	if _, err := os.Stat(ran); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shell ran: %v", err)
	}
}

func TestMergePathRefusesNUL(t *testing.T) {
	if _, err := mergePath("M\n/opt/a\x00\nM\n", "M", nil); err == nil {
		t.Fatal("accepted a NUL")
	}
}

func TestUserShell(t *testing.T) {
	dir := t.TempDir()
	good := script(t, filepath.Join(dir, "good"), "")
	plain := filepath.Join(dir, "plain")
	if err := os.WriteFile(plain, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for shell, want := range map[string]string{
		good: good, "": "/bin/zsh", "zsh": "/bin/zsh", dir: "/bin/zsh", plain: "/bin/zsh",
		filepath.Join(dir, "absent"): "/bin/zsh",
	} {
		if got := userShell(shell); got != want {
			t.Errorf("userShell(%q) = %q, want %q", shell, got, want)
		}
	}
}

// Every way to look up or start a program waits, and sees the new PATH.
func TestWaitForShellPath(t *testing.T) {
	bin := t.TempDir()
	tool := script(t, filepath.Join(bin, "vela-tool"), "")
	want := bin + ":" + systemPath
	slow := "/bin/sleep 0.3\n" + printPath(bin)
	drop := []string{"VELA_DROPPED"} // Makes the environment be copied.
	for name, got := range map[string]func(*testing.T) string{
		"resolve": func(t *testing.T) string {
			path, err := Resolve("vela-tool")
			if err != nil || path != tool {
				t.Fatalf("Resolve = %q, %v", path, err)
			}
			return os.Getenv("PATH")
		},
		"probe": func(t *testing.T) string {
			out, err := Probe(t.Context(), "/usr/bin/printenv", drop, "PATH")
			if err != nil {
				t.Fatal(err)
			}
			return strings.TrimSuffix(string(out), "\n")
		},
		"stdio": func(t *testing.T) string {
			s, err := OpenStdio(t.Context(), "/usr/bin/printenv", t.TempDir(), 1<<16, drop, "PATH")
			if err != nil {
				t.Fatal(err)
			}
			line, err := s.Receive(t.Context())
			if closeErr := s.Close(t.Context()); err != nil || closeErr != nil {
				t.Fatal(err, closeErr)
			}
			return string(line)
		},
		"run": func(t *testing.T) string {
			var out bytes.Buffer
			cmd := exec.Command("/usr/bin/printenv", "PATH")
			cmd.Stdout = &out
			if err := Run(t.Context(), cmd); err != nil {
				t.Fatal(err)
			}
			return strings.TrimSuffix(out.String(), "\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			loadPath(t, systemPath, slow)
			if got := got(t); got != want {
				t.Fatalf("PATH = %q, want %q", got, want)
			}
		})
	}
}

func TestCancelWhileWaitingForShellPath(t *testing.T) {
	stop := loadPath(t, systemPath, "/bin/sleep 30\n")
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	if err := Run(ctx, exec.Command("/usr/bin/true")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run = %v", err)
	}
	if _, err := OpenStdio(ctx, "/usr/bin/true", t.TempDir(), 1<<16, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("OpenStdio = %v", err)
	}
	if _, err := Probe(ctx, "/usr/bin/true", nil); err == nil {
		t.Fatal("Probe ran")
	}
	// Quitting ends the shell and releases whatever still waits.
	stop()
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("took %s", elapsed)
	}
	if got := loadedPath(t); got != systemPath {
		t.Fatalf("PATH = %q", got)
	}
}

// An npm-installed CLI is a script that looks its interpreter up on PATH.
func TestShellPathFindsInterpreter(t *testing.T) {
	bin := t.TempDir()
	script(t, filepath.Join(bin, "velanode"), "echo ran\n")
	tool := filepath.Join(bin, "tool")
	if err := os.WriteFile(tool, []byte("#!/usr/bin/env velanode\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", systemPath)
	if _, err := Probe(t.Context(), tool, nil); err == nil {
		t.Fatal("found the interpreter without the shell's PATH")
	}
	loadPath(t, systemPath, printPath(bin))
	out, err := Probe(t.Context(), tool, nil)
	if err != nil || string(out) != "ran\n" {
		t.Fatalf("Probe = %q, %v", out, err)
	}
}
