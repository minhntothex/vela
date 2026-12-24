package codex

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

func TestChosenServers(t *testing.T) {
	a := Adapter{MCPServers: true, Servers: []string{"mine", "off by the user"}}
	config := configReply("mine", "off by the user", "other")
	list := listReply(5, "", listed("mine", "connected", "ping"), listed("off by the user", "disabled"), listed("other", "disabled"))
	o := exchange(t.Context(), t, a, attempt(t), &script{frames: []string{
		initialized, config, startupNotice("mine", "starting"), emptySources, startupNotice("mine", "ready"), list, started, final, completed,
	}})
	o.completed(t)
	if got := strings.Join(o.methods(), " "); got != "initialize initialized config/read thread/start mcpServerStatus/list turn/start" {
		t.Fatal(got)
	}
	// Nothing is sent for a chosen server, so the user's own setting stays.
	want := decoded(t, `{"project_doc_max_bytes":0,"skills":{"include_instructions":false,"bundled":{"enabled":false}},
		"features":{"hooks":false,"plugins":false,"apps":false,"computer_use":false,"browser_use":false},
		"mcp_servers":{"other":{"enabled":false}}}`)
	if got := o.params(t, "thread/start")[0]["config"]; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}

	plugin := listed("mine", "connected", "ping")
	plugin["pluginId"] = "bundle"
	noTools := listed("mine", "connected")
	delete(noTools, "tools")
	others := []map[string]any{listed("off by the user", "disabled"), listed("other", "disabled")}
	mine := listed("mine", "connected", "ping")
	with := func(servers ...map[string]any) string { return listReply(5, "", append(servers, others...)...) }
	for name, tc := range map[string]struct {
		frames []string
		want   refusal
	}{
		"a server not chosen runs": {[]string{listReply(5, "", mine, listed("other", "connected", "ping"))}, serverLeft},
		"a server nobody named":    {[]string{with(mine, listed("extra", "disabled"))}, serverLeft},
		"a plugin of that name":    {[]string{with(plugin)}, serverLeft},
		"a chosen without tools":   {[]string{with(noTools)}, noThreadList},
		"a notice of another":      {[]string{startupNotice("other", "starting"), with(mine)}, serverLeft},
		"a notice without a name":  {[]string{`{"method":"mcpServer/startupStatus/updated","params":{"status":"ready"}}`, with(mine)}, serverLeft},
		"a notice with a number":   {[]string{`{"method":"mcpServer/startupStatus/updated","params":{"name":5}}`, with(mine)}, serverLeft},
		"no list":                  {[]string{`{"id":5,"error":{"code":-1,"message":"secret"}}`}, noThreadList},
	} {
		t.Run(name, func(t *testing.T) {
			frames := append([]string{initialized, config, emptySources}, tc.frames...)
			exchange(t.Context(), t, a, attempt(t), &script{frames: frames}).refused(t, tc.want)
		})
	}
}

func TestChosenServerMissing(t *testing.T) {
	const note = `MCP servers left out, not in the Codex configuration: "gone", "plugin"`
	a := Adapter{MCPServers: true, Servers: []string{"gone", "plugin"}}
	config := configReply("other")

	o := exchange(t.Context(), t, a, attempt(t), &script{frames: allOff(config, emptySources, listReply(5, "", listed("other", "disabled")))})
	if o.err != nil || len(o.events) != 2 || o.events[0].Kind != executor.Activity || o.events[0].Text != note ||
		o.events[1].Result.Status != executor.Completed {
		t.Fatal(o.err, o.events)
	}
	// A chosen name that the configuration lacks does not let a server of that
	// name, such as a plugin's, into the thread.
	for _, frames := range [][]string{
		{listReply(5, "", listed("plugin", "connected", "ping"))},
		{startupNotice("plugin", "ready"), listReply(5, "")},
	} {
		s := &script{frames: append([]string{initialized, config, emptySources}, frames...)}
		o = exchange(t.Context(), t, a, attempt(t), s)
		if len(o.events) != 2 || o.events[1].Result.Reason != string(serverLeft) || slices.Contains(o.methods(), "turn/start") {
			t.Fatal(o.events, o.methods())
		}
	}
}

// With the switch off a list is not consulted.
func TestListWithServersOff(t *testing.T) {
	a := Adapter{Servers: []string{"tool"}}
	o := exchange(t.Context(), t, a, attempt(t), &script{frames: allOff(configReply("tool"), emptySources, listReply(5, "", listed("tool", "connected")))})
	o.refused(t, serverLeft)
}

func TestConfiguredServerNames(t *testing.T) {
	names := func(frames ...string) ([]string, error, outcome) {
		s := &script{frames: frames}
		got, err := Adapter{Transport: &transport{session: s}}.ServerNames(t.Context(), t.TempDir())
		if !s.closed {
			t.Fatal("session left open")
		}
		return got, err, outcome{script: s}
	}
	got, err, o := names(initialized, configReply("b", "a"))
	if err != nil || !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal(got, err)
	}
	if methods := strings.Join(o.methods(), " "); methods != "initialize initialized config/read" {
		t.Fatal(methods)
	}
	if params := o.params(t, "config/read")[0]; len(params) != 0 {
		t.Fatal("read the settings of a folder", params)
	}
	for _, reply := range []string{`{"id":4,"error":{"message":"secret"}}`, `{"id":4,"result":{"config":{"mcp_servers":{"a":"secret"}}}}`} {
		got, err, _ := names(initialized, reply)
		if err == nil || got != nil || strings.Contains(err.Error(), "secret") {
			t.Fatal(got, err)
		}
	}
}
