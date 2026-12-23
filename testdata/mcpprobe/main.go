// Command mcpprobe is a stdio MCP server with one tool, read_code, which returns
// a value that exists nowhere else. It appends its start and the value of each
// call to the file named by its argument.
package main

import (
	"bufio"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
)

func main() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	log, err := os.OpenFile(os.Args[1], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		os.Exit(1)
	}
	fmt.Fprintln(log, "started")
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 4096), 1<<20)
	for in.Scan() {
		var request struct {
			ID     json.RawMessage
			Method string
			Params struct {
				ProtocolVersion string
				Name            string
			}
		}
		// A notification has no id and needs no reply.
		if json.Unmarshal(in.Bytes(), &request) != nil || request.ID == nil {
			continue
		}
		reply := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch {
		case request.Method == "initialize":
			reply["result"] = map[string]any{
				"protocolVersion": request.Params.ProtocolVersion, "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]string{"name": "probe", "version": "1"},
			}
		case request.Method == "ping":
			reply["result"] = map[string]any{}
		case request.Method == "tools/list":
			reply["result"] = map[string]any{"tools": []any{map[string]any{
				"name": "read_code", "description": "Returns the code.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}},
			}}}
		case request.Method == "tools/call" && request.Params.Name == "read_code":
			value := "PROBE-" + rand.Text()[:10]
			fmt.Fprintln(log, value)
			reply["result"] = map[string]any{"content": []any{map[string]string{"type": "text", "text": value}}}
		default:
			reply["error"] = map[string]any{"code": -32601, "message": "method not found"}
		}
		line, _ := json.Marshal(reply)
		os.Stdout.Write(append(line, '\n'))
	}
}
