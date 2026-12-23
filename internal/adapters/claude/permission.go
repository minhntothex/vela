package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/minhntothex/vela/internal/executor"
)

// permissionReply answers one tool request. mustAsk says whether a change to a
// workspace-relative path needs the user; edited records each one that did not.
func permissionReply(ctx context.Context, a executor.Attempt, f frame, ask AskPermission, mustAsk func(rel string) bool, edited func(string)) []byte {
	r := f.Request
	result := denial()
	field := "file_path"
	if r.Tool == "Glob" || r.Tool == "Grep" {
		field = "path"
	}
	var name string
	var input map[string]json.RawMessage
	if json.Unmarshal(r.Input, &input) == nil && json.Unmarshal(input[field], &name) == nil {
		if rel, ok := target(a.Workspace, name, r.Tool); ok {
			edit := r.Tool == "Write" || r.Tool == "Edit"
			unasked := edit && !mustAsk(rel)
			description := r.Tool + " " + rel
			allow := !edit || unasked || ask(ctx, a.Key, f.RequestID, description)
			// The user may have left the panel open while the tree changed.
			current, safe := target(a.Workspace, name, r.Tool)
			if unasked && safe && current == rel && mustAsk(rel) {
				unasked, allow = false, ask(ctx, a.Key, f.RequestID, description)
				current, safe = target(a.Workspace, name, r.Tool)
			}
			if allow && safe && current == rel && ctx.Err() == nil {
				input[field], _ = json.Marshal(filepath.Join(a.Workspace, rel))
				result = map[string]any{"behavior": "allow", "updatedInput": input}
				if unasked {
					edited(description)
				}
			}
		}
	}
	return response(f.RequestID, result)
}

func denial() map[string]any { return map[string]any{"behavior": "deny", "message": "Denied by Vela"} }

// response is the control line that answers one tool request.
func response(requestID string, result map[string]any) []byte {
	reply, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": requestID, "response": result,
	}})
	return append(reply, '\n')
}

// Require real parent directories. Only Write may create what is missing below
// the last of them. Edit and Write refuse a file with a second hard link.
func target(root, name, tool string) (string, bool) {
	switch tool {
	case "Read", "Edit", "Write", "Glob", "Grep":
	default:
		return "", false
	}
	if !filepath.IsAbs(root) || strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\x00\r\n") {
		return "", false
	}
	for _, part := range strings.Split(root+"/"+name, "/") {
		if part == ".." || strings.EqualFold(part, ".git") {
			return "", false
		}
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(root, name)
	}
	rel, err := filepath.Rel(root, name)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	dir, err := filepath.EvalSymlinks(root)
	if err != nil || dir != root {
		return "", false
	}
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) && tool == "Write" {
			return rel, true
		}
		if i == len(parts)-1 {
			if err != nil {
				return "", false
			}
			if info.Mode().IsRegular() {
				return rel, (tool != "Edit" && tool != "Write") || singleLink(info)
			}
			return rel, info.IsDir() && (tool == "Glob" || tool == "Grep")
		}
		if err != nil || !info.IsDir() {
			return "", false
		}
	}
	return "", false
}
