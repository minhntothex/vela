// Command asker is the Claude Code fixture of the question smoke. It asks to run
// the command in command.txt and runs what the reply allows.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func emit(frame map[string]any) {
	data, err := json.Marshal(frame)
	must(err)
	fmt.Println(string(data))
}

func main() {
	must(os.WriteFile("arguments.txt", []byte(strings.Join(os.Args[1:], "\n")+"\n"), 0600))
	in := bufio.NewScanner(os.Stdin)
	if !in.Scan() { // the prompt
		os.Exit(2)
	}
	command, err := os.ReadFile("command.txt")
	must(err)
	// The first frame lists the tools of --tools, the last argument.
	emit(map[string]any{"type": "system", "subtype": "init", "session_id": "s",
		"tools": strings.Split(os.Args[len(os.Args)-1], ","), "mcp_servers": []any{}, "skills": []any{}})
	emit(map[string]any{"type": "control_request", "request_id": "r1", "request": map[string]any{
		"subtype": "can_use_tool", "tool_name": "Bash", "input": map[string]any{"command": string(command)}}})
	if !in.Scan() {
		os.Exit(2)
	}
	var reply struct {
		Response struct {
			Response struct {
				Behavior     string
				UpdatedInput struct{ Command string }
			}
		}
	}
	must(json.Unmarshal(in.Bytes(), &reply))
	if reply.Response.Response.Behavior != "allow" {
		os.Exit(3)
	}
	must(exec.Command("/bin/sh", "-c", reply.Response.Response.UpdatedInput.Command).Run())
	emit(map[string]any{"type": "result", "session_id": "s", "subtype": "success", "is_error": false,
		"stop_reason": "end_turn", "result": "Done"})
}
