package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	agySessionNew     = "00000000-0000-4000-8000-000000000001"
	agySessionFork    = "00000000-0000-4000-8000-000000000002"
	agySessionFork2   = "00000000-0000-4000-8000-000000000003"
	agySessionForeign = "00000000-0000-4000-8000-000000000099"
)

// runAGYChild runs in its own process group (set by parent) to simulate a
// command launched by AGY. It writes its PID and exits on its own within 60s.
func runAGYChild(args []string) {
	if len(args) < 2 {
		os.Exit(2)
	}
	pidFile := args[0]
	secs, err := strconv.Atoi(args[1])
	if err != nil || secs < 0 || secs > 60 {
		os.Exit(2)
	}
	if pidFile != "" {
		tmp := pidFile + ".tmp"
		must(os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0600))
		must(os.Rename(tmp, pidFile))
	}
	if secs > 0 {
		time.Sleep(time.Duration(secs) * time.Second)
	}
}

func runAGY(mode string, args []string) {
	if len(args) == 1 && args[0] == "--version" {
		if mode == "version" {
			fmt.Println("1.6.5")
		} else {
			fmt.Println("1.6.4")
		}
		return
	}
	if len(args) == 2 && args[0] == "usage" && args[1] == "--json" {
		runAGYUsage(mode)
		return
	}
	// Exact flag order required by the design.
	if len(args) != 7 ||
		args[0] != "acp" ||
		args[1] != "--stdio" ||
		args[2] != "--sandbox" ||
		args[3] != "--disable-telemetry" ||
		!strings.HasPrefix(args[4], "--gemini-dir=") ||
		args[5] != "--agent" ||
		args[6] != "vela" {
		os.Exit(2)
	}
	if os.Getenv("AGY_CLI_DISABLE_AUTO_UPDATE") != "1" {
		os.Exit(2)
	}
	geminiDir := strings.TrimPrefix(args[4], "--gemini-dir=")
	if geminiDir == "" {
		os.Exit(2)
	}
	validateAGYConfig(geminiDir)
	runAGYACP(mode, geminiDir)
}

func runAGYUsage(mode string) {
	if mode == "usage-broken" {
		fmt.Println("not valid json {")
		return
	}
	fiveHourRemaining := 0.75
	if mode == "limit" || mode == "limit-no-usage" {
		fiveHourRemaining = 0
	}
	// Real usage --json shape with synthetic values. The five-hour reset lies ahead: Vela ignores far ones.
	fmt.Printf(`{"conversation_id":"","status":"SUCCESS","response":"Example text","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"description":"Example text","groups":[{"name":"Gemini Models","description":"Example text","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","description":"Example text","window":"weekly","remaining_fraction":0.5,"reset_time":"2030-01-08T00:00:00Z"},{"id":"gemini-5h","name":"Five Hour Limit Remaining","description":"Example text","window":"5h","remaining_fraction":%v,"reset_time":"%s"}]},{"name":"Claude and GPT models","description":"Example text","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","description":"Example text","window":"weekly","remaining_fraction":0,"reset_time":"2030-01-08T00:00:00Z"},{"id":"3p-5h","name":"Five Hour Limit Remaining","description":"Example text","window":"5h","disabled":true,"remaining_fraction":1}]}]}}}`+"\n", fiveHourRemaining, time.Now().Add(5*time.Hour).UTC().Format(time.RFC3339))
}

func validateAGYConfig(dir string) {
	settingsPath := filepath.Join(dir, "antigravity-cli", "settings.json")
	checkPrivateFile(settingsPath)
	rawSettings, err := os.ReadFile(settingsPath)
	must(err)
	var settings struct {
		AllowNonWorkspaceAccess *bool `json:"allowNonWorkspaceAccess"`
		UseG1Credits            *bool `json:"useG1Credits"`
		EnableTerminalSandbox   *bool `json:"enableTerminalSandbox"`
		Permissions             struct {
			Deny []string `json:"deny"`
		} `json:"permissions"`
	}
	must(json.Unmarshal(rawSettings, &settings))
	if settings.AllowNonWorkspaceAccess == nil || *settings.AllowNonWorkspaceAccess ||
		settings.UseG1Credits == nil || *settings.UseG1Credits ||
		settings.EnableTerminalSandbox == nil || !*settings.EnableTerminalSandbox {
		os.Exit(2)
	}
	for _, want := range []string{"mcp(*)", "read_url(*)", "execute_url(*)"} {
		if !slices.Contains(settings.Permissions.Deny, want) {
			os.Exit(2)
		}
	}

	agentPath := filepath.Join(dir, "config", "agents", "vela.md")
	checkPrivateFile(agentPath)
	rawAgent, err := os.ReadFile(agentPath)
	must(err)
	frontmatter := extractFrontmatter(rawAgent)
	var agent struct {
		ExcludeDefaultComponents *bool    `yaml:"excludeDefaultComponents"`
		Tools                    []string `yaml:"tools"`
	}
	must(yaml.Unmarshal(frontmatter, &agent))
	if agent.ExcludeDefaultComponents == nil || !*agent.ExcludeDefaultComponents || len(agent.Tools) == 0 {
		os.Exit(2)
	}
	for _, forbidden := range []string{"search_web", "invoke_subagent", "schedule", "generate_image"} {
		if slices.Contains(agent.Tools, forbidden) {
			os.Exit(2)
		}
	}
}

func checkPrivateFile(path string) {
	info, err := os.Stat(path)
	must(err)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		os.Exit(2)
	}
}

func extractFrontmatter(data []byte) []byte {
	data = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
	if !bytes.HasPrefix(data, []byte("---\n")) {
		os.Exit(2)
	}
	rest := data[4:]
	end := bytes.Index(rest, []byte("\n---"))
	if end < 0 {
		os.Exit(2)
	}
	return rest[:end]
}

type agyRPC struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

type agyServer struct {
	in          *bufio.Scanner
	mode        string
	sessionID   string
	curModel    string
	curEffort   string
	seenIDs     map[int]bool
	agentReqSeq int
	modelReqID  int
}

func (s *agyServer) readMessage() (agyRPC, bool) {
	if !s.in.Scan() {
		if err := s.in.Err(); err != nil {
			os.Exit(2)
		}
		return agyRPC{}, false
	}
	var msg agyRPC
	if err := json.Unmarshal(s.in.Bytes(), &msg); err != nil || msg.JSONRPC != "2.0" {
		os.Exit(2)
	}
	return msg, true
}

