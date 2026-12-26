package agy

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	// TestedVersion is the only AGY version accepted by this adapter.
	TestedVersion = "1.6.4"
	// MaxLineBytes bounds a single JSON-RPC line read from AGY stdout.
	MaxLineBytes = 8 << 20

	// AGY asks its service while it opens a session, seen to take 33 seconds.
	defaultStartTimeout  = 90 * time.Second
	defaultCancelTimeout = 5 * time.Second
	defaultInputGrace    = 15 * time.Second
	defaultTermGrace     = 5 * time.Second
)

// errPrivateDir names no path: it reaches the user as a reason.
var errPrivateDir = errors.New("Vela could not prepare the private folder for Antigravity")

// Level selects which AGY tools and permission rules are enabled for an attempt.
type Level string

const (
	ReadOnly       Level = "read-only"
	WorkspaceWrite Level = "workspace-write"
	RunCommands    Level = "run-commands"
)

// A name that AGY does not know fails every prompt. It knows list_dir, grep_search
// and find_by_name but does not give them to the model.
var levelTools = map[Level][]string{
	ReadOnly:       {"read_file"},
	WorkspaceWrite: {"read_file", "write_file", "edit_file"},
	RunCommands:    {"read_file", "write_file", "edit_file", "run_command"},
}

var knownCommands = map[string]bool{
	"compact":  true,
	"plan":     true,
	"grill-me": true,
	"learn":    true,
	"usage":    true,
}

// ValidWorkspaceRule reports whether workspace can appear in an AGY permission rule.
func ValidWorkspaceRule(workspace string) bool {
	for _, r := range workspace {
		if r < 0x20 || r == 0x7f || strings.ContainsRune("*?[](){},", r) {
			return false
		}
	}
	return true
}

func validateWorkspace(workspace string) error {
	if workspace == "" || !filepath.IsAbs(workspace) {
		return errors.New("AGY requires a resolved absolute workspace path")
	}
	if !ValidWorkspaceRule(workspace) {
		return errors.New("AGY workspace path contains characters that cannot be used in permission rules")
	}
	resolved, err := filepath.EvalSymlinks(workspace)
	if err != nil || resolved != workspace {
		return errors.New("AGY requires a resolved absolute workspace path")
	}
	info, err := os.Stat(workspace)
	if err != nil || !info.IsDir() {
		return errors.New("AGY workspace must be an existing directory")
	}
	return nil
}

func validAttemptDirName(id string) bool {
	if id == "" || id == "." || id == ".." || filepath.Base(id) != id || !fs.ValidPath(id) {
		return false
	}
	for _, r := range id {
		if r < 0x20 || r == 0x7f || r == '/' || r == '\\' {
			return false
		}
	}
	return true
}

type agyPermissions struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
}

type agySettings struct {
	AgentMode               string         `json:"agentMode"`
	AllowNonWorkspaceAccess bool           `json:"allowNonWorkspaceAccess"`
	EnableTerminalSandbox   bool           `json:"enableTerminalSandbox"`
	UseG1Credits            bool           `json:"useG1Credits"`
	ToolPermission          string         `json:"toolPermission"`
	Permissions             agyPermissions `json:"permissions"`
}

func settingsForLevel(workspace string, level Level) (agySettings, error) {
	allow := []string{"read_file(" + workspace + ")"}
	deny := []string{"mcp(*)", "read_url(*)", "execute_url(*)"}
	switch level {
	case ReadOnly:
		deny = append([]string{"write_file(*)", "command(*)"}, deny...)
	case WorkspaceWrite:
		// Leave write_file(*) out of deny so AGY asks permission for writes.
		deny = append([]string{"command(*)"}, deny...)
	case RunCommands:
		// Allow workspace writes directly and let AGY ask permission for commands.
		allow = append(allow, "write_file("+workspace+")")
	default:
		return agySettings{}, errors.New("Unknown AGY permission level")
	}
	return agySettings{
		AgentMode:               "",
		AllowNonWorkspaceAccess: false,
		EnableTerminalSandbox:   true,
		UseG1Credits:            false,
		ToolPermission:          "request-review",
		Permissions: agyPermissions{
			Allow: allow,
			Deny:  deny,
		},
	}, nil
}

