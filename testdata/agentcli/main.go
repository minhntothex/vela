// Command agentcli exercises the adapters through synthetic stdio exchanges.
package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	mode := os.Getenv("VELA_FIXTURE_MODE")
	// A failsafe bounds the fixture even when the harness itself crashes.
	time.AfterFunc(time.Minute, func() { os.Exit(3) })
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "--grandchild":
		signal.Ignore(syscall.SIGTERM)
		must(os.WriteFile("child-ready", []byte(strconv.Itoa(os.Getpid())), 0600))
		time.Sleep(time.Minute)
		return
	case "--agy-child":
		runAGYChild(os.Args[2:])
		return
	case "--version":
		if strings.HasPrefix(mode, "agy-") {
			runAGY(strings.TrimPrefix(mode, "agy-"), os.Args[1:])
			return
		}
		if strings.HasPrefix(mode, "codex-") {
			fmt.Println("codex-cli 0.177.3")
		} else {
			fmt.Println("2.1.346 (Claude Code)")
		}
		return
	case "auth":
		fmt.Println(`{"loggedIn":true}`)
		return
	}
	if strings.HasPrefix(mode, "agy-") {
		runAGY(strings.TrimPrefix(mode, "agy-"), os.Args[1:])
		return
	}
	for range 1024 {
		io.WriteString(os.Stderr, "fixture-secret "+strings.Repeat("x", 1024)+"\n")
	}
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 4096), 16<<20)
	if strings.HasPrefix(mode, "codex-") {
		if strings.Join(os.Args[1:], " ") != "app-server --stdio" {
			os.Exit(2)
		}
		codex(in, strings.TrimPrefix(mode, "codex-"))
	} else {
		claude(in, strings.TrimPrefix(mode, "claude-"))
	}
}

func must(err error) {
	if err != nil {
		os.Exit(2)
	}
}

func ready() {
	must(os.WriteFile("parent-ready", []byte(strconv.Itoa(os.Getpid())), 0600))
}

func hang() {
	self, err := os.Executable()
	must(err)
	child := exec.Command(self, "--grandchild")
	child.Stdout, child.Stderr = os.Stdout, os.Stderr
	must(child.Run())
}

func claude(in *bufio.Scanner, mode string) {
	if !in.Scan() || !json.Valid(in.Bytes()) {
		os.Exit(2)
	}
	fmt.Println(`{"type":"system","subtype":"init","session_id":"s","tools":[],"mcp_servers":[],"skills":[]}`)
	fmt.Println(`{"type":"assistant","session_id":"s","message":{"content":[{"type":"text","text":"partial"}]}}`)
	ready()
	switch mode {
	case "hang":
		hang()
	case "cancel", "ack-only":
		if !in.Scan() || !strings.Contains(in.Text(), `"subtype":"interrupt"`) {
			os.Exit(2)
		}
		fmt.Println(`{"type":"control_response","response":{"subtype":"success","request_id":"stop-1"}}`)
		if mode == "cancel" {
			fmt.Println(`{"type":"result","session_id":"s","subtype":"error_during_execution","is_error":true,"result":"fixture-secret"}`)
		}
	case "failure":
		fmt.Println(`{"type":"result","session_id":"s","subtype":"error_during_execution","is_error":true,"result":"fixture-secret"}`)
	case "oversize":
		fmt.Println(strings.Repeat("x", (1<<20)+1))
	case "success":
		fmt.Println(`{"type":"result","session_id":"s","subtype":"success","is_error":false,"stop_reason":"end_turn","result":"VELA_OK"}`)
	default:
		os.Exit(2)
	}
}

func codex(in *bufio.Scanner, mode string) {
	for in.Scan() {
		var req struct {
			ID     int
			Method string
			Params struct{ Input []struct{ Text string } }
		}
		must(json.Unmarshal(in.Bytes(), &req))
		switch req.Method {
		case "initialize":
			fmt.Printf("{\"id\":%d,\"result\":{\"userAgent\":\"synthetic\"}}\n", req.ID)
		case "initialized":
		case "thread/start":
			fmt.Printf("{\"id\":%d,\"result\":{\"thread\":{\"id\":\"thread\"},\"sandbox\":{\"type\":\"readOnly\"},\"approvalPolicy\":\"on-request\",\"instructionSources\":[]}}\n", req.ID)
		case "config/read":
			fmt.Printf("{\"id\":%d,\"result\":{\"config\":{}}}\n", req.ID)
		case "mcpServerStatus/list":
			fmt.Printf("{\"id\":%d,\"result\":{\"data\":[]}}\n", req.ID)
		case "turn/start":
			if mode == "large" {
				large(req.ID, req.Params.Input[0].Text)
				continue
			}
			fmt.Printf("{\"id\":%d,\"result\":{\"turn\":{\"id\":\"turn\",\"status\":\"inProgress\"}}}\n", req.ID)
			fmt.Println(`{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"id":"answer","type":"agentMessage","phase":"final_answer","text":"VELA_OK"}}}`)
			ready()
			switch mode {
			case "hang":
				hang()
			case "failure":
				fmt.Println(`{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"failed","error":"fixture-secret"}}}`)
			case "oversize":
				fmt.Println(strings.Repeat("x", (8<<20)+1))
			case "success":
				fmt.Println(`{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}`)
			}
		case "turn/interrupt":
			fmt.Printf("{\"id\":%d,\"result\":{}}\n", req.ID)
			if mode == "cancel" {
				fmt.Println(`{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"interrupted"}}}`)
			} else {
				return
			}
		default:
			os.Exit(2)
		}
	}
}

// large echoes the prompt as Codex does, before and after the reply to
// turn/start, adds a large command item and answers with the prompt's digest.
func large(id int, prompt string) {
	item := func(method string, item map[string]any) {
		data, err := json.Marshal(map[string]any{"method": method,
			"params": map[string]any{"threadId": "thread", "turnId": "turn", "item": item}})
		must(err)
		fmt.Printf("%s\n", data)
	}
	echo := map[string]any{"id": "user", "type": "userMessage", "content": []any{map[string]any{"type": "text", "text": prompt}}}
	item("item/started", echo)
	item("item/completed", echo)
	fmt.Printf("{\"id\":%d,\"result\":{\"turn\":{\"id\":\"turn\",\"status\":\"inProgress\"}}}\n", id)
	item("item/started", echo)
	item("item/completed", echo)
	item("item/completed", map[string]any{"id": "command", "type": "commandExecution", "aggregatedOutput": strings.Repeat("<", 1<<20)})
	item("item/completed", map[string]any{"id": "answer", "type": "agentMessage", "phase": "final_answer",
		"text": fmt.Sprintf("%x", sha256.Sum256([]byte(prompt)))})
	ready()
	fmt.Println(`{"method":"turn/completed","params":{"threadId":"thread","turn":{"id":"turn","status":"completed"}}}`)
}
