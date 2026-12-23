// Command scheduler records synthetic CLI inputs in a disposable workspace.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func record(step, prompt string) {
	f, err := os.OpenFile("dispatch", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	must(err)
	_, err = f.WriteString(step + "\n")
	must(err)
	must(f.Close())
	must(os.WriteFile(step+".txt", []byte(prompt), 0600))
}

// In the recovery test, log each process start outside the workspace and
// database. Exec preserves the process group and the real command exit code.
func traceStart(path string) {
	name := filepath.Base(os.Args[0])
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	must(err)
	_, err = fmt.Fprintln(f, os.Getpid(), name)
	must(err)
	must(f.Close())

	env := os.Environ()
	var command string
	switch name {
	case "go":
		if !slices.Equal(os.Args[1:], []string{"test", "-v", "./..."}) {
			os.Exit(2)
		}
		command = filepath.Join(runtime.GOROOT(), "bin", "go")
	case "git":
		if !slices.Equal(os.Args[1:], []string{"diff", "--stat"}) {
			os.Exit(2)
		}
		command = "/usr/bin/git"
		env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
	default:
		return
	}
	must(syscall.Exec(command, append([]string{command}, os.Args[1:]...), env))
}

func main() {
	if path := os.Getenv("VELA_SCHEDULER_TRACE"); path != "" {
		traceStart(path)
	}
	in := bufio.NewScanner(os.Stdin)
	switch {
	case filepath.Base(os.Args[0]) == "git":
		record("summary", "")
		os.Exit(2)
	case os.Args[1] == "-p":
		var req struct{ Message struct{ Content string } }
		if !in.Scan() {
			os.Exit(2)
		}
		must(json.Unmarshal(in.Bytes(), &req))
		step, answer := "plan", "\ufeff  Plan π\r\n{{ inputs.task }}\r\n"
		if strings.HasPrefix(req.Message.Content, "Review ") {
			step, answer = "review", "Review OK\n"
		}
		record(step, req.Message.Content)
		// The first frame lists the tools of --tools, the last argument.
		tools := []string{}
		if list := os.Args[len(os.Args)-1]; list != "" {
			tools = strings.Split(list, ",")
		}
		data, err := json.Marshal(tools)
		must(err)
		fmt.Printf(`{"type":"system","subtype":"init","session_id":"s","tools":%s,"mcp_servers":[],"skills":[]}`+"\n", data)
		data, err = json.Marshal(answer)
		must(err)
		fmt.Printf(`{"type":"result","session_id":"s","subtype":"success","is_error":false,"stop_reason":"end_turn","result":%s}`+"\n", data)
	case os.Args[1] == "app-server":
		for in.Scan() {
			var req struct {
				ID     int
				Method string
				Params struct{ Input []struct{ Text string } }
			}
			must(json.Unmarshal(in.Bytes(), &req))
			switch req.Method {
			case "initialize":
				fmt.Printf(`{"id":%d,"result":{"userAgent":"synthetic"}}`+"\n", req.ID)
			case "initialized":
			case "thread/start":
				fmt.Printf(`{"id":%d,"result":{"thread":{"id":"t"},"sandbox":{"type":"readOnly"},"approvalPolicy":"on-request","instructionSources":[]}}`+"\n", req.ID)
			case "config/read":
				fmt.Printf(`{"id":%d,"result":{"config":{}}}`+"\n", req.ID)
			case "mcpServerStatus/list":
				fmt.Printf(`{"id":%d,"result":{"data":[]}}`+"\n", req.ID)
			case "turn/start":
				record("implement", req.Params.Input[0].Text)
				fmt.Printf(`{"id":%d,"result":{"turn":{"id":"u","status":"inProgress"}}}`+"\n", req.ID)
				fmt.Println(`{"method":"item/completed","params":{"threadId":"t","turnId":"u","item":{"id":"a","type":"agentMessage","phase":"final_answer","text":"Done"}}}`)
				fmt.Println(`{"method":"turn/completed","params":{"threadId":"t","turn":{"id":"u","status":"completed"}}}`)
			default:
				os.Exit(2)
			}
		}
	default:
		os.Exit(2)
	}
}
