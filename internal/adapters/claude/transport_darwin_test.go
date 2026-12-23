package claude

import (
	"os"
	"path/filepath"
	"testing"
)

// The version and sign-in checks start Claude Code too.
func TestProbeStartsWithoutInheritedLoaders(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "claude")
	script := "#!/bin/sh\necho \"${CLAUDE_CODE_PLUGIN_DIRS-gone} ${CLAUDE_ENV_FILE-gone} ${CLAUDE_CODE_SHELL_PREFIX-gone} ${CLAUDE_CODE_EXTRA_BODY-gone} ${CLAUDE_CODE_EFFORT_LEVEL-gone} $CLAUDE_CONFIG_DIR\"\n"
	if err := os.WriteFile(bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CLAUDE_CODE_PLUGIN_DIRS", "CLAUDE_ENV_FILE", "CLAUDE_CODE_SHELL_PREFIX", "CLAUDE_CODE_EXTRA_BODY", "CLAUDE_CODE_EFFORT_LEVEL"} {
		t.Setenv(name, "set")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "kept")
	transport, err := NewProcessTransport(bin)
	if err != nil {
		t.Fatal(err)
	}
	_, out, err := transport.Probe(t.Context(), "--version")
	if err != nil || string(out) != "gone gone gone gone gone kept\n" {
		t.Fatalf("%q %v", out, err)
	}
}
