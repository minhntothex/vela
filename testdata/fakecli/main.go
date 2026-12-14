// Command fakecli supplies synthetic process and stream scenarios for Vela tests.
package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) != 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "success":
		fmt.Println(`{"type":"accepted"}`)
	case "malformed":
		fmt.Println(`{"type":"result","text":`)
		return
	case "stderr-flood":
		line := strings.Repeat("x", 1023) + "\n"
		for range 1024 {
			if _, err := os.Stderr.WriteString(line); err != nil {
				os.Exit(1)
			}
		}
	case "timeout":
		hang()
	case "grandchild":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(1)
		}
		child := exec.Command(exe, "hang-child")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Run(); err != nil {
			os.Exit(1)
		}
		return
	case "hang-child":
		// Remain alive with both pipes open after a graceful group signal.
		signal.Ignore(syscall.SIGTERM)
		hang()
	default:
		os.Exit(2)
	}
	fmt.Println(`{"type":"result","text":"synthetic success"}`)
}

func hang() {
	fmt.Printf("{\"type\":\"ready\",\"pid\":%d,\"ppid\":%d}\n", os.Getpid(), os.Getppid())
	// Limit the lifetime even if the caller crashes without cleaning up.
	time.Sleep(time.Minute)
	os.Exit(1)
}