func agentDefinitionForLevel(level Level, allowQuestions bool) (string, error) {
	tools, ok := levelTools[level]
	if !ok {
		return "", errors.New("Unknown AGY permission level")
	}
	allTools := slices.Clone(tools)
	if allowQuestions {
		allTools = append(allTools, "ask_question")
	}
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("name: vela\n")
	b.WriteString("description: Vela step\n")
	b.WriteString("excludeDefaultComponents: true\n")
	b.WriteString("tools:\n")
	for _, tool := range allTools {
		b.WriteString("  - ")
		b.WriteString(tool)
		b.WriteByte('\n')
	}
	b.WriteString("---\n")
	b.WriteString("Answer the request.\n")
	return b.String(), nil
}

// createPrivateDir creates <baseDir>/<attemptID> (0700) and fails if it already exists.
func createPrivateDir(baseDir, attemptID string) (string, error) {
	if baseDir == "" || !filepath.IsAbs(baseDir) {
		return "", errors.New("AGY requires an explicit private directory")
	}
	if !validAttemptDirName(attemptID) {
		return "", errors.New("AGY requires a plain attempt ID")
	}
	dir := filepath.Join(baseDir, attemptID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", errPrivateDir
	}
	return dir, nil
}

// writePrivateConfig writes antigravity-cli/settings.json, config/agents/vela.md
// (0600), and creates the empty cwd and tmp directories (0700) inside dir.
func writePrivateConfig(dir, workspace string, level Level, allowQuestions bool) (cwd string, err error) {
	settings, err := settingsForLevel(workspace, level)
	if err != nil {
		return "", err
	}
	settingsData, err := json.Marshal(settings)
	if err != nil {
		return "", errPrivateDir
	}
	agentData, err := agentDefinitionForLevel(level, allowQuestions)
	if err != nil {
		return "", err
	}

	cfgDir := filepath.Join(dir, "antigravity-cli")
	agentsDir := filepath.Join(dir, "config", "agents")
	cwd = filepath.Join(dir, "cwd")
	for _, d := range []string{cfgDir, filepath.Join(dir, "config"), agentsDir, cwd, filepath.Join(dir, "tmp")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", errPrivateDir
		}
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), settingsData, 0o600); err != nil {
		return "", errPrivateDir
	}
	if err := os.WriteFile(filepath.Join(agentsDir, "vela.md"), []byte(agentData), 0o600); err != nil {
		return "", errPrivateDir
	}
	return cwd, nil
}

// preparePrivateDir creates <baseDir>/<attemptID> (0700) with private
// antigravity-cli/settings.json, config/agents/vela.md (0600), and an empty
// neutral cwd directory. It fails if the attempt directory already exists.
func preparePrivateDir(baseDir, attemptID, workspace string, level Level, allowQuestions bool) (dir, cwd string, err error) {
	dir, err = createPrivateDir(baseDir, attemptID)
	if err != nil {
		return "", "", err
	}
	cwd, err = writePrivateConfig(dir, workspace, level, allowQuestions)
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", "", err
	}
	return dir, cwd, nil
}

// toolAllowed also knows manage_task, which AGY adds by itself.
func toolAllowed(level Level, allowQuestions bool, name string) bool {
	if name == "manage_task" {
		return true
	}
	if name == "ask_question" {
		return allowQuestions
	}
	return slices.Contains(levelTools[level], name)
}

// ProjectPromptPrefix is the start of every prompt. The session runs in a
// neutral folder, so the project has to be named.
func ProjectPromptPrefix(level Level, workspace string) string {
	text := "The project folder is " + workspace + ". Use absolute paths inside it."
	if level == RunCommands {
		text += " Commands start in another, empty folder, so change to the project folder first in each command."
	}
	return text
}
