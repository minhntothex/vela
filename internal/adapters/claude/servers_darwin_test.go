package claude

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

func TestChosenServers(t *testing.T) {
	// "a_b" and "a.b__x" give tool names that look like those of "a.b".
	const config = `{"mcpServers":{"a.b":{"command":"one","args":["<x> & y"],"env":{"K":"${V}"}},
		"a_b":{"command":"two"},"a.b__x":{"command":"three"},"dup":{"command":"first"},"dup":{"command":"last"}},"other":1}`
	root := workspace(t, map[string]string{".mcp.json": config})

	got := runSession(t, Adapter{Level: ReadOnly, MCP: true, Servers: []string{"a.b", "dup", "gone"}}, root, true, []string{"a.b", "dup"},
		toolRequest("mcp__a_b__ping", "a.b", `{}`),
		toolRequest("mcp__a_b__ping", "a_b", `{}`),
		toolRequest("mcp__a_b__x__ping", "a.b__x", `{}`),
	)
	const copied = `{"mcpServers":{"a.b":{"command":"one","args":["<x> & y"],"env":{"K":"${V}"}},"dup":{"command":"last"}}}` + "\n"
	if got.err != nil || got.result.Status != executor.Completed || got.servers != copied {
		t.Fatalf("%v %+v %s", got.err, got.result, got.servers)
	}
	const denied = "Denied without asking: unknown MCP server"
	if !slices.Equal(got.notes, []string{`MCP servers left out, not in .mcp.json: "gone"`, denied, denied}) {
		t.Fatal(got.notes)
	}
	if len(got.questions) != 1 || len(got.replies) != 3 || allowedInput(t, got.replies[0]) == "" ||
		allowedInput(t, got.replies[1]) != "" || allowedInput(t, got.replies[2]) != "" {
		t.Fatal(got.questions, got.replies)
	}

	// A server that was not chosen refuses the turn when the first frame has it.
	got = runSession(t, Adapter{Level: ReadOnly, MCP: true, Servers: []string{"a.b"}}, root, true, []string{"a_b"})
	if got.result.Status != executor.Failed {
		t.Fatalf("a server that was not chosen: %+v", got.result)
	}
}

func TestNoChosenServerPresent(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"other servers": {".mcp.json": `{"mcpServers":{"probe":{}}}`},
		"no file":       nil,
	} {
		got := runSession(t, Adapter{MCP: true, Servers: []string{"gone"}}, workspace(t, files), true, nil)
		if got.result.Status != executor.Completed || !slices.Contains(got.args, "--safe-mode") || got.value("--mcp-config") != "" ||
			!slices.Equal(got.notes, []string{`MCP servers left out, not in .mcp.json: "gone"`}) {
			t.Fatal(name, got.result, got.args, got.notes)
		}
	}

	// With no server passed there is no server command a prompt could run.
	root := workspace(t, map[string]string{".mcp.json": `{"mcpServers":{"probe":{}}}`})
	for chosen, want := range map[string]executor.Status{"gone": executor.Completed, "probe": executor.Failed} {
		a := Adapter{MCP: true, Servers: []string{chosen}, Ask: func(context.Context, executor.AttemptKey, string, string) bool { return true }}
		a.Transport = fakeTransport{run: func(r Request, line func([]byte) bool) (*int, error) {
			line([]byte(firstFrame(r.Args)))
			line([]byte(final))
			return new(int), nil
		}}
		input := attempt
		input.Workspace, input.Prompt = root, "/mcp__probe__hello"
		var result executor.Result
		err := a.Run(t.Context(), input, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				result = e.Result
			}
		})
		if err != nil || result.Status != want {
			t.Fatal(chosen, result, err)
		}
	}
}

func TestProjectServers(t *testing.T) {
	root := workspace(t, map[string]string{".mcp.json": `{"mcpServers":{"b":{"command":"PRIVATE"},"a":{}}}`})
	if names, err := ProjectServers(root); err != nil || !slices.Equal(names, []string{"a", "b"}) {
		t.Fatal(names, err)
	}
	if names, err := ProjectServers(t.TempDir()); err != nil || len(names) != 0 {
		t.Fatal(names, err)
	}
	for _, content := range []string{`{"mcpServers":["PRIVATE"]}`, `PRIVATE`} {
		names, err := ProjectServers(workspace(t, map[string]string{".mcp.json": content}))
		if err == nil || names != nil || strings.Contains(err.Error(), "PRIVATE") {
			t.Fatal(names, err)
		}
	}
}

// The copy stays JSON that decodes to the project's own definitions.
func TestOnlyServersKeepsDefinitions(t *testing.T) {
	file := []byte(`{"command":"c","nested":{"n":12345678901234567890}}`)
	data, present, missing, err := onlyServers(map[string]json.RawMessage{"s": file}, []string{"s"})
	if err != nil || !slices.Equal(present, []string{"s"}) || missing != nil ||
		string(data) != `{"mcpServers":{"s":`+string(file)+"}}\n" {
		t.Fatal(string(data), present, missing, err)
	}
}
