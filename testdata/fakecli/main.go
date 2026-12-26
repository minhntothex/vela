// Command fakecli supplies synthetic process and stream scenarios for Vela tests.
package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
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
	case "sleep-detached":
		// Runs in its own process group without inheriting stdout/stderr pipes.
		signal.Ignore(syscall.SIGTERM)
		time.Sleep(time.Minute)
		return
	case "group-leader-exit-before":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(1)
		}
		sub := exec.Command(exe, "success")
		sub.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		if err := sub.Run(); err != nil {
			os.Exit(1)
		}
		fmt.Printf("{\"child\":%d,\"leader\":%d}\n", os.Getpid(), sub.Process.Pid)
		return
	case "group-leader-outlive":
		sub := startOwnGroup("sleep-detached")
		fmt.Printf("{\"child\":%d,\"leader\":%d}\n", os.Getpid(), sub.Process.Pid)
		return
	case "group-leader-sigterm":
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGTERM)
		sub := startOwnGroup("sleep-detached")
		fmt.Printf("{\"child\":%d,\"leader\":%d}\n", os.Getpid(), sub.Process.Pid)
		select {
		case <-ch:
			// Take 1 s to clean up so default 250 ms grace kills us, while a
			// longer TermGrace lets us terminate the other-group command cleanly.
			time.Sleep(time.Second)
			_ = syscall.Kill(-sub.Process.Pid, syscall.SIGKILL)
			_ = sub.Wait()
			return
		case <-time.After(time.Minute):
			_ = syscall.Kill(-sub.Process.Pid, syscall.SIGKILL)
			os.Exit(1)
		}
	case "group-leader-sigkill":
		signal.Ignore(syscall.SIGTERM)
		sub := startOwnGroup("sleep-detached")
		fmt.Printf("{\"child\":%d,\"leader\":%d}\n", os.Getpid(), sub.Process.Pid)
		time.Sleep(time.Minute)
		os.Exit(1)
	case "group-leader-grandchild":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(1)
		}
		r, w, err := os.Pipe()
		if err != nil {
			os.Exit(1)
		}
		subInR, subInW, err := os.Pipe()
		if err != nil {
			os.Exit(1)
		}
		sub := exec.Command(exe, "spawn-grandchild")
		sub.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		sub.Stdin = subInR
		sub.Stdout = w
		if err := sub.Start(); err != nil {
			os.Exit(1)
		}
		_ = subInR.Close()
		_ = w.Close()
		var gcPID int
		if _, err := fmt.Fscanf(r, "%d\n", &gcPID); err != nil {
			os.Exit(1)
		}
		_ = r.Close()
		fmt.Printf("{\"child\":%d,\"leader\":%d,\"grandchild\":%d}\n", os.Getpid(), sub.Process.Pid, gcPID)
		// Wait for caller to close stdin before letting leader exit while grandchild stays alive.
		_, _ = io.Copy(io.Discard, os.Stdin)
		_ = subInW.Close()
		_ = sub.Wait()
		return
	case "spawn-grandchild":
		exe, err := os.Executable()
		if err != nil {
			os.Exit(1)
		}
		gc := exec.Command(exe, "sleep-detached")
		// Stay in the leader's process group (no Setpgid).
		if err := gc.Start(); err != nil {
			os.Exit(1)
		}
		fmt.Printf("%d\n", gc.Process.Pid)
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	case "print-env":
		if len(os.Args) != 3 {
			os.Exit(2)
		}
		fmt.Printf("%s=%s\n", os.Args[2], os.Getenv(os.Args[2]))
		return
	default:
		os.Exit(2)
	}
	fmt.Println(`{"type":"result","text":"synthetic success"}`)
}

func startOwnGroup(mode string) *exec.Cmd {
	exe, err := os.Executable()
	if err != nil {
		os.Exit(1)
	}
	sub := exec.Command(exe, mode)
	sub.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := sub.Start(); err != nil {
		os.Exit(1)
	}
	return sub
}

func hang() {
	fmt.Printf("{\"type\":\"ready\",\"pid\":%d,\"ppid\":%d}\n", os.Getpid(), os.Getppid())
	// Limit the lifetime even if the caller crashes without cleaning up.
	time.Sleep(time.Minute)
	os.Exit(1)
}