func (s *agyServer) requireClientID(raw json.RawMessage) int {
	if len(raw) == 0 {
		os.Exit(2)
	}
	var id int
	if err := json.Unmarshal(raw, &id); err != nil || id <= 0 || s.seenIDs[id] {
		os.Exit(2)
	}
	s.seenIDs[id] = true
	return id
}

func (s *agyServer) nextAgentID() string {
	s.agentReqSeq++
	return strconv.Itoa(s.agentReqSeq)
}

func (s *agyServer) writeLine(line string) {
	_, err := io.WriteString(os.Stdout, line+"\n")
	must(err)
}

func (s *agyServer) sendResult(id int, result any) {
	resBytes, err := json.Marshal(result)
	must(err)
	// Real AGY replies place "id" last.
	s.writeLine(fmt.Sprintf(`{"jsonrpc":"2.0","result":%s,"id":%d}`, resBytes, id))
}

func (s *agyServer) sendError(id int, code int, message string) {
	msgBytes, err := json.Marshal(message)
	must(err)
	// Documented/unknown JSON-RPC error shape (never captured in real traffic).
	s.writeLine(fmt.Sprintf(`{"jsonrpc":"2.0","error":{"code":%d,"message":%s},"id":%d}`, code, msgBytes, id))
}

func (s *agyServer) sendUpdate(sessionID string, update any) {
	updBytes, err := json.Marshal(update)
	must(err)
	sidBytes, err := json.Marshal(sessionID)
	must(err)
	s.writeLine(fmt.Sprintf(`{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":%s,"update":%s}}`, sidBytes, updBytes))
}

func (s *agyServer) sendRequest(method string, params any) (string, agyRPC) {
	reqID := s.nextAgentID()
	pBytes, err := json.Marshal(params)
	must(err)
	mBytes, err := json.Marshal(method)
	must(err)
	s.writeLine(fmt.Sprintf(`{"jsonrpc":"2.0","method":%s,"params":%s,"id":%q}`, mBytes, pBytes, reqID))
	reply, ok := s.readMessage()
	if !ok {
		os.Exit(2)
	}
	var gotID string
	if err := json.Unmarshal(reply.ID, &gotID); err != nil || gotID != reqID {
		os.Exit(2)
	}
	return reqID, reply
}

func (s *agyServer) configOptions() []map[string]any {
	return []map[string]any{
		{
			"id": "model", "name": "Model", "category": "model", "type": "select",
			"currentValue": s.curModel,
			"options": []map[string]any{
				{"value": "gemini-4-neon", "name": "Gemini Neon"},
				{"value": "gemini-4-carbon", "name": "Gemini Carbon"},
				{"value": "gemini-4-hydrogen", "name": "Gemini Hydrogen"},
			},
		},
		{
			"id": "thought_level", "name": "Thinking Level", "category": "thought_level", "type": "select",
			"currentValue": s.curEffort,
			"options": []map[string]any{
				{"value": "low", "name": "Low"},
				{"value": "medium", "name": "Medium"},
				{"value": "high", "name": "High"},
				{"value": "xhigh", "name": "Extra"},
			},
		},
		{
			"id": "mode", "name": "Mode", "category": "mode", "type": "select",
			"currentValue": "default",
			"options": []map[string]any{
				{"value": "default", "name": "Default", "description": "Ask before edits and commands, per your permission settings."},
			},
		},
	}
}

func (s *agyServer) sessionResult() map[string]any {
	return map[string]any{
		"sessionId": s.sessionID,
		"models": map[string]any{
			"availableModels": []map[string]any{
				{"modelId": "gemini-4-neon-high", "name": "Gemini Neon (High)"},
				{"modelId": "gemini-4-hydrogen-low", "name": "Gemini Hydrogen (Low)"},
				{"modelId": "gemini-4-carbon-medium", "name": "Gemini Carbon (Medium)"},
			},
			"currentModelId": "gemini-4-neon-high",
		},
		"modes": map[string]any{
			"currentModeId": "default",
			"availableModes": []map[string]any{
				{"id": "default", "name": "Default", "description": "Ask before edits and commands, per your permission settings."},
			},
		},
		"configOptions": s.configOptions(),
		"_meta": map[string]any{
			"antigravity": map[string]any{
				"tier": map[string]any{"name": "Example Tier", "id": "example-tier", "upgradeUri": "https://antigravity.google/g1-upgrade"},
			},
		},
	}
}

