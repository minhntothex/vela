package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"

	"github.com/minhntothex/vela/internal/adapters"
)

const maxProjectFile = adapters.MaxProjectFile

var errProjectFile = adapters.ErrProjectFile

func projectFile(workspace, name string) (data []byte, found bool, err error) {
	return adapters.ProjectFile(workspace, name)
}

// privateCopy writes checked bytes to a file of this user's own, so that Claude
// Code reads what was checked and not what the workspace holds by then.
func privateCopy(data []byte) (path string, remove func(), err error) {
	file, err := os.CreateTemp("", "vela-claude-*")
	if err != nil {
		return "", nil, errors.New("Claude Code temporary file unavailable")
	}
	remove = func() { _ = os.Remove(file.Name()) }
	_, err = file.Write(data)
	if errors.Join(err, file.Close()) != nil {
		remove()
		return "", nil, errors.New("Claude Code temporary file unavailable")
	}
	return file.Name(), remove, nil
}

// projectServers reads the workspace's .mcp.json and the servers it defines.
// Both are empty when there is no file.
func projectServers(workspace string) (data []byte, defined map[string]json.RawMessage, err error) {
	data, found, err := projectFile(workspace, ".mcp.json")
	if err != nil || !found {
		return nil, nil, err
	}
	var file map[string]json.RawMessage
	if json.Unmarshal(data, &file) != nil || file == nil {
		return nil, nil, errProjectFile
	}
	if raw, ok := file["mcpServers"]; ok && json.Unmarshal(raw, &defined) != nil {
		return nil, nil, errProjectFile
	}
	return data, defined, nil
}

// ProjectServers lists the server names of the workspace's .mcp.json.
func ProjectServers(workspace string) ([]string, error) {
	_, defined, err := projectServers(workspace)
	return slices.Sorted(maps.Keys(defined)), err
}

// onlyServers writes a server list that holds the chosen ones of defined, each
// definition as the project wrote it. present are those, missing the rest.
func onlyServers(defined map[string]json.RawMessage, chosen []string) (data []byte, present, missing []string, err error) {
	kept := map[string]json.RawMessage{}
	for _, name := range chosen {
		if definition, ok := defined[name]; ok {
			kept[name] = definition
		} else {
			missing = append(missing, name)
		}
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(map[string]any{"mcpServers": kept}); err != nil {
		return nil, nil, nil, errProjectFile
	}
	return out.Bytes(), slices.Sorted(maps.Keys(kept)), missing, nil
}
