package agy

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/minhntothex/vela/internal/adapters"
	"github.com/minhntothex/vela/internal/executor"
)

// maxCommandQuestion bounds the command approval text shown to the user.
const maxCommandQuestion = 4 << 10

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

func parseRPC(line []byte) (rpcMessage, error) {
	var msg rpcMessage
	if err := json.Unmarshal(line, &msg); err != nil || msg.JSONRPC != "2.0" {
		return rpcMessage{}, errors.New("invalid JSON-RPC message from AGY")
	}
	return msg, nil
}

func parseClientID(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var id int
	if err := json.Unmarshal(raw, &id); err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func marshalLine(v any) ([]byte, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func sendRequest(ctx context.Context, conn SessionConn, id int, method string, params any) error {
	line, err := marshalLine(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return err
	}
	return conn.Send(ctx, line)
}

func sendNotification(ctx context.Context, conn SessionConn, method string, params any) error {
	line, err := marshalLine(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return err
	}
	return conn.Send(ctx, line)
}

func sendResponse(ctx context.Context, conn SessionConn, rawID json.RawMessage, result any) error {
	line, err := marshalLine(map[string]any{
		"jsonrpc": "2.0",
		"id":      rawID,
		"result":  result,
	})
	if err != nil {
		return err
	}
	// Bounded, and sent even while the user cancels.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultCancelTimeout)
	defer cancel()
	return conn.Send(ctx, line)
}

var plainName = regexp.MustCompile(`^[A-Za-z0-9_./:-]{1,64}$`)

// named keeps free text of the provider out of a reason.
func named(name string) string {
	if plainName.MatchString(name) {
		return name
	}
	return "one without a plain name"
}

// UnsupportedVersionError reports that the AGY binary is not TestedVersion.
type UnsupportedVersionError struct {
	Found  string
	Tested string
}

func (e UnsupportedVersionError) Error() string {
	return unsupportedVersion(e.Found)
}

func unsupportedVersion(found string) string {
	if found == "" || !plainName.MatchString(found) {
		return "Vela works with Antigravity " + TestedVersion + ". This version is not supported."
	}
	return "Vela works with Antigravity " + TestedVersion + ". This is " + found + "."
}

func permissionReplySelected(optionID string) map[string]any {
	return map[string]any{
		"outcome": map[string]any{
			"outcome":  "selected",
			"optionId": optionID,
		},
	}
}

func permissionReplyCancelled() map[string]any {
	return map[string]any{
		"outcome": map[string]any{
			"outcome": "cancelled",
		},
	}
}

type configOption struct {
	ID           string `json:"id"`
	CurrentValue string `json:"currentValue"`
}

func checkConfigValues(raw json.RawMessage, wantModel, wantEffort string) error {
	var res struct {
		ConfigOptions []configOption `json:"configOptions"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return errors.New("AGY returned an unreadable configuration reply")
	}
	var gotModel, gotEffort string
	for _, opt := range res.ConfigOptions {
		switch opt.ID {
		case "model":
			gotModel = opt.CurrentValue
		case "thought_level":
			gotEffort = opt.CurrentValue
		}
	}
	if gotModel != wantModel {
		return errors.New("AGY reported another model than " + wantModel)
	}
	if wantEffort != "" && gotEffort != wantEffort {
		return errors.New("AGY reported another effort than " + wantEffort)
	}
	return nil
}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type permissionToolCall struct {
	ToolCallID string          `json:"toolCallId"`
	Name       string          `json:"name"`
	Args       json.RawMessage `json:"args"`
	RawInput   json.RawMessage `json:"rawInput"`
}

type permissionParams struct {
	SessionID string             `json:"sessionId"`
	ToolCall  permissionToolCall `json:"toolCall"`
	Options   []permissionOption `json:"options"`
}

func findPermissionOptions(opts []permissionOption) (allowOnce, rejectOnce string) {
	for _, opt := range opts {
		if opt.OptionID == "" {
			continue
		}
		switch opt.Kind {
		case "allow_once":
			if allowOnce == "" {
				allowOnce = opt.OptionID
			}
		case "reject_once":
			if rejectOnce == "" {
				rejectOnce = opt.OptionID
			}
		}
	}
	return allowOnce, rejectOnce
}

func deepEqualJSON(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

// checkWriteOrEditInput validates that args and rawInput are identical JSON
// objects carrying only known fields and returns the single target path.
func checkWriteOrEditInput(tool string, argsRaw, inputRaw json.RawMessage) (string, bool) {
	if !deepEqualJSON(argsRaw, inputRaw) {
		return "", false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(argsRaw, &fields) != nil || fields == nil {
		return "", false
	}
	var path string
	if rawPath, ok := fields["Path"]; !ok || json.Unmarshal(rawPath, &path) != nil || strings.TrimSpace(path) == "" {
		return "", false
	}
	switch tool {
	case "write_file":
		if _, ok := fields["Content"]; !ok {
			return "", false
		}
		var content string
		if json.Unmarshal(fields["Content"], &content) != nil {
			return "", false
		}
		for k := range fields {
			switch k {
			case "Path", "Content":
			case "Overwrite":
				var overwrite bool
				if json.Unmarshal(fields[k], &overwrite) != nil {
					return "", false
				}
			default:
				return "", false
			}
		}
		return path, true
	case "edit_file":
		// Accept only the exact known edit_file schema (Path + Target/Replacement or Edits).
		hasSingle := false
		hasEdits := false
		for k, v := range fields {
			switch k {
			case "Path":
			case "Target", "Replacement":
				var s string
				if json.Unmarshal(v, &s) != nil {
					return "", false
				}
				hasSingle = true
			case "Edits":
				var edits []map[string]json.RawMessage
				if json.Unmarshal(v, &edits) != nil || len(edits) == 0 {
					return "", false
				}
				for _, ed := range edits {
					if len(ed) != 2 {
						return "", false
					}
					var t, r string
					if json.Unmarshal(ed["Target"], &t) != nil || json.Unmarshal(ed["Replacement"], &r) != nil {
						return "", false
					}
				}
				hasEdits = true
			default:
				return "", false
			}
		}
		if hasSingle == hasEdits {
			return "", false
		}
		if hasSingle {
			_, okT := fields["Target"]
			_, okR := fields["Replacement"]
			if !okT || !okR {
				return "", false
			}
		}
		return path, true
	default:
		return "", false
	}
}

func requestIDString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.TrimSpace(string(raw))
}

func relativeActivityTarget(workspace string, argsRaw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(argsRaw, &fields) != nil {
		return ""
	}
	var p string
	if raw, ok := fields["Path"]; ok && json.Unmarshal(raw, &p) == nil && p != "" {
		if rel, err := filepath.Rel(workspace, p); err == nil && filepath.IsLocal(rel) {
			return rel
		}
	}
	return ""
}

func evaluatePermission(
	ctx context.Context,
	a Adapter,
	attempt executor.Attempt,
	sessionID string,
	rawID json.RawMessage,
	params permissionParams,
	allowQuestions bool,
) (reply map[string]any, foreign bool, denied bool, denyReason string, unknownTool string, approvedCmd string) {
	allowOpt, rejectOpt := findPermissionOptions(params.Options)
	denyReply := func() map[string]any {
		if rejectOpt != "" {
			return permissionReplySelected(rejectOpt)
		}
		return permissionReplyCancelled()
	}
	if params.SessionID != sessionID {
		return denyReply(), true, false, "", "", ""
	}
	tool := params.ToolCall.Name
	if !toolAllowed(a.Level, allowQuestions, tool) {
		return denyReply(), false, true, "", named(tool), ""
	}
	switch tool {
	case "read_file":
		return denyReply(), false, true, "Vela refused " + tool + " outside the project folder", "", ""
	case "write_file", "edit_file":
		if (a.Level != WorkspaceWrite && a.Level != RunCommands) || a.Ask == nil {
			return denyReply(), false, true, "Vela refused " + tool + " at level " + string(a.Level), "", ""
		}
		if allowOpt == "" {
			return permissionReplyCancelled(), false, true, "AGY offered no single-use allow option for " + tool, "", ""
		}
		path, ok := checkWriteOrEditInput(tool, params.ToolCall.Args, params.ToolCall.RawInput)
		if !ok {
			return denyReply(), false, true, "Vela refused " + tool + " with unrecognized or mismatched input", "", ""
		}
		access := adapters.AccessCreate
		if tool == "edit_file" {
			access = adapters.AccessChange
		}
		rel, safe := adapters.Target(attempt.Workspace, path, access)
		if !safe {
			return denyReply(), false, true, "Vela refused " + tool + " outside the project folder or through a link", "", ""
		}
		verb := "Write "
		if tool == "edit_file" {
			verb = "Edit "
		}
		allowed := a.Ask(ctx, attempt.Key, requestIDString(rawID), verb+rel)
		if ctx.Err() != nil {
			return permissionReplyCancelled(), false, true, "Cancelled while awaiting approval", "", ""
		}
		if !allowed {
			return denyReply(), false, true, "User denied " + tool + " " + rel, "", ""
		}
		// Re-check after the user answers in case a file was swapped for a link.
		relAfter, safeAfter := adapters.Target(attempt.Workspace, path, access)
		if !safeAfter || relAfter != rel {
			return denyReply(), false, true, "Vela refused " + tool + " because the target changed before approval completed", "", ""
		}
		return permissionReplySelected(allowOpt), false, false, "", "", ""
	case "run_command":
		if a.Level != RunCommands || a.Ask == nil {
			return denyReply(), false, true, "Vela refused run_command at level " + string(a.Level), "", ""
		}
		if allowOpt == "" {
			return permissionReplyCancelled(), false, true, "AGY offered no single-use allow option for run_command", "", ""
		}
		cmdLine, promptText, why := checkRunCommandInput(params.ToolCall.Args, params.ToolCall.RawInput)
		if why != "" {
			return denyReply(), false, true, why, "", ""
		}
		allowed := a.Ask(ctx, attempt.Key, requestIDString(rawID), promptText)
		if ctx.Err() != nil {
			return permissionReplyCancelled(), false, true, "Cancelled while awaiting approval", "", ""
		}
		if !allowed {
			return denyReply(), false, true, "User denied run_command", "", ""
		}
		return permissionReplySelected(allowOpt), false, false, "", "", cmdLine
	default:
		return denyReply(), false, true, "Vela refused " + tool, "", ""
	}
}

func checkRunCommandInput(argsRaw, inputRaw json.RawMessage) (cmdLine, promptText, why string) {
	if !deepEqualJSON(argsRaw, inputRaw) {
		return "", "", "Vela refused run_command with unrecognized or mismatched input"
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(argsRaw, &fields) != nil || fields == nil {
		return "", "", "Vela refused run_command with unreadable input"
	}
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		v := fields[k]
		switch k {
		case "CommandLine":
			if json.Unmarshal(v, &cmdLine) != nil {
				return "", "", "Vela refused run_command with unreadable input"
			}
		case "WaitMsBeforeAsync", "NotificationTimeoutSeconds":
			var n float64
			if json.Unmarshal(v, &n) != nil {
				return "", "", "Vela refused run_command with unreadable input"
			}
		case "toolSummary":
			var s string
			if json.Unmarshal(v, &s) != nil {
				return "", "", "Vela refused run_command with unreadable input"
			}
		case "BypassSandbox":
			if string(v) != "false" {
				return "", "", "Vela refused run_command because BypassSandbox is not allowed"
			}
		default:
			return "", "", "Vela refused run_command with unknown field: " + named(k)
		}
	}
	if cmdLine == "" {
		return "", "", "Vela refused run_command with unreadable input"
	}
	promptText = "Run command:\n" + adapters.Visible(cmdLine)
	if len(promptText) > maxCommandQuestion {
		return "", "", "Vela refused run_command because the command is too long to show"
	}
	return cmdLine, promptText, ""
}

func checkCommandArgsMatch(args json.RawMessage, approvedCmd string) string {
	if len(args) == 0 {
		return ""
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil || fields == nil {
		return "AGY ran a command with unreadable input"
	}
	if rawBypass, ok := fields["BypassSandbox"]; ok {
		if string(rawBypass) != "false" {
			return "AGY ran a command with BypassSandbox"
		}
	}
	if rawCmd, ok := fields["CommandLine"]; ok {
		var cmdLine string
		if json.Unmarshal(rawCmd, &cmdLine) != nil || cmdLine != approvedCmd {
			return "AGY ran a different command than approved"
		}
	}
	return ""
}

// unasked names what a finished call did that Vela should have been asked for.
// AGY's own rules allow more than those that Vela writes, for example its
// temporary folder.
func unasked(level Level, tool, started string, approved bool, approvedCmd string, args json.RawMessage, workspace, privateDir string) string {
	if tool == "" {
		tool = started
	}
	switch tool {
	case "write_file", "edit_file":
		if level == RunCommands {
			var input struct{ Path string }
			if json.Unmarshal(args, &input) != nil {
				return "AGY changed a file outside the project folder or through a link"
			}
			if _, safe := adapters.Target(workspace, input.Path, adapters.AccessCreate); !safe {
				return "AGY changed a file outside the project folder or through a link"
			}
			return ""
		}
		if !approved {
			return "AGY changed a file without asking Vela"
		}
	case "run_command":
		if !approved {
			return "AGY ran a command without asking Vela"
		}
		if msg := checkCommandArgsMatch(args, approvedCmd); msg != "" {
			return msg
		}
	case "read_file":
		var input struct{ Path string }
		if json.Unmarshal(args, &input) != nil || !within(workspace, input.Path) && !within(privateDir, input.Path) {
			return "AGY read a file outside the project folder"
		}
	}
	return ""
}

func within(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}

// commandRan tells a command that ended badly from one that never started.
func commandRan(output json.RawMessage) bool {
	var result struct {
		ExitCode *int `json:"exit_code"`
	}
	return json.Unmarshal(output, &result) == nil && result.ExitCode != nil
}
