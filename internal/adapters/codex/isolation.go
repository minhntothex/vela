package codex

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
)

// A refusal ends an attempt before its turn. Its text is fixed, because the
// replies behind it hold server settings and paths.
type refusal string

func (r refusal) Error() string { return string(r) }

const (
	noServerList   refusal = "Codex could not report its configured MCP servers"
	threadRejected refusal = "Codex rejected the thread settings"
	noSources      refusal = "Codex did not report which instruction files it loaded"
	sourcesLoaded  refusal = "Codex loaded project instructions although they are off"
	noThreadList   refusal = "Codex could not report the MCP servers of the thread"
	serverLeft     refusal = "Codex kept an MCP server that Vela could not turn off"
	// These two concern turn/start itself.
	requestTooLarge refusal = "The request to Codex is too large to send"
	turnRefused     refusal = "Codex refused to start the turn"
)

const (
	maxServerPages = 64
	// IDs 0 to 3 are initialize, thread/start, turn/start and turn/interrupt.
	configRequest = 4
	listRequest   = 5
)

// query sends one request that a switch depends on. Every failure refuses the
// attempt: a Codex that cannot answer is not trusted.
func (s *state) query(ctx context.Context, id int, method string, params, dst any, reason refusal) error {
	if err := s.send(ctx, request(id, method, params)); err != nil {
		return reason
	}
	f, err := s.wait(ctx, "n:"+strconv.Itoa(id))
	if err != nil || len(f.Error) != 0 || !object(f.Result, dst) {
		return reason
	}
	return nil
}

// settings builds the config of thread/start. A switch that is on adds nothing,
// so the user's configuration decides. off names the servers it turns off.
func (s *state) settings(ctx context.Context, cwd string, a Adapter) (config map[string]any, off map[string]bool, err error) {
	features := map[string]any{"hooks": false}
	config = map[string]any{"features": features}
	if !a.ProjectInstructions {
		config["project_doc_max_bytes"] = 0
	}
	if !a.Skills {
		config["skills"] = map[string]any{"include_instructions": false, "bundled": map[string]any{"enabled": false}}
	}
	if a.MCPServers {
		return config, nil, nil
	}
	for _, name := range []string{"plugins", "apps", "computer_use", "browser_use"} {
		features[name] = false
	}
	var read struct {
		Config *struct {
			Servers map[string]json.RawMessage `json:"mcp_servers"`
		}
	}
	err = s.query(ctx, configRequest, "config/read", map[string]any{"cwd": cwd}, &read, noServerList)
	if err != nil || read.Config == nil {
		return nil, nil, noServerList
	}
	// An empty mcp_servers table turns nothing off; each server needs its name.
	servers := map[string]any{}
	off = map[string]bool{}
	for name, value := range read.Config.Servers {
		if !object(value, &struct{}{}) {
			return nil, nil, noServerList
		}
		servers[name], off[name] = map[string]any{"enabled": false}, true
	}
	if len(servers) != 0 {
		config["mcp_servers"] = servers
	}
	return config, off, nil
}

// checkInstructions requires every loaded instruction file to lie outside the
// repository of the workspace. A file directly in the Codex home is the user's
// own, even when a repository contains that home.
func checkInstructions(raw json.RawMessage, workspace, home string) error {
	// An absent field, null and another shape all leave the files unknown.
	var sources *[]string
	if json.Unmarshal(raw, &sources) != nil {
		return noSources
	}
	if sources == nil {
		return noSources
	}
	if len(*sources) == 0 {
		return nil
	}
	root, err := repositoryRoot(workspace)
	if err != nil {
		return noSources
	}
	personal, personalErr := os.Stat(home)
	for _, path := range *sources {
		if !filepath.IsAbs(path) {
			return noSources
		}
		if dir, err := os.Stat(filepath.Dir(path)); personalErr == nil && err == nil && os.SameFile(dir, personal) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			return noSources
		}
		if within(path, root) || within(resolved, root) {
			return sourcesLoaded
		}
	}
	return nil
}

// repositoryRoot is the nearest directory that holds .git, else the workspace.
func repositoryRoot(workspace string) (os.FileInfo, error) {
	workspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return nil, err
	}
	for dir := workspace; ; dir = filepath.Dir(dir) {
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return os.Stat(dir)
		}
		if dir == filepath.Dir(dir) {
			return os.Stat(workspace)
		}
	}
}

// within compares files, not names, so links and letter case cannot hide root.
func within(path string, root os.FileInfo) bool {
	for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
		if info, err := os.Stat(dir); err == nil && os.SameFile(info, root) {
			return true
		}
		if dir == filepath.Dir(dir) {
			return false
		}
	}
}

// checkServers requires every server of the thread to be one Vela turned off,
// reported as disabled and without tools. A server that is still starting has no
// tools either, so the name, the status and the start-up notices all count.
func (s *state) checkServers(ctx context.Context, off map[string]bool) error {
	params := map[string]any{"threadId": s.thread}
	cursors := map[string]bool{}
	for page := range maxServerPages {
		var list struct {
			Data *[]struct {
				Name          string
				Tools         map[string]json.RawMessage
				RuntimeStatus string
			}
			NextCursor *string
		}
		if err := s.query(ctx, listRequest+page, "mcpServerStatus/list", params, &list, noThreadList); err != nil {
			return err
		}
		if list.Data == nil {
			return noThreadList
		}
		for _, server := range *list.Data {
			if server.Tools == nil {
				return noThreadList
			}
			if !off[server.Name] || len(server.Tools) != 0 || server.RuntimeStatus != "disabled" {
				return serverLeft
			}
		}
		if list.NextCursor == nil {
			if s.serverStarted {
				return serverLeft
			}
			return nil
		}
		if cursors[*list.NextCursor] {
			break
		}
		cursors[*list.NextCursor] = true
		params["cursor"] = *list.NextCursor
	}
	return noThreadList
}
