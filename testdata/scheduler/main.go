// Command scheduler records synthetic CLI inputs in a disposable workspace.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func main() {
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
		fmt.Println(`{"type":"system","subtype":"init","session_id":"s"}`)
		data, err := json.Marshal(answer)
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
				fmt.Printf(`{"id":%d,"result":{"thread":{"id":"t"},"sandbox":{"type":"readOnly"},"approvalPolicy":"on-request"}}`+"\n", req.ID)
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
