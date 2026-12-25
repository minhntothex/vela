package codex

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/executor"
)

// A refusal ends an attempt before its turn. Its text is fixed, because the
// replies behind it hold server settings and paths.
type refusal string

func (r refusal) Error() string { return string(r) }

const (
	noServerList       refusal = "Codex could not report its configured MCP servers"
	threadRejected     refusal = "Codex rejected the thread settings"
	sessionUnavailable refusal = executor.SessionUnavailable
	noSources          refusal = "Codex did not report which instruction files it loaded"
	sourcesLoaded      refusal = "Codex loaded project instructions although they are off"
	noThreadList       refusal = "Codex could not report the MCP servers of the thread"
	serverLeft         refusal = "Codex kept an MCP server that Vela could not turn off"
	// These two concern turn/start itself.
	requestTooLarge refusal = "The request to Codex is too large to send"
	turnRefused     refusal = "Codex refused to start the turn"
)

const (
	maxServerPages = 64
	// IDs 0 to 3 are initialize, thread/start, turn/start and turn/interrupt.
	configRequest = 4
	listRequest   = 5
	// The listing takes one ID for each page.
	limitRequest = listRequest + maxServerPages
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

// configured returns the mcp_servers table of the configuration that params
// selects, by server name.
func (s *state) configured(ctx context.Context, params map[string]any) (map[string]json.RawMessage, error) {
	var read struct {
		Config *struct {
			Servers map[string]json.RawMessage `json:"mcp_servers"`
		}
	}
	err := s.query(ctx, configRequest, "config/read", params, &read, noServerList)
	if err != nil || read.Config == nil {
		return nil, noServerList
	}
	for _, value := range read.Config.Servers {
		if !object(value, &struct{}{}) {
			return nil, noServerList
		}
	}
	return read.Config.Servers, nil
}

// settings builds the config of thread/start. A switch that is on adds nothing,
// so the user's configuration decides, except that a list of servers turns off
// every other one. off names the servers it turns off, and chosen the listed
// ones that the configuration has.
func (s *state) settings(ctx context.Context, cwd string, a Adapter) (config map[string]any, off, chosen map[string]bool, err error) {
	features := map[string]any{"hooks": false}
	config = map[string]any{"features": features}
	if !a.ProjectInstructions {
		config["project_doc_max_bytes"] = 0
	}
	if !a.Skills {
		config["skills"] = map[string]any{"include_instructions": false, "bundled": map[string]any{"enabled": false}}
	}
	if a.everyServer() {
		return config, nil, nil, nil
	}
	for _, name := range []string{"plugins", "apps", "computer_use", "browser_use"} {
		features[name] = false
	}
	defined, err := s.configured(ctx, map[string]any{"cwd": cwd})
	if err != nil {
		return nil, nil, nil, err
	}
	// An empty mcp_servers table turns nothing off; each server needs its name.
	servers := map[string]any{}
	off, chosen = map[string]bool{}, map[string]bool{}
	for name := range defined {
		if a.MCPServers && slices.Contains(a.Servers, name) {
			chosen[name] = true
			continue
		}
		servers[name], off[name] = map[string]any{"enabled": false}, true
	}
	if len(servers) != 0 {
		config["mcp_servers"] = servers
	}
	if a.MCPServers {
		var missing []string
		for _, name := range a.Servers {
			if !chosen[name] {
				missing = append(missing, name)
			}
		}
		if len(missing) != 0 {
			s.emit(executor.Event{Kind: executor.Activity, Text: "MCP servers left out, not in the Codex configuration: " + adapters.QuoteList(missing)})
		}
	}
	return config, off, chosen, nil
}

// ServerNames lists the MCP servers of the user's own Codex configuration, read
// by an app server started in dir. It opens no thread and no turn.
func (a Adapter) ServerNames(ctx context.Context, dir string) (names []string, err error) {
	if a.Transport == nil {
		return nil, errors.New("Codex transport required")
	}
	ctx, cancel := context.WithTimeout(ctx, startupLimit)
	defer cancel()
	session, err := a.Transport.Open(ctx, dir)
	if errors.Is(err, executor.ErrCleanup) {
		return nil, ErrCleanup
	}
	if err != nil || session == nil {
		return nil, errors.New("Codex App Server startup failed")
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownLimit)
		defer cancel()
		if session.Close(closeCtx) != nil {
			names, err = nil, ErrCleanup
		}
	}()
	s := state{session: session, emit: func(executor.Event) {}}
	if _, err := s.handshake(ctx); err != nil {
		return nil, err
	}
	defined, err := s.configured(ctx, map[string]any{})
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(defined)), nil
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

// checkServers requires every server of the thread to be a chosen one of the
// configuration, or one Vela turned off, reported as disabled and without tools.
// A server that is still starting has no tools either, so the name, the status
// and the start-up notices all count.
func (s *state) checkServers(ctx context.Context, off, chosen map[string]bool) error {
	params := map[string]any{"threadId": s.thread}
	cursors := map[string]bool{}
	for page := range maxServerPages {
		var list struct {
			Data *[]struct {
				Name          string
				Tools         map[string]json.RawMessage
				RuntimeStatus string
				PluginID      string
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
			// A plugin's server is not the configured one of the same name.
			if chosen[server.Name] && server.PluginID == "" {
				continue
			}
			if !off[server.Name] || len(server.Tools) != 0 || server.RuntimeStatus != "disabled" {
				return serverLeft
			}
		}
		if list.NextCursor == nil {
			if slices.ContainsFunc(s.started, func(name string) bool { return !chosen[name] }) {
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
