package claude

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"unicode/utf8"
)

const maxProjectFile = 64 << 10

var errProjectFile = errors.New("unusable project file")

// projectFile reads name at the top of the workspace. found is false when there
// is none. Anything but a regular UTF-8 file of its own, at most 64 KiB, is an
// error: a link could put a file from outside the workspace into the request.
func projectFile(workspace, name string) (data []byte, found bool, err error) {
	path := filepath.Join(workspace, name)
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil || !info.Mode().IsRegular() || !singleLink(info) {
		return nil, false, errProjectFile
	}
	file, err := openNoFollow(path)
	if err != nil {
		return nil, false, errProjectFile
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, false, errProjectFile
	}
	data, err = io.ReadAll(io.LimitReader(file, maxProjectFile+1))
	if err != nil || len(data) > maxProjectFile || !utf8.Valid(data) {
		return nil, false, errProjectFile
	}
	return data, true, nil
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

// mcpServers lists the server names of a .mcp.json file.
func mcpServers(data []byte) ([]string, error) {
	var file, servers map[string]json.RawMessage
	if json.Unmarshal(data, &file) != nil || file == nil {
		return nil, errProjectFile
	}
	if raw, ok := file["mcpServers"]; ok && json.Unmarshal(raw, &servers) != nil {
		return nil, errProjectFile
	}
	return slices.Sorted(maps.Keys(servers)), nil
}