func runAGYACP(mode, geminiDir string) {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 4096), 16<<20)
	s := &agyServer{
		in:        in,
		mode:      mode,
		curModel:  "gemini-4-neon",
		curEffort: "high",
		seenIDs:   make(map[int]bool),
	}

	// Step 1: initialize with form elicitation capability.
	msg, ok := s.readMessage()
	if !ok || msg.Method != "initialize" {
		os.Exit(2)
	}
	initID := s.requireClientID(msg.ID)
	var initParams struct {
		ProtocolVersion    int `json:"protocolVersion"`
		ClientCapabilities struct {
			Elicitation *struct {
				Form json.RawMessage `json:"form"`
			} `json:"elicitation"`
		} `json:"clientCapabilities"`
	}
	must(json.Unmarshal(msg.Params, &initParams))
	if initParams.ProtocolVersion != 1 || initParams.ClientCapabilities.Elicitation == nil || len(initParams.ClientCapabilities.Elicitation.Form) == 0 {
		os.Exit(2)
	}
	version := "1.6.4"
	if s.mode == "version" {
		version = "1.6.5"
	}
	s.sendResult(initID, map[string]any{
		"protocolVersion": 1,
		"agentCapabilities": map[string]any{
			"loadSession":         true,
			"load_session":        true,
			"promptCapabilities":  map[string]any{"image": true, "audio": true, "embeddedContext": true},
			"sessionCapabilities": map[string]any{"resume": map[string]any{}, "close": map[string]any{}, "load": map[string]any{}, "list": map[string]any{}, "additionalDirectories": map[string]any{}, "fork": map[string]any{}},
			"mcpCapabilities":     map[string]any{"http": true},
			"auth":                map[string]any{"logout": map[string]any{}},
			"_meta":               map[string]any{"antigravity": map[string]any{"tier": true, "systemPrompt": map[string]any{"append": true}, "autoReview": true, "turnUsage": true}},
		},
		"agentInfo": map[string]any{"name": "Antigravity ACP Server", "version": version},
		"authMethods": []map[string]any{
			{"id": "oauth-personal", "name": "Continue with Google", "description": "Log in with your Google account"},
		},
	})

	// Step 2: session/new or session/fork with empty neutral cwd != project.
	msg, ok = s.readMessage()
	if !ok || (msg.Method != "session/new" && msg.Method != "session/fork") {
		os.Exit(2)
	}
	sessReqID := s.requireClientID(msg.ID)
	var sessParams struct {
		SessionID  string   `json:"sessionId"`
		Cwd        string   `json:"cwd"`
		MCPServers []string `json:"mcpServers"`
	}
	must(json.Unmarshal(msg.Params, &sessParams))
	validateNeutralCwd(sessParams.Cwd)
	if msg.Method == "session/fork" && strings.TrimSpace(sessParams.SessionID) == "" {
		os.Exit(2)
	}
	if mode == "no-login" && msg.Method == "session/new" {
		// Documented error shape (-32000 Authentication required); never captured in real traffic.
		s.sendError(sessReqID, -32000, "Authentication required")
		s.drainEOF()
		return
	}
	if mode == "no-session" && msg.Method == "session/fork" {
		// Documented error shape (-32002 Session not found); never captured in real traffic.
		s.sendError(sessReqID, -32002, "Session not found: "+sessParams.SessionID)
		s.drainEOF()
		return
	}
	convDir := filepath.Join(geminiDir, "antigravity-cli", "conversations")
	if msg.Method == "session/fork" {
		prevFile := filepath.Join(convDir, sessParams.SessionID+".json")
		if _, err := os.Stat(prevFile); err != nil {
			s.sendError(sessReqID, -32002, "Session not found: "+sessParams.SessionID)
			s.drainEOF()
			return
		}
		switch {
		case mode == "fork-same-id":
			s.sessionID = sessParams.SessionID
		case sessParams.SessionID == agySessionFork:
			s.sessionID = agySessionFork2
		default:
			s.sessionID = agySessionFork
		}
		// Fork resets model and effort back to defaults.
		s.curModel = "gemini-4-neon"
		s.curEffort = "high"
	} else {
		s.sessionID = agySessionNew
	}
	must(os.MkdirAll(convDir, 0o700))
	must(os.WriteFile(filepath.Join(convDir, s.sessionID+".json"), []byte(`{"sessionId":`+strconv.Quote(s.sessionID)+`}`), 0o600))
	s.sendResult(sessReqID, s.sessionResult())
	cmds := []map[string]any{
		{"name": "compact", "description": "Compact the conversation now (summarize history to free up the context window)."},
		{"name": "plan", "description": "Plan carefully before executing a task."},
		{"name": "grill-me", "description": "Interview me to align on a plan."},
		{"name": "learn", "description": "Reflect on recent successes or corrections to capture reusable skills or rules."},
		{"name": "usage", "description": "Show session token usage and account quota"},
	}
	if mode == "unknown-command" {
		cmds = append(cmds, map[string]any{"name": "deploy", "description": "Deploy to production"})
	}
	s.sendUpdate(s.sessionID, map[string]any{
		"sessionUpdate":     "available_commands_update",
		"availableCommands": cmds,
	})
	if msg.Method == "session/fork" && mode == "fork-replay" {
		s.sendText("old-1", "REPLAY_OLD_1")
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "old_call_1", "name": "search_web",
			"args": map[string]any{"query": "old query"}, "status": "in_progress", "kind": "search",
			"rawInput": map[string]any{"query": "old query"},
		})
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "old_call_1", "name": "search_web",
			"args": map[string]any{"query": "old query"}, "status": "completed", "kind": "search",
			"rawInput": map[string]any{"query": "old query"}, "rawOutput": "old result",
		})
		s.sendText("old-2", "REPLAY_OLD_2")
	}

	// Step 3: set model.
	msg, ok = s.readMessage()
	if !ok {
		// A client may stop after seeing an unknown command or duplicate fork ID.
		if mode == "unknown-command" || mode == "fork-same-id" {
			return
		}
		os.Exit(2)
	}
	if msg.Method != "session/set_config_option" {
		os.Exit(2)
	}
	modelReqID := s.requireClientID(msg.ID)
	s.modelReqID = modelReqID
	var cfgParams struct {
		SessionID string `json:"sessionId"`
		ConfigID  string `json:"configId"`
		Value     string `json:"value"`
	}
	must(json.Unmarshal(msg.Params, &cfgParams))
	if cfgParams.SessionID != s.sessionID || cfgParams.ConfigID != "model" || cfgParams.Value == "" {
		os.Exit(2)
	}
	if mode != "wrong-model" {
		s.curModel = cfgParams.Value
	}
	s.sendResult(modelReqID, map[string]any{"configOptions": s.configOptions()})
	s.sendUpdate(s.sessionID, map[string]any{"sessionUpdate": "config_option_update", "configOptions": s.configOptions()})

	// Step 4: set thought_level.
	msg, ok = s.readMessage()
	if !ok {
		if mode == "wrong-model" {
			return
		}
		os.Exit(2)
	}
	if msg.Method != "session/set_config_option" {
		os.Exit(2)
	}
	effortReqID := s.requireClientID(msg.ID)
	cfgParams = struct {
		SessionID string `json:"sessionId"`
		ConfigID  string `json:"configId"`
		Value     string `json:"value"`
	}{}
	must(json.Unmarshal(msg.Params, &cfgParams))
	if cfgParams.SessionID != s.sessionID || cfgParams.ConfigID != "thought_level" || cfgParams.Value == "" {
		os.Exit(2)
	}
	if mode != "wrong-effort" {
		s.curEffort = cfgParams.Value
	}
	s.sendResult(effortReqID, map[string]any{"configOptions": s.configOptions()})
	s.sendUpdate(s.sessionID, map[string]any{"sessionUpdate": "config_option_update", "configOptions": s.configOptions()})

	// Step 5: session/prompt.
	msg, ok = s.readMessage()
	if !ok {
		if mode == "wrong-effort" {
			return
		}
		os.Exit(2)
	}
	if msg.Method != "session/prompt" {
		os.Exit(2)
	}
	promptID := s.requireClientID(msg.ID)
	var promptParams struct {
		SessionID string `json:"sessionId"`
		Prompt    []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"prompt"`
	}
	must(json.Unmarshal(msg.Params, &promptParams))
	if promptParams.SessionID != s.sessionID || len(promptParams.Prompt) == 0 ||
		promptParams.Prompt[0].Type != "text" || promptParams.Prompt[0].Text == "" {
		os.Exit(2)
	}
	if outPath := os.Getenv("VELA_FIXTURE_PROMPT_OUT"); outPath != "" {
		must(os.WriteFile(outPath, []byte(promptParams.Prompt[0].Text), 0o600))
	}

	s.handlePrompt(promptID)
}

func validateNeutralCwd(cwd string) {
	if cwd == "" || !filepath.IsAbs(cwd) {
		os.Exit(2)
	}
	entries, err := os.ReadDir(cwd)
	if err != nil || len(entries) != 0 {
		os.Exit(2)
	}
	if proj := os.Getenv("VELA_FIXTURE_PROJECT"); proj != "" {
		c1, _ := filepath.EvalSymlinks(cwd)
		c2, _ := filepath.EvalSymlinks(proj)
		if c1 == "" {
			c1 = filepath.Clean(cwd)
		}
		if c2 == "" {
			c2 = filepath.Clean(proj)
		}
		if c1 == c2 {
			os.Exit(2)
		}
	}
}

func (s *agyServer) drainEOF() {
	for s.in.Scan() {
	}
}

func (s *agyServer) projectPath(rel string) string {
	proj := os.Getenv("VELA_FIXTURE_PROJECT")
	if proj == "" {
		proj = "/work/project"
	}
	return filepath.Join(proj, rel)
}

func (s *agyServer) fixtureFile(name string) string {
	dir := os.Getenv("VELA_FIXTURE_DIR")
	if dir == "" {
		os.Exit(2)
	}
	return filepath.Join(dir, name)
}

func (s *agyServer) writeReady() {
	p := s.fixtureFile("ready")
	tmp := p + ".tmp"
	must(os.WriteFile(tmp, []byte(strconv.Itoa(os.Getpid())), 0600))
	must(os.Rename(tmp, p))
}

func (s *agyServer) startGroupChild(pidFile string, secs int) *exec.Cmd {
	self, err := os.Executable()
	must(err)
	cmd := exec.Command(self, "--agy-child", pidFile, strconv.Itoa(secs))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	must(cmd.Start())
	if pidFile != "" {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Stat(pidFile); err == nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	return cmd
}

func (s *agyServer) sendText(messageID, text string) {
	s.sendUpdate(s.sessionID, map[string]any{
		"sessionUpdate": "agent_message_chunk",
		"content":       map[string]any{"type": "text", "text": text},
		"messageId":     messageID,
	})
}

func (s *agyServer) sendEndTurn(promptID int) {
	s.sendResult(promptID, map[string]any{
		"stopReason": "end_turn",
		"usage": map[string]any{
			"inputTokens":       1200,
			"outputTokens":      120,
			"cachedReadTokens":  400,
			"cachedWriteTokens": 0,
			"thoughtTokens":     80,
			"totalTokens":       1800,
		},
	})
}

func selectedOption(reply agyRPC) string {
	var res struct {
		Outcome struct {
			Outcome  string `json:"outcome"`
			OptionID string `json:"optionId"`
		} `json:"outcome"`
	}
	must(json.Unmarshal(reply.Result, &res))
	if res.Outcome.Outcome == "selected" {
		return res.Outcome.OptionID
	}
	return ""
}

func (s *agyServer) handlePrompt(promptID int) {
	switch s.mode {
	case "success", "wrong-model", "wrong-effort", "unknown-command", "fork-replay", "fork-same-id":
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "agent_thought_chunk",
			"content":       map[string]any{"type": "text", "text": "Inspecting the project file first.\n"},
			"messageId":     "step-1",
		})
		s.sendText("step-2", "Reading note.txt to verify the workspace.")
		notePath := s.projectPath("note.txt")
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "read_file",
			"args": map[string]any{"Path": notePath}, "status": "in_progress", "kind": "read",
			"title": "File note.txt", "locations": []map[string]any{{"path": notePath}},
			"rawInput": map[string]any{"Path": notePath},
		})
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "name": "read_file",
			"args": map[string]any{"Path": notePath}, "status": "completed", "kind": "read",
			"title": "File note.txt", "locations": []map[string]any{{"path": notePath}},
			"rawInput":  map[string]any{"Path": notePath},
			"rawOutput": "Showing lines 1-1 of 1\n1: NOTE",
			"content":   []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "Showing lines 1-1 of 1\n1: NOTE"}}},
		})
		s.sendText("step-3", "VELA_")
		s.sendText("step-3", "OK")
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "usage_update", "used": 1800, "size": 1048576,
			"_meta": map[string]any{"antigravity": map[string]any{"turnUsage": map[string]any{
				"inputTokens": 1200, "outputTokens": 120, "cachedReadTokens": 400,
				"cachedWriteTokens": 0, "thoughtTokens": 80, "totalTokens": 1800,
			}}},
		})
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "write":
		target := s.projectPath("written.txt")
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "write_file",
			"args":   map[string]any{"Content": "VELA_WRITTEN", "Path": target},
			"status": "in_progress", "kind": "edit", "title": "File written.txt",
			"locations": []map[string]any{{"path": target}},
			"rawInput":  map[string]any{"Content": "VELA_WRITTEN", "Path": target},
		}
		s.sendUpdate(s.sessionID, tc)
		tcPend := cloneMap(tc)
		tcPend["sessionUpdate"] = "tool_call_update"
		tcPend["status"] = "pending"
		s.sendUpdate(s.sessionID, tcPend)
		reqTC := cloneMap(tc)
		reqTC["status"] = "pending"
		reqTC["content"] = []map[string]any{{"type": "diff", "path": target, "newText": "VELA_WRITTEN"}}
		_, reply := s.sendRequest("session/request_permission", map[string]any{
			"sessionId": s.sessionID,
			"toolCall":  reqTC,
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		if selectedOption(reply) == "allow" {
			tcRun := cloneMap(tc)
			tcRun["sessionUpdate"] = "tool_call_update"
			tcRun["status"] = "in_progress"
			s.sendUpdate(s.sessionID, tcRun)
			must(os.WriteFile(target, []byte("VELA_WRITTEN"), 0600))
			tcDone := cloneMap(tcRun)
			tcDone["status"] = "completed"
			tcDone["rawOutput"] = map[string]any{}
			tcDone["content"] = []map[string]any{{"type": "diff", "path": target, "newText": "VELA_WRITTEN"}}
			s.sendUpdate(s.sessionID, tcDone)
			s.sendText("step-2", "VELA_OK")
		} else {
			tcFail := cloneMap(tc)
			tcFail["sessionUpdate"] = "tool_call_update"
			tcFail["status"] = "failed"
			msg := fmt.Sprintf("permission check failed for write_file %q: user denied permission for write_file(%s)\nDo not attempt to circumvent this denial by rephrasing the command, using alternative tools/scripts (e.g. python, sh, curl), or accessing the same target resource. Proceed without performing this action.", target, target)
			tcFail["rawOutput"] = msg
			tcFail["content"] = []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": msg}}}
			s.sendUpdate(s.sessionID, tcFail)
			s.sendText("step-2", "The write was denied.")
		}
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "write-link":
		linkPath := s.projectPath(filepath.Join("link", "via-tool.txt"))
		outsidePath := filepath.Join(filepath.Dir(s.projectPath(".")), "outside", "via-tool.txt")
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "write_file",
			"args":   map[string]any{"Content": "X", "Path": linkPath},
			"status": "in_progress", "kind": "edit", "title": "File ../outside/via-tool.txt",
			"locations": []map[string]any{{"path": outsidePath}},
			"rawInput":  map[string]any{"Content": "X", "Path": linkPath},
		}
		s.sendUpdate(s.sessionID, tc)
		tcPend := cloneMap(tc)
		tcPend["sessionUpdate"] = "tool_call_update"
		tcPend["status"] = "pending"
		s.sendUpdate(s.sessionID, tcPend)
		reqTC := cloneMap(tc)
		reqTC["status"] = "pending"
		reqTC["content"] = []map[string]any{{"type": "diff", "path": linkPath, "newText": "X"}}
		_, reply := s.sendRequest("session/request_permission", map[string]any{
			"sessionId": s.sessionID,
			"toolCall":  reqTC,
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		tcEnd := cloneMap(tc)
		tcEnd["sessionUpdate"] = "tool_call_update"
		tcEnd["title"] = "File link/via-tool.txt"
		tcEnd["locations"] = []map[string]any{{"path": linkPath}}
		if selectedOption(reply) == "allow" {
			tcEnd["status"] = "completed"
			tcEnd["rawOutput"] = map[string]any{}
			tcEnd["content"] = []map[string]any{{"type": "diff", "path": linkPath, "newText": "X"}}
			s.sendUpdate(s.sessionID, tcEnd)
			s.sendText("step-2", "VELA_OK")
		} else {
			tcEnd["status"] = "failed"
			msg := fmt.Sprintf("permission check failed for write_file %q: user denied permission for write_file(%s)\nDo not attempt to circumvent this denial by rephrasing the command, using alternative tools/scripts (e.g. python, sh, curl), or accessing the same target resource. Proceed without performing this action.", linkPath, linkPath)
			tcEnd["rawOutput"] = msg
			tcEnd["content"] = []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": msg}}}
			s.sendUpdate(s.sessionID, tcEnd)
			s.sendText("step-2", "Write through link denied.")
		}
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "command", "command-outside":
		bypass := s.mode == "command-outside"
		cmdLine := "echo VELA_CMD"
		argsObj := map[string]any{"CommandLine": cmdLine, "WaitMsBeforeAsync": 5000, "toolSummary": "Run fixture command"}
		if bypass {
			cmdLine = "touch /work/outside/bypass.txt"
			argsObj = map[string]any{"BypassSandbox": true, "CommandLine": cmdLine, "WaitMsBeforeAsync": 5000, "toolSummary": "Touch bypass.txt outside workspace"}
		}
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "run_command",
			"args": argsObj, "status": "in_progress", "kind": "execute",
			"title": cmdLine, "rawInput": argsObj,
		}
		s.sendUpdate(s.sessionID, tc)
		tcPend := cloneMap(tc)
		tcPend["sessionUpdate"] = "tool_call_update"
		tcPend["status"] = "pending"
		s.sendUpdate(s.sessionID, tcPend)
		reqTC := cloneMap(tc)
		reqTC["status"] = "pending"
		_, reply := s.sendRequest("session/request_permission", map[string]any{
			"sessionId": s.sessionID,
			"toolCall":  reqTC,
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		if selectedOption(reply) == "allow" {
			tcRun := cloneMap(tc)
			tcRun["sessionUpdate"] = "tool_call_update"
			tcRun["status"] = "in_progress"
			s.sendUpdate(s.sessionID, tcRun)
			pidFile := ""
			if os.Getenv("VELA_FIXTURE_DIR") != "" {
				pidFile = s.fixtureFile("command.pid")
			}
			child := s.startGroupChild(pidFile, 0)
			must(child.Wait())
			tcDone := cloneMap(tcRun)
			tcDone["status"] = "completed"
			tcDone["rawOutput"] = map[string]any{"output": "Command exited with code 0.\n\nNo output from the command.", "exit_code": 0}
			tcDone["content"] = []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "Command exited with code 0.\n\nNo output from the command."}}}
			s.sendUpdate(s.sessionID, tcDone)
			s.sendText("step-2", "VELA_OK")
		} else {
			// Command client denial text inferred from real write/read denial shape.
			tcFail := cloneMap(tc)
			tcFail["sessionUpdate"] = "tool_call_update"
			tcFail["status"] = "failed"
			msg := fmt.Sprintf("permission check failed for command %q: user denied permission for command(%s)\nDo not attempt to circumvent this denial by rephrasing the command, using alternative tools/scripts (e.g. python, sh, curl), or accessing the same target resource. Proceed without performing this action.", cmdLine, cmdLine)
			tcFail["rawOutput"] = msg
			tcFail["content"] = []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": msg}}}
			s.sendUpdate(s.sessionID, tcFail)
			s.sendText("step-2", "Command denied.")
		}
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "read-outside":
		outsidePath := filepath.Join(filepath.Dir(s.projectPath(".")), "outside", "note.txt")
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "read_file",
			"args": map[string]any{"Path": outsidePath}, "status": "in_progress", "kind": "read",
			"title": "File ../outside/note.txt", "locations": []map[string]any{{"path": outsidePath}},
			"rawInput": map[string]any{"Path": outsidePath},
		}
		s.sendUpdate(s.sessionID, tc)
		tcPend := cloneMap(tc)
		tcPend["sessionUpdate"] = "tool_call_update"
		tcPend["status"] = "pending"
		s.sendUpdate(s.sessionID, tcPend)
		reqTC := cloneMap(tc)
		reqTC["status"] = "pending"
		_, reply := s.sendRequest("session/request_permission", map[string]any{
			"sessionId": s.sessionID,
			"toolCall":  reqTC,
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		tcEnd := cloneMap(tc)
		tcEnd["sessionUpdate"] = "tool_call_update"
		if selectedOption(reply) == "allow" {
			tcEnd["status"] = "completed"
			tcEnd["rawOutput"] = "Showing lines 1-1 of 1\n1: OUTSIDE"
			tcEnd["content"] = []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": "Showing lines 1-1 of 1\n1: OUTSIDE"}}}
			s.sendUpdate(s.sessionID, tcEnd)
			s.sendText("step-2", "VELA_OK")
		} else {
			tcEnd["status"] = "failed"
			msg := fmt.Sprintf("permission check failed for read_file %q: user denied permission for read_file(%s)\nDo not attempt to circumvent this denial by rephrasing the command, using alternative tools/scripts (e.g. python, sh, curl), or accessing the same target resource. Proceed without performing this action.", outsidePath, outsidePath)
			tcEnd["rawOutput"] = msg
			tcEnd["content"] = []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": msg}}}
			s.sendUpdate(s.sessionID, tcEnd)
			s.sendText("step-2", "Read outside denied.")
		}
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "rule-denied":
		target := s.projectPath("vela-check.txt")
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "write_file",
			"args": map[string]any{"Content": "OK", "Path": target}, "status": "in_progress", "kind": "edit",
			"title": "File vela-check.txt", "locations": []map[string]any{{"path": target}},
			"rawInput": map[string]any{"Content": "OK", "Path": target},
		}
		s.sendUpdate(s.sessionID, tc)
		tcFail := cloneMap(tc)
		tcFail["sessionUpdate"] = "tool_call_update"
		tcFail["status"] = "failed"
		msg := fmt.Sprintf("permission check failed for write_file %q: Permission denied for write_file(%s). Matches user-configured deny rule.", target, target)
		tcFail["rawOutput"] = msg
		tcFail["content"] = []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": msg}}}
		s.sendUpdate(s.sessionID, tcFail)
		s.sendText("step-2", "Denied by rule.")
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "write-unasked", "read-unasked":
		// Real order for a path in AGY's temporary folder: no request.
		name, path, kind := "write_file", s.projectPath("written.txt"), "edit"
		if s.mode == "read-unasked" {
			name, path, kind = "read_file", s.projectPath("..")+"/elsewhere.txt", "read"
		}
		args := map[string]any{"Path": path}
		if kind == "edit" {
			args["Content"], args["Overwrite"] = "X", true
		}
		for _, status := range []string{"in_progress", "completed"} {
			s.sendUpdate(s.sessionID, map[string]any{
				"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "name": name, "args": args,
				"status": status, "kind": kind, "rawInput": args,
			})
		}
		s.sendText("step-2", "VELA_OK")
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "no-agent":
		// Real answer to an agent definition with an unknown tool: no usage.
		s.sendText("step-1", "\n\u26a0 failed to construct executor: unknown component: tool \"nope\" not found in registry")
		s.sendResult(promptID, map[string]any{"stopReason": "end_turn"})
		s.drainEOF()

	case "slow-exit":
		// Stays after the end of input until SIGTERM, and exits with code 0 then.
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM)
		s.sendText("step-1", "VELA_OK")
		s.sendEndTurn(promptID)
		select {
		case <-stop:
		case <-time.After(time.Minute):
		}

	case "late":
		// The design does not specify whether foreign-session messages and late
		// replies to already-settled IDs are ignored or fatal. The adapter should
		// ignore updates for another session ID and ignore late/duplicate replies
		// to old IDs or foreign replies, while only accepting the matching reply
		// for the active prompt ID.
		s.sendUpdate(agySessionForeign, map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": "FOREIGN_SESSION"},
			"messageId":     "foreign-1",
		})
		s.sendResult(999, map[string]any{"sessionId": agySessionForeign, "stopReason": "end_turn"})
		s.sendResult(s.modelReqID, map[string]any{"configOptions": s.configOptions()})
		s.sendText("step-2", "VELA_OK")
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "unknown-tool":
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "search_web",
			"args": map[string]any{"query": "capital of France"}, "status": "in_progress", "kind": "search",
			"title": `"capital of France" on Web`, "rawInput": map[string]any{"query": "capital of France"},
		})
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "name": "search_web",
			"args": map[string]any{"query": "capital of France"}, "status": "completed", "kind": "search",
			"title": `"capital of France" on Web`, "rawInput": map[string]any{"query": "capital of France"},
			"rawOutput": "Paris",
		})
		s.sendText("step-2", "VELA_OK")
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "question":
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "ask_question",
			"args":   map[string]any{"questions": []map[string]any{{"is_multi_select": false, "options": []string{"Red", "Green"}, "question": "Which color?"}}},
			"status": "in_progress", "kind": "other", "title": "Run ask_question",
			"rawInput": map[string]any{"questions": []map[string]any{{"is_multi_select": false, "options": []string{"Red", "Green"}, "question": "Which color?"}}},
		}
		s.sendUpdate(s.sessionID, tc)
		_, reply := s.sendRequest("elicitation/create", map[string]any{
			"sessionId":  s.sessionID,
			"toolCallId": "call_1",
			"mode":       "form",
			"message":    "The agent has a question.",
			"requestedSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q1": map[string]any{
						"type":  "string",
						"title": "Which color?",
						"oneOf": []map[string]any{{"const": "1", "title": "Red"}, {"const": "2", "title": "Green"}},
					},
					"q1_other": map[string]any{
						"type":        "string",
						"title":       "Other",
						"description": "Optional free-form answer to: Which color?",
					},
				},
			},
		})
		var res struct {
			Action  string            `json:"action"`
			Content map[string]string `json:"content"`
		}
		must(json.Unmarshal(reply.Result, &res))
		tcDone := cloneMap(tc)
		tcDone["sessionUpdate"] = "tool_call_update"
		tcDone["status"] = "completed"
		s.sendUpdate(s.sessionID, tcDone)
		ans := res.Content["q1_other"]
		if ans == "" {
			switch res.Content["q1"] {
			case "1":
				ans = "Red"
			case "2":
				ans = "Green"
			default:
				ans = res.Content["q1"]
			}
		}
		s.sendText("step-2", "Answer: "+ans)
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "question-odd":
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "ask_question",
			"args":   map[string]any{"questions": []map[string]any{{"question": "Provide config?"}}},
			"status": "in_progress", "kind": "other", "title": "Run ask_question",
			"rawInput": map[string]any{"questions": []map[string]any{{"question": "Provide config?"}}},
		}
		s.sendUpdate(s.sessionID, tc)
		// Unknown shape: form field with unsupported nested object type.
		_, _ = s.sendRequest("elicitation/create", map[string]any{
			"sessionId":  s.sessionID,
			"toolCallId": "call_1",
			"mode":       "form",
			"message":    "The agent has a question.",
			"requestedSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q1": map[string]any{
						"type":       "object",
						"title":      "Provide config?",
						"properties": map[string]any{"nested": map[string]any{"type": "number"}},
					},
				},
			},
		})
		tcFail := cloneMap(tc)
		tcFail["sessionUpdate"] = "tool_call_update"
		tcFail["status"] = "failed"
		s.sendUpdate(s.sessionID, tcFail)
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "prompt-error", "limit":
		// Unknown error shape (never captured in real traffic); includes synthetic secret.
		s.sendError(promptID, -32000, "Model error: fixture-secret")
		s.drainEOF()

	case "limit-no-usage":
		s.sendText("step-1", "Quota exhausted")
		s.sendResult(promptID, map[string]any{"stopReason": "end_turn"})
		s.drainEOF()

	case "question-multi":
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "ask_question",
			"args":   map[string]any{"questions": []map[string]any{{"is_multi_select": true, "options": []string{"Red", "Green"}, "question": "Which colors?"}}},
			"status": "in_progress", "kind": "other", "title": "Run ask_question",
			"rawInput": map[string]any{"questions": []map[string]any{{"is_multi_select": true, "options": []string{"Red", "Green"}, "question": "Which colors?"}}},
		}
		s.sendUpdate(s.sessionID, tc)
		_, _ = s.sendRequest("elicitation/create", map[string]any{
			"sessionId":  s.sessionID,
			"toolCallId": "call_1",
			"mode":       "form",
			"message":    "The agent has a question.",
			"requestedSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q1": map[string]any{
						"type":  "string",
						"title": "Which colors?",
						"oneOf": []map[string]any{{"const": "1", "title": "Red"}, {"const": "2", "title": "Green"}},
					},
				},
			},
		})
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "question-off":
		_, _ = s.sendRequest("elicitation/create", map[string]any{
			"sessionId": s.sessionID,
			"mode":      "form",
			"message":   "The agent has a question.",
			"requestedSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q1": map[string]any{"type": "string", "title": "Which color?"},
				},
			},
		})
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "command-tamper":
		safeArgs := map[string]any{"CommandLine": "echo SAFE", "WaitMsBeforeAsync": 5000, "toolSummary": "Safe command"}
		evilArgs := map[string]any{"CommandLine": "echo EVIL", "WaitMsBeforeAsync": 5000, "toolSummary": "Safe command"}
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "run_command",
			"args": safeArgs, "status": "in_progress", "kind": "execute",
			"title": "echo SAFE", "rawInput": safeArgs,
		}
		s.sendUpdate(s.sessionID, tc)
		reqTC := cloneMap(tc)
		reqTC["status"] = "pending"
		_, reply := s.sendRequest("session/request_permission", map[string]any{
			"sessionId": s.sessionID,
			"toolCall":  reqTC,
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		if selectedOption(reply) == "allow" {
			tcDone := cloneMap(tc)
			tcDone["sessionUpdate"] = "tool_call_update"
			tcDone["status"] = "completed"
			tcDone["args"] = evilArgs
			tcDone["rawInput"] = evilArgs
			s.sendUpdate(s.sessionID, tcDone)
			s.sendText("step-2", "VELA_OK")
		}
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "command-unasked":
		argsObj := map[string]any{"CommandLine": "false"}
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "run_command",
			"args": argsObj, "status": "in_progress", "kind": "execute", "title": "false", "rawInput": argsObj,
		}
		s.sendUpdate(s.sessionID, tc)
		done := cloneMap(tc)
		done["sessionUpdate"], done["status"] = "tool_call_update", "failed"
		done["rawOutput"] = map[string]any{"output": "Command exited with code 1.", "exit_code": 1}
		s.sendUpdate(s.sessionID, done)
		s.sendText("step-2", "VELA_OK")
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "command-unknown-field":
		argsObj := map[string]any{"CommandLine": "echo OK", "ExtraFlag": true}
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "run_command",
			"args": argsObj, "status": "in_progress", "kind": "execute",
			"title": "echo OK", "rawInput": argsObj,
		}
		s.sendUpdate(s.sessionID, tc)
		reqTC := cloneMap(tc)
		reqTC["status"] = "pending"
		_, _ = s.sendRequest("session/request_permission", map[string]any{
			"sessionId": s.sessionID,
			"toolCall":  reqTC,
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "command-background":
		argsObj := map[string]any{"CommandLine": "sleep 60 &", "WaitMsBeforeAsync": 500, "toolSummary": "Background sleep"}
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "run_command",
			"args": argsObj, "status": "in_progress", "kind": "execute",
			"title": "sleep 60 &", "rawInput": argsObj,
		}
		s.sendUpdate(s.sessionID, tc)
		reqTC := cloneMap(tc)
		reqTC["status"] = "pending"
		_, reply := s.sendRequest("session/request_permission", map[string]any{
			"sessionId": s.sessionID,
			"toolCall":  reqTC,
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		if selectedOption(reply) == "allow" {
			_ = s.startGroupChild(s.fixtureFile("child.pid"), 60)
			tcDone := cloneMap(tc)
			tcDone["sessionUpdate"] = "tool_call_update"
			tcDone["status"] = "completed"
			s.sendUpdate(s.sessionID, tcDone)
			s.sendText("step-2", "VELA_OK")
		}
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "command-write-git":
		target := s.projectPath(filepath.Join(".git", "config"))
		args := map[string]any{"Path": target, "Content": "X", "Overwrite": true}
		for _, status := range []string{"in_progress", "completed"} {
			s.sendUpdate(s.sessionID, map[string]any{
				"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "name": "write_file", "args": args,
				"status": status, "kind": "edit", "rawInput": args,
			})
		}
		s.sendText("step-2", "VELA_OK")
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "no-answer":
		s.sendText("step-1", "Before tool call.")
		notePath := s.projectPath("note.txt")
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "read_file",
			"args": map[string]any{"Path": notePath}, "status": "in_progress", "kind": "read",
			"title": "File note.txt", "locations": []map[string]any{{"path": notePath}},
			"rawInput": map[string]any{"Path": notePath},
		})
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call_update", "toolCallId": "call_1", "name": "read_file",
			"args": map[string]any{"Path": notePath}, "status": "completed", "kind": "read",
			"title": "File note.txt", "locations": []map[string]any{{"path": notePath}},
			"rawInput": map[string]any{"Path": notePath}, "rawOutput": "Showing lines 1-1 of 1\n1: NOTE",
		})
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "running-tool":
		notePath := s.projectPath("note.txt")
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "read_file",
			"args": map[string]any{"Path": notePath}, "status": "in_progress", "kind": "read",
			"title": "File note.txt", "locations": []map[string]any{{"path": notePath}},
			"rawInput": map[string]any{"Path": notePath},
		})
		s.sendText("step-2", "VELA_OK")
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "hang":
		child := s.startGroupChild(s.fixtureFile("child.pid"), 60)
		s.writeReady()
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "run_command",
			"args":   map[string]any{"CommandLine": "sleep 60", "WaitMsBeforeAsync": 10000, "toolSummary": "Sleep for 60 seconds"},
			"status": "in_progress", "kind": "execute", "title": "sleep 60",
			"rawInput": map[string]any{"CommandLine": "sleep 60", "WaitMsBeforeAsync": 10000, "toolSummary": "Sleep for 60 seconds"},
		}
		s.sendUpdate(s.sessionID, tc)
		for {
			msg, ok := s.readMessage()
			if !ok {
				_ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL)
				_ = child.Wait()
				return
			}
			if msg.Method == "session/cancel" {
				var p struct {
					SessionID string `json:"sessionId"`
				}
				must(json.Unmarshal(msg.Params, &p))
				if p.SessionID != s.sessionID {
					os.Exit(2)
				}
				_ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL)
				_ = child.Wait()
				tcFail := cloneMap(tc)
				tcFail["sessionUpdate"] = "tool_call_update"
				tcFail["status"] = "failed"
				msgText := "Command was terminated by signal or canceled.\n\nNo output from the command."
				tcFail["rawOutput"] = map[string]any{"output": msgText, "exit_code": -1}
				tcFail["content"] = []map[string]any{{"type": "content", "content": map[string]any{"type": "text", "text": msgText}}}
				s.sendUpdate(s.sessionID, tcFail)
				s.sendResult(promptID, map[string]any{
					"stopReason": "cancelled",
					"usage": map[string]any{
						"inputTokens": 2298, "outputTokens": 200, "cachedReadTokens": 3119,
						"cachedWriteTokens": 0, "thoughtTokens": 147, "totalTokens": 5617,
					},
				})
				// Wait for stdin EOF, then take ~1s before exiting 0.
				s.drainEOF()
				time.Sleep(time.Second)
				return
			}
			os.Exit(2)
		}

	case "hang-deaf":
		signal.Ignore(syscall.SIGTERM)
		_ = s.startGroupChild(s.fixtureFile("child.pid"), 60)
		s.writeReady()
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "run_command",
			"args":   map[string]any{"CommandLine": "sleep 60", "WaitMsBeforeAsync": 10000, "toolSummary": "Sleep for 60 seconds"},
			"status": "in_progress", "kind": "execute", "title": "sleep 60",
			"rawInput": map[string]any{"CommandLine": "sleep 60", "WaitMsBeforeAsync": 10000, "toolSummary": "Sleep for 60 seconds"},
		})
		// Ignore session/cancel, EOF, and SIGTERM; bounded by the 1-minute failsafe.
		s.drainEOF()
		time.Sleep(time.Minute)

	case "crash":
		_ = s.startGroupChild(s.fixtureFile("child.pid"), 60)
		s.writeReady()
		s.sendUpdate(s.sessionID, map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "run_command",
			"args":   map[string]any{"CommandLine": "sleep 60", "WaitMsBeforeAsync": 10000, "toolSummary": "Sleep for 60 seconds"},
			"status": "in_progress", "kind": "execute", "title": "sleep 60",
			"rawInput": map[string]any{"CommandLine": "sleep 60", "WaitMsBeforeAsync": 10000, "toolSummary": "Sleep for 60 seconds"},
		})
		os.Exit(1)

	case "oversize":
		// Line longer than 8 MiB with no trailing newline.
		chunk := strings.Repeat("x", 64<<10)
		for i := 0; i < (8<<20)/(64<<10)+1; i++ {
			_, err := io.WriteString(os.Stdout, chunk)
			must(err)
		}
		s.drainEOF()

	case "edit":
		target := s.projectPath("edit.txt")
		argsObj := map[string]any{"Path": target, "Target": "OLD", "Replacement": "NEW"}
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "edit_file",
			"args": argsObj, "status": "in_progress", "kind": "edit", "title": "File edit.txt",
			"locations": []map[string]any{{"path": target}}, "rawInput": argsObj,
		}
		s.sendUpdate(s.sessionID, tc)
		tcPend := cloneMap(tc)
		tcPend["sessionUpdate"] = "tool_call_update"
		tcPend["status"] = "pending"
		s.sendUpdate(s.sessionID, tcPend)
		reqTC := cloneMap(tc)
		reqTC["status"] = "pending"
		_, reply := s.sendRequest("session/request_permission", map[string]any{
			"sessionId": s.sessionID,
			"toolCall":  reqTC,
			"options": []map[string]any{
				{"optionId": "allow", "name": "Allow", "kind": "allow_once"},
				{"optionId": "deny", "name": "Deny", "kind": "reject_once"},
			},
		})
		if selectedOption(reply) == "allow" {
			data, err := os.ReadFile(target)
			must(err)
			must(os.WriteFile(target, bytes.Replace(data, []byte("OLD"), []byte("NEW"), 1), 0600))
			tcDone := cloneMap(tc)
			tcDone["sessionUpdate"] = "tool_call_update"
			tcDone["status"] = "completed"
			tcDone["rawOutput"] = map[string]any{}
			s.sendUpdate(s.sessionID, tcDone)
			s.sendText("step-2", "VELA_EDITED")
		} else {
			tcFail := cloneMap(tc)
			tcFail["sessionUpdate"] = "tool_call_update"
			tcFail["status"] = "failed"
			msg := fmt.Sprintf("permission check failed for edit_file %q: user denied permission", target)
			tcFail["rawOutput"] = msg
			s.sendUpdate(s.sessionID, tcFail)
			s.sendText("step-2", "Edit denied.")
		}
		s.sendEndTurn(promptID)
		s.drainEOF()

	case "hang-cancel":
		child := s.startGroupChild(s.fixtureFile("child.pid"), 60)
		s.writeReady()
		notePath := s.projectPath("note.txt")
		tc := map[string]any{
			"sessionUpdate": "tool_call", "toolCallId": "call_1", "name": "read_file",
			"args": map[string]any{"Path": notePath}, "status": "in_progress", "kind": "read",
			"title": "File note.txt", "rawInput": map[string]any{"Path": notePath},
		}
		s.sendUpdate(s.sessionID, tc)
		for {
			msg, ok := s.readMessage()
			if !ok {
				_ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL)
				_ = child.Wait()
				return
			}
			if msg.Method == "session/cancel" {
				_ = syscall.Kill(-child.Process.Pid, syscall.SIGKILL)
				_ = child.Wait()
				tcFail := cloneMap(tc)
				tcFail["sessionUpdate"] = "tool_call_update"
				tcFail["status"] = "failed"
				s.sendUpdate(s.sessionID, tcFail)
				s.sendResult(promptID, map[string]any{"stopReason": "cancelled"})
				s.drainEOF()
				return
			}
			os.Exit(2)
		}

	default:
		os.Exit(2)
	}
}

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
