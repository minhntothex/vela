package claude

import (
	"encoding/json"
	"slices"
	"strings"
)

// Level says which built-in tools a run gets. The zero value is ReadOnly.
type Level string

const (
	ReadOnly       Level = "read-only"
	ReadFiles      Level = "read-files"
	WorkspaceWrite Level = "workspace-write"
	RunCommands    Level = "run-commands"
)

var levelTools = map[Level][]string{
	"":             nil,
	ReadOnly:       nil,
	ReadFiles:      {"Read", "Glob", "Grep"},
	WorkspaceWrite: {"Read", "Edit", "Write", "Glob", "Grep"},
	RunCommands:    {"Read", "Edit", "Write", "Glob", "Grep", "Bash"},
}

// toolPrefix starts the name of every tool of an MCP server. Claude Code
// replaces other characters of the server name with an underscore.
func toolPrefix(server string) string {
	return "mcp__" + strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, server) + "__"
}

// askBash makes Claude Code ask before a command it would run by itself.
const askBash = `{"permissions":{"ask":["Bash"]}}`

// expected reports whether the first frame lists exactly the built-in tools of
// this run, no other MCP server, no skill, and no command but the prompts of
// those servers. A tool, server or skill list it does not have is not an empty
// list. Plugins are not checked: Claude Code always lists its own.
func (t *turn) expected(line []byte) bool {
	var start struct {
		Tools    *[]string
		Servers  *[]struct{ Name string } `json:"mcp_servers"`
		Skills   *[]json.RawMessage
		Commands []string `json:"slash_commands"`
	}
	if json.Unmarshal(line, &start) != nil || start.Tools == nil || start.Servers == nil ||
		start.Skills == nil || len(*start.Skills) != 0 {
		return false
	}
	for _, server := range *start.Servers {
		if !slices.Contains(t.servers, server.Name) {
			return false
		}
	}
	fromServer := func(name string) bool {
		return slices.ContainsFunc(t.servers, func(server string) bool { return strings.HasPrefix(name, toolPrefix(server)) })
	}
	if slices.ContainsFunc(start.Commands, func(command string) bool { return !fromServer(command) }) {
		return false
	}
	builtIn := slices.DeleteFunc(*start.Tools, fromServer)
	slices.Sort(builtIn)
	return slices.Equal(builtIn, slices.Sorted(slices.Values(t.tools)))
}
