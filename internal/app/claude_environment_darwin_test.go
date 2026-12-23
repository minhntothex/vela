package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
)

// A variable that loads something in spite of Claude Code's flags is not passed
// on. Everything else is, and Codex and command steps keep the whole of it.
func TestClaudeStartsWithoutInheritedLoaders(t *testing.T) {
	dropped := []string{"CLAUDE_CODE_PLUGIN_DIRS", "CLAUDE_ENV_FILE", "CLAUDE_CODE_SHELL_PREFIX", "CLAUDE_CODE_EXTRA_BODY", "CLAUDE_CODE_EFFORT_LEVEL"}
	kept := []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_SHELL", "ANTHROPIC_BASE_URL", "HTTPS_PROXY", "CODEX_HOME"}
	for _, name := range append(append([]string{}, dropped...), kept...) {
		t.Setenv(name, "value-of-"+name)
	}
	c := newCapabilityRun(t, `version: 1
name: Environment
inputs: {task: {type: string}}
steps:
  - {id: first, type: agent, agent: claude, profile: Writer, prompt: go}
  - {id: second, type: agent, agent: codex, profile: Coder, prompt: go}
  - {id: third, type: command, executable: sh, args: [-c, '/usr/bin/env > "$0"', "{{ inputs.task }}"]}
`, "read-only")
	writeScript(t, filepath.Join(c.bin, "claude"), "dir='"+c.trace+"'\n"+`read -r input
/usr/bin/env >"$dir/claude.env"
`+fakeInit+`echo '{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"done"}'
`)
	c.recordingCodex()
	codex := filepath.Join(c.bin, "codex")
	script, err := os.ReadFile(codex)
	check(t, err)
	check(t, os.WriteFile(codex, []byte(strings.Replace(string(script), `: >"$dir/rpc"`, `: >"$dir/rpc"; /usr/bin/env >"$dir/codex.env"`, 1)), 0700))
	c.save(storage.Profile{Name: "Coder", Agent: "codex", Permission: "read-only"})
	c.req.Inputs = map[string]string{"task": filepath.Join(c.trace, "command.env")}
	c.settled(c.start(), storage.Completed)

	read := func(step string) map[string]string {
		t.Helper()
		env := map[string]string{}
		for line := range strings.Lines(c.read(step + ".env")) {
			name, value, _ := strings.Cut(strings.TrimSuffix(line, "\n"), "=")
			env[name] = value
		}
		return env
	}
	for _, step := range []string{"claude", "codex", "command"} {
		env := read(step)
		for _, name := range kept {
			if env[name] != "value-of-"+name {
				t.Errorf("%s: %s = %q", step, name, env[name])
			}
		}
		for _, name := range dropped {
			if _, found := env[name]; found == (step == "claude") {
				t.Errorf("%s: %s passed on: %v", step, name, found)
			}
		}
	}
	// Choosing the environment keeps PWD on the workspace.
	got, err := os.Stat(read("claude")["PWD"])
	check(t, err)
	want, err := os.Stat(c.root)
	check(t, err)
	if !os.SameFile(got, want) {
		t.Errorf("PWD %q", read("claude")["PWD"])
	}
}
