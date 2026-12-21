package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/minhntothex/vela/internal/executor"
)

func permissionReply(ctx context.Context, a executor.Attempt, f frame, ask AskPermission) []byte {
	r := f.Request
	result := map[string]any{"behavior": "deny", "message": "Denied by Vela"}
	field := "file_path"
	if r.Tool == "Glob" || r.Tool == "Grep" {
		field = "path"
	}
	var name string
	var input map[string]json.RawMessage
	if json.Unmarshal(r.Input, &input) == nil && json.Unmarshal(input[field], &name) == nil {
		if rel, ok := target(a.Workspace, name, r.Tool); ok {
			allow := true
			if r.Tool == "Write" || r.Tool == "Edit" {
				allow = ask(ctx, a.Key, f.RequestID, r.Tool+" "+rel)
			}
			// The user may have left the panel open while the tree changed.
			if current, safe := target(a.Workspace, name, r.Tool); allow && safe && current == rel && ctx.Err() == nil {
				input[field], _ = json.Marshal(filepath.Join(a.Workspace, rel))
				result = map[string]any{"behavior": "allow", "updatedInput": input}
			}
		}
	}
	reply, _ := json.Marshal(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": f.RequestID, "response": result,
	}})
	return append(reply, '\n')
}

// Require real parent directories. Only Write may create a missing leaf.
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
		if i == len(parts)-1 {
			if os.IsNotExist(err) && tool == "Write" {
				return rel, true
			}
			return rel, err == nil && (info.Mode().IsRegular() || info.IsDir() && (tool == "Glob" || tool == "Grep"))
		}
		if err != nil || !info.IsDir() {
			return "", false
		}
	}
	return "", false
}
