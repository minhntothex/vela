package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/redact"
)

// maxQuestion bounds the whole question. Vela denies a call it cannot show.
const maxQuestion = 4 << 10

// question answers a Bash or MCP request. The user sees everything that runs,
// and the reply carries nothing else. Edit without asking does not apply.
func question(ctx context.Context, a executor.Attempt, f frame, ask AskPermission, secrets, servers []string, denied func(why string)) []byte {
	var text, why string
	var input any
	if f.Request.Tool == "Bash" {
		text, input, why = command(f.Request.Input)
	} else {
		text, input, why = call(f, servers)
	}
	if why == "" && len(text) > maxQuestion {
		why = "too long to show"
	}
	if why == "" && redact.Text(text, secrets...) != text {
		why = "it holds a secret"
	}
	if why != "" {
		denied(why)
	} else if ask != nil && ask(ctx, a.Key, f.RequestID, text) && ctx.Err() == nil {
		return response(f.RequestID, map[string]any{"behavior": "allow", "updatedInput": input})
	}
	return response(f.RequestID, denial())
}

// command shows a Bash call. Only the command and its timeout are kept.
func command(raw json.RawMessage) (text string, input any, why string) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return "", nil, "unreadable input"
	}
	var line string
	var timeout float64
	for name, value := range fields {
		var on bool
		var err error
		switch name {
		case "command":
			err = json.Unmarshal(value, &line)
		case "timeout":
			err = json.Unmarshal(value, &timeout)
		case "description": // Neither shown nor passed on.
		case "run_in_background", "dangerouslyDisableSandbox":
			if err = json.Unmarshal(value, &on); on {
				return "", nil, name + " is not allowed"
			}
		default:
			return "", nil, "unknown input field"
		}
		if err != nil {
			return "", nil, "unreadable input"
		}
	}
	if line == "" {
		return "", nil, "unreadable input"
	}
	allowed := map[string]any{"command": line}
	text = "Run command"
	if timeout != 0 {
		allowed["timeout"] = timeout
		text += " with a timeout of " + strconv.FormatFloat(timeout, 'f', -1, 64) + " ms"
	}
	return text + ":\n" + visible(line), allowed, ""
}

// call shows an MCP call with all of its arguments.
func call(f frame, servers []string) (text string, input any, why string) {
	server, tool := f.Request.Server.Name, f.Request.Tool
	if !slices.Contains(servers, server) || !strings.HasPrefix(tool, toolPrefix(server)) {
		return "", nil, "unknown MCP server"
	}
	var arguments map[string]any
	decoder := json.NewDecoder(bytes.NewReader(f.Request.Input))
	decoder.UseNumber() // A float would change large numbers.
	if decoder.Decode(&arguments) != nil || arguments == nil {
		return "", nil, "unreadable input"
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(arguments) != nil {
		return "", nil, "unreadable input"
	}
	raw := bytes.TrimSuffix(encoded.Bytes(), []byte("\n"))
	// A name with a line break must not look like a part of the question.
	name := func(s string) string { return strings.ReplaceAll(visible(s), "\n", "⟨U+000A⟩") }
	text = "Call MCP tool " + name(tool) + " of server " + name(server) + ":\n" + visible(string(raw))
	return text, json.RawMessage(raw), ""
}

// visible spells out whatever a question could hide or reorder, as ⟨U+202E⟩:
// controls but the line feed, direction marks, odd spaces, characters without a
// shape and right-to-left letters. The bracket is spelled out too, so a command
// cannot write the notation itself.
func visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r != '⟨' && r != 0x2800 && unicode.IsPrint(r) && !rightToLeft(r) &&
			!unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			b.WriteRune(r)
			continue
		}
		fmt.Fprintf(&b, "⟨U+%04X⟩", r)
	}
	return b.String()
}

// rightToLeft covers the blocks Unicode reserves for right-to-left scripts.
func rightToLeft(r rune) bool {
	return r >= 0x0590 && r <= 0x08FF || r >= 0xFB1D && r <= 0xFDFF || r >= 0xFE70 && r <= 0xFEFF ||
		r >= 0x10800 && r <= 0x10FFF || r >= 0x1E800 && r <= 0x1EFFF
}
