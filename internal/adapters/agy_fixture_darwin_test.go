package adapters_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type agyTestClient struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout *bufio.Reader
	seq    int
}

func makeAGYDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "antigravity-cli"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "config", "agents"), 0700); err != nil {
		t.Fatal(err)
	}
	settings := `{"agentMode":"","allowNonWorkspaceAccess":false,"enableTerminalSandbox":true,"useG1Credits":false,"toolPermission":"request-review","permissions":{"allow":["read_file(/work/proj)"],"deny":["mcp(*)","read_url(*)","execute_url(*)"]}}`
	if err := os.WriteFile(filepath.Join(dir, "antigravity-cli", "settings.json"), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	agent := "---\nname: vela\ndescription: Vela step\nexcludeDefaultComponents: true\ntools:\n  - read_file\n  - write_file\n  - edit_file\n  - run_command\n  - ask_question\n---\nAnswer the request.\n"
	if err := os.WriteFile(filepath.Join(dir, "config", "agents", "vela.md"), []byte(agent), 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func startAGYClient(t *testing.T, binary, mode, geminiDir, fixtureDir, projectDir string, extraArgs ...string) *agyTestClient {
	t.Helper()
	args := extraArgs
	if len(args) == 0 {
		args = []string{"acp", "--stdio", "--sandbox", "--disable-telemetry", "--gemini-dir=" + geminiDir, "--agent", "vela"}
	}
	cmd := exec.Command(binary, args...)
	cmd.Env = append(os.Environ(),
		"VELA_FIXTURE_MODE=agy-"+mode,
		"AGY_CLI_DISABLE_AUTO_UPDATE=1",
		"VELA_FIXTURE_DIR="+fixtureDir,
		"VELA_FIXTURE_PROJECT="+projectDir,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	return &agyTestClient{t: t, cmd: cmd, stdin: stdin, stdout: bufio.NewReaderSize(stdout, 64<<10)}
}

func (c *agyTestClient) send(msg any) {
	c.t.Helper()
	b, err := json.Marshal(msg)
	if err != nil {
		c.t.Fatal(err)
	}
	if _, err := c.stdin.Write(append(b, '\n')); err != nil {
		c.t.Fatal(err)
	}
}

func (c *agyTestClient) call(method string, params any) int {
	c.seq++
	c.send(map[string]any{"jsonrpc": "2.0", "id": c.seq, "method": method, "params": params})
	return c.seq
}

type agyMsg struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *agyTestClient) readMsg() (agyMsg, error) {
	line, err := c.stdout.ReadBytes('\n')
	if err != nil {
		return agyMsg{}, err
	}
	var m agyMsg
	if err := json.Unmarshal(line, &m); err != nil {
		return agyMsg{}, err
	}
	return m, nil
}

func (c *agyTestClient) initAndSession(cwd string, forkFrom string) (string, agyMsg, []agyMsg) {
	c.t.Helper()
	c.call("initialize", map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"elicitation": map[string]any{"form": map[string]any{}}},
	})
	initReply, err := c.readMsg()
	if err != nil || initReply.Error != nil {
		c.t.Fatalf("initialize failed: %v %+v", err, initReply)
	}
	if forkFrom != "" {
		c.call("session/fork", map[string]any{"sessionId": forkFrom, "cwd": cwd, "mcpServers": []any{}})
	} else {
		c.call("session/new", map[string]any{"cwd": cwd, "mcpServers": []any{}})
	}
	sessReply, err := c.readMsg()
	if err != nil {
		c.t.Fatalf("session reply failed: %v", err)
	}
	if sessReply.Error != nil {
		return "", sessReply, nil
	}
	var sr struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(sessReply.Result, &sr); err != nil || sr.SessionID == "" {
		c.t.Fatalf("missing sessionId: %s", sessReply.Result)
	}
	// Read available_commands_update.
	cmdUpd, err := c.readMsg()
	if err != nil {
		c.t.Fatalf("commands update: %v", err)
	}
	return sr.SessionID, sessReply, []agyMsg{cmdUpd}
}

func (c *agyTestClient) setModelAndEffort(sessionID, model, effort string) (agyMsg, agyMsg) {
	c.t.Helper()
	c.call("session/set_config_option", map[string]any{"sessionId": sessionID, "configId": "model", "value": model})
	mReply, err := c.readMsg()
	if err != nil {
		c.t.Fatalf("model reply: %v", err)
	}
	_, err = c.readMsg() // config_option_update
	if err != nil {
		c.t.Fatalf("model update: %v", err)
	}
	c.call("session/set_config_option", map[string]any{"sessionId": sessionID, "configId": "thought_level", "value": effort})
	eReply, err := c.readMsg()
	if err != nil {
		c.t.Fatalf("effort reply: %v", err)
	}
	_, err = c.readMsg() // config_option_update
	if err != nil {
		c.t.Fatalf("effort update: %v", err)
	}
	return mReply, eReply
}

func readPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
			if err == nil && pid > 1 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("pid file %s not written", path)
	return 0
}

func assertProcessGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %d still alive", pid)
}

func killGroupAndWait(t *testing.T, pid int) {
	t.Helper()
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	assertProcessGone(t, pid)
}

func TestAGYFixtureVersionAndUsage(t *testing.T) {
	binary := agentFixture(t)

	for _, tc := range []struct {
		mode string
		want string
	}{
		{"success", "1.6.4"},
		{"version", "1.6.5"},
	} {
		cmd := exec.Command(binary, "--version")
		cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-"+tc.mode)
		out, err := cmd.CombinedOutput()
		if err != nil || strings.TrimSpace(string(out)) != tc.want {
			t.Fatalf("--version (%s) = %q, %v; want %q", tc.mode, out, err, tc.want)
		}
	}

	// usage --json normal & limit & broken
	for _, mode := range []string{"success", "limit", "usage-broken"} {
		cmd := exec.Command(binary, "usage", "--json")
		cmd.Env = append(os.Environ(), "VELA_FIXTURE_MODE=agy-"+mode)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("usage (%s): %v", mode, err)
		}
		if mode == "usage-broken" {
			if json.Valid(out) {
				t.Fatalf("usage-broken returned valid JSON: %s", out)
			}
			continue
		}
		var u struct {
			Command struct {
				Data struct {
					Groups []struct {
						Buckets []struct {
							ID                string  `json:"id"`
							RemainingFraction float64 `json:"remaining_fraction"`
							ResetTime         string  `json:"reset_time"`
						} `json:"buckets"`
					} `json:"groups"`
				} `json:"data"`
			} `json:"command"`
		}
		if err := json.Unmarshal(out, &u); err != nil {
			t.Fatalf("usage (%s) invalid JSON: %v", mode, err)
		}
		b := u.Command.Data.Groups[0].Buckets[1]
		if b.ID != "gemini-5h" || b.ResetTime == "" {
			t.Fatalf("unexpected bucket: %+v", b)
		}
		if mode == "limit" && b.RemainingFraction != 0 {
			t.Fatalf("limit remaining_fraction = %v, want 0", b.RemainingFraction)
		}
		if mode == "success" && b.RemainingFraction == 0 {
			t.Fatalf("success remaining_fraction = 0")
		}
	}
}

func TestAGYFixtureModes(t *testing.T) {
	binary := agentFixture(t)

	runStandard := func(t *testing.T, mode string, forkFrom string, onReq func(c *agyTestClient, m agyMsg)) (agyMsg, []agyMsg, string, string) {
		t.Helper()
		geminiDir := makeAGYDir(t)
		fixtureDir := t.TempDir()
		projectDir := t.TempDir()
		cwd := t.TempDir()

		c := startAGYClient(t, binary, mode, geminiDir, fixtureDir, projectDir)
		sid, sessReply, updates := c.initAndSession(cwd, forkFrom)
		if sessReply.Error != nil {
			_ = c.stdin.Close()
			if err := c.cmd.Wait(); err != nil {
				t.Fatalf("wait after session error: %v", err)
			}
			return sessReply, updates, fixtureDir, projectDir
		}
		mReply, eReply := c.setModelAndEffort(sid, "gemini-4-hydrogen", "low")
		updates = append(updates, mReply, eReply)

		promptID := c.call("session/prompt", map[string]any{
			"sessionId": sid,
			"prompt":    []map[string]any{{"type": "text", "text": "Run task in " + projectDir}},
		})
		var finalReply agyMsg
		for {
			m, err := c.readMsg()
			if err != nil {
				t.Fatalf("mode %s readMsg: %v", mode, err)
			}
			if m.Method == "session/request_permission" || m.Method == "elicitation/create" {
				updates = append(updates, m)
				if onReq != nil {
					onReq(c, m)
				}
				continue
			}
			var numID int
			if len(m.ID) > 0 && json.Unmarshal(m.ID, &numID) == nil && numID == promptID {
				finalReply = m
				break
			}
			updates = append(updates, m)
		}
		_ = c.stdin.Close()
		if err := c.cmd.Wait(); err != nil {
			t.Fatalf("mode %s wait: %v", mode, err)
		}
		return finalReply, updates, fixtureDir, projectDir
	}

	replyAllow := func(c *agyTestClient, m agyMsg) {
		var id string
		_ = json.Unmarshal(m.ID, &id)
		c.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow"}}})
	}
	replyDeny := func(c *agyTestClient, m agyMsg) {
		var id string
		_ = json.Unmarshal(m.ID, &id)
		c.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "deny"}}})
	}

	t.Run("success", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "success", "", nil)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) {
			t.Fatalf("reply = %s", rep.Result)
		}
		joined := fmt.Sprint(upds)
		if !strings.Contains(joined, "VELA_") || !strings.Contains(joined, "usage_update") {
			t.Fatalf("missing chunks/usage: %s", joined)
		}
	})

	t.Run("fork-success", func(t *testing.T) {
		geminiDir := makeAGYDir(t)
		fixtureDir := t.TempDir()
		projectDir := t.TempDir()
		cwd := t.TempDir()

		// First run session/new so the fixture writes its conversation state into geminiDir.
		c1 := startAGYClient(t, binary, "success", geminiDir, fixtureDir, projectDir)
		sid1, sess1, _ := c1.initAndSession(cwd, "")
		if sess1.Error != nil {
			t.Fatalf("session/new error = %+v", sess1.Error)
		}
		c1.setModelAndEffort(sid1, "gemini-4-hydrogen", "low")
		p1 := c1.call("session/prompt", map[string]any{"sessionId": sid1, "prompt": []map[string]any{{"type": "text", "text": "Run task in " + projectDir}}})
		for {
			m, err := c1.readMsg()
			if err != nil {
				t.Fatalf("session/new readMsg: %v", err)
			}
			var numID int
			if len(m.ID) > 0 && json.Unmarshal(m.ID, &numID) == nil && numID == p1 {
				break
			}
		}
		_ = c1.stdin.Close()
		if err := c1.cmd.Wait(); err != nil {
			t.Fatalf("session/new wait: %v", err)
		}

		// Now fork from sid1 in the same geminiDir.
		c2 := startAGYClient(t, binary, "success", geminiDir, fixtureDir, projectDir)
		sid2, sess2, _ := c2.initAndSession(cwd, sid1)
		if sess2.Error != nil || sid2 == "" || sid2 == sid1 {
			t.Fatalf("fork session = %q err = %+v", sid2, sess2.Error)
		}
		c2.setModelAndEffort(sid2, "gemini-4-hydrogen", "low")
		p2 := c2.call("session/prompt", map[string]any{"sessionId": sid2, "prompt": []map[string]any{{"type": "text", "text": "Run task in " + projectDir}}})
		var rep agyMsg
		for {
			m, err := c2.readMsg()
			if err != nil {
				t.Fatalf("fork readMsg: %v", err)
			}
			var numID int
			if len(m.ID) > 0 && json.Unmarshal(m.ID, &numID) == nil && numID == p2 {
				rep = m
				break
			}
		}
		_ = c2.stdin.Close()
		if err := c2.cmd.Wait(); err != nil {
			t.Fatalf("fork wait: %v", err)
		}
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) {
			t.Fatalf("fork reply = %s", rep.Result)
		}
	})

	t.Run("write-allow", func(t *testing.T) {
		rep, _, _, proj := runStandard(t, "write", "", replyAllow)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) {
			t.Fatalf("reply = %s", rep.Result)
		}
		b, err := os.ReadFile(filepath.Join(proj, "written.txt"))
		if err != nil || string(b) != "VELA_WRITTEN" {
			t.Fatalf("written.txt = %q, %v", b, err)
		}
	})

	t.Run("write-deny", func(t *testing.T) {
		rep, upds, _, proj := runStandard(t, "write", "", replyDeny)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) {
			t.Fatalf("reply = %s", rep.Result)
		}
		if _, err := os.Stat(filepath.Join(proj, "written.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("denied write created file: %v", err)
		}
		if !strings.Contains(fmt.Sprint(upds), "user denied permission for write_file") {
			t.Fatalf("missing real denial text")
		}
	})

	t.Run("write-link", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "write-link", "", replyDeny)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) {
			t.Fatalf("reply = %s", rep.Result)
		}
		if !strings.Contains(fmt.Sprint(upds), "../outside/via-tool.txt") {
			t.Fatalf("missing resolved target in title/locations")
		}
	})

	t.Run("command", func(t *testing.T) {
		rep, _, fixDir, _ := runStandard(t, "command", "", replyAllow)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) {
			t.Fatalf("reply = %s", rep.Result)
		}
		pid := readPIDFile(t, filepath.Join(fixDir, "command.pid"))
		assertProcessGone(t, pid)
	})

	t.Run("command-outside", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "command-outside", "", replyDeny)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) || !strings.Contains(fmt.Sprint(upds), `"BypassSandbox":true`) {
			t.Fatalf("command-outside unexpected: %s", rep.Result)
		}
	})

	t.Run("read-outside", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "read-outside", "", replyDeny)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) || !strings.Contains(fmt.Sprint(upds), `"kind":"read"`) {
			t.Fatalf("read-outside unexpected")
		}
	})

	t.Run("rule-denied", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "rule-denied", "", nil)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) || !strings.Contains(fmt.Sprint(upds), "Matches user-configured deny rule") {
			t.Fatalf("rule-denied unexpected")
		}
	})

	t.Run("late", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "late", "", nil)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) || !strings.Contains(fmt.Sprint(upds), "FOREIGN_SESSION") {
			t.Fatalf("late unexpected")
		}
	})

	t.Run("wrong-model", func(t *testing.T) {
		_, upds, _, _ := runStandard(t, "wrong-model", "", nil)
		if !strings.Contains(string(upds[1].Result), `"currentValue":"gemini-4-neon"`) {
			t.Fatalf("wrong-model reply = %s", upds[1].Result)
		}
	})

	t.Run("wrong-effort", func(t *testing.T) {
		_, upds, _, _ := runStandard(t, "wrong-effort", "", nil)
		if !strings.Contains(string(upds[2].Result), `"currentValue":"high"`) {
			t.Fatalf("wrong-effort reply = %s", upds[2].Result)
		}
	})

	t.Run("unknown-command", func(t *testing.T) {
		_, upds, _, _ := runStandard(t, "unknown-command", "", nil)
		if !strings.Contains(string(upds[0].Params), `"name":"deploy"`) {
			t.Fatalf("unknown-command = %s", upds[0].Params)
		}
	})

	t.Run("unknown-tool", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "unknown-tool", "", nil)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) || !strings.Contains(fmt.Sprint(upds), `"name":"search_web"`) {
			t.Fatalf("unknown-tool unexpected")
		}
	})

	t.Run("question", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "question", "", func(c *agyTestClient, m agyMsg) {
			var id string
			_ = json.Unmarshal(m.ID, &id)
			c.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"action": "accept", "content": map[string]string{"q1": "2"}}})
		})
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) || !strings.Contains(fmt.Sprint(upds), "Answer: Green") {
			t.Fatalf("question did not echo answer")
		}
	})

	t.Run("question-odd", func(t *testing.T) {
		rep, upds, _, _ := runStandard(t, "question-odd", "", func(c *agyTestClient, m agyMsg) {
			var id string
			_ = json.Unmarshal(m.ID, &id)
			c.send(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"action": "decline"}})
		})
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) || !strings.Contains(fmt.Sprint(upds), `"type":"object"`) {
			t.Fatalf("question-odd unexpected")
		}
	})

	t.Run("no-login", func(t *testing.T) {
		rep, _, _, _ := runStandard(t, "no-login", "", nil)
		if rep.Error == nil || rep.Error.Code != -32000 || rep.Error.Message != "Authentication required" {
			t.Fatalf("no-login = %+v", rep.Error)
		}
	})

	t.Run("no-session", func(t *testing.T) {
		rep, _, _, _ := runStandard(t, "no-session", "00000000-0000-4000-8000-000000000001", nil)
		if rep.Error == nil || rep.Error.Code != -32002 {
			t.Fatalf("no-session = %+v", rep.Error)
		}
	})

	t.Run("prompt-error", func(t *testing.T) {
		rep, _, _, _ := runStandard(t, "prompt-error", "", nil)
		if rep.Error == nil || !strings.Contains(rep.Error.Message, "fixture-secret") {
			t.Fatalf("prompt-error = %+v", rep.Error)
		}
	})

	t.Run("no-answer", func(t *testing.T) {
		rep, _, _, _ := runStandard(t, "no-answer", "", nil)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) {
			t.Fatalf("no-answer = %s", rep.Result)
		}
	})

	t.Run("running-tool", func(t *testing.T) {
		rep, _, _, _ := runStandard(t, "running-tool", "", nil)
		if !strings.Contains(string(rep.Result), `"stopReason":"end_turn"`) {
			t.Fatalf("running-tool = %s", rep.Result)
		}
	})

	t.Run("hang", func(t *testing.T) {
		geminiDir, fixDir, projDir, cwd := makeAGYDir(t), t.TempDir(), t.TempDir(), t.TempDir()
		c := startAGYClient(t, binary, "hang", geminiDir, fixDir, projDir)
		sid, _, _ := c.initAndSession(cwd, "")
		c.setModelAndEffort(sid, "gemini-4-hydrogen", "low")
		promptID := c.call("session/prompt", map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": "sleep"}}})
		childPID := readPIDFile(t, filepath.Join(fixDir, "child.pid"))
		_ = readPIDFile(t, filepath.Join(fixDir, "ready"))
		c.send(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sid}})
		var final agyMsg
		for {
			m, err := c.readMsg()
			if err != nil {
				t.Fatalf("hang read: %v", err)
			}
			var id int
			if len(m.ID) > 0 && json.Unmarshal(m.ID, &id) == nil && id == promptID {
				final = m
				break
			}
		}
		if !strings.Contains(string(final.Result), `"stopReason":"cancelled"`) {
			t.Fatalf("hang reply = %s", final.Result)
		}
		startClose := time.Now()
		_ = c.stdin.Close()
		if err := c.cmd.Wait(); err != nil {
			t.Fatalf("hang wait: %v", err)
		}
		if time.Since(startClose) < 700*time.Millisecond {
			t.Fatalf("hang exited too fast after EOF: %v", time.Since(startClose))
		}
		assertProcessGone(t, childPID)
	})

	t.Run("hang-deaf", func(t *testing.T) {
		geminiDir, fixDir, projDir, cwd := makeAGYDir(t), t.TempDir(), t.TempDir(), t.TempDir()
		c := startAGYClient(t, binary, "hang-deaf", geminiDir, fixDir, projDir)
		sid, _, _ := c.initAndSession(cwd, "")
		c.setModelAndEffort(sid, "gemini-4-hydrogen", "low")
		c.call("session/prompt", map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": "sleep"}}})
		childPID := readPIDFile(t, filepath.Join(fixDir, "child.pid"))
		defer killGroupAndWait(t, childPID)
		_ = readPIDFile(t, filepath.Join(fixDir, "ready"))
		c.send(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sid}})
		_ = c.stdin.Close()
		_ = c.cmd.Process.Signal(syscall.SIGTERM)
		time.Sleep(150 * time.Millisecond)
		if err := syscall.Kill(c.cmd.Process.Pid, 0); err != nil {
			t.Fatalf("hang-deaf exited on SIGTERM: %v", err)
		}
		_ = c.cmd.Process.Kill()
		_ = c.cmd.Wait()
		if err := syscall.Kill(childPID, 0); err != nil {
			t.Fatalf("expected leftover child %d alive: %v", childPID, err)
		}
	})

	t.Run("crash", func(t *testing.T) {
		geminiDir, fixDir, projDir, cwd := makeAGYDir(t), t.TempDir(), t.TempDir(), t.TempDir()
		c := startAGYClient(t, binary, "crash", geminiDir, fixDir, projDir)
		sid, _, _ := c.initAndSession(cwd, "")
		c.setModelAndEffort(sid, "gemini-4-hydrogen", "low")
		c.call("session/prompt", map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": "crash"}}})
		childPID := readPIDFile(t, filepath.Join(fixDir, "child.pid"))
		defer killGroupAndWait(t, childPID)
		_ = c.stdin.Close()
		err := c.cmd.Wait()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("crash exit = %v, want exit 1", err)
		}
		if err := syscall.Kill(childPID, 0); err != nil {
			t.Fatalf("expected crash leftover child %d alive: %v", childPID, err)
		}
	})

	t.Run("oversize", func(t *testing.T) {
		geminiDir, fixDir, projDir, cwd := makeAGYDir(t), t.TempDir(), t.TempDir(), t.TempDir()
		c := startAGYClient(t, binary, "oversize", geminiDir, fixDir, projDir)
		sid, _, _ := c.initAndSession(cwd, "")
		c.setModelAndEffort(sid, "gemini-4-hydrogen", "low")
		c.call("session/prompt", map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": "big"}}})
		_ = c.stdin.Close()
		all, err := io.ReadAll(c.stdout)
		if err != nil {
			t.Fatalf("oversize read: %v", err)
		}
		if len(all) <= 8<<20 || strings.Contains(string(all), "\n") {
			t.Fatalf("oversize len=%d hasNewline=%v", len(all), strings.Contains(string(all), "\n"))
		}
		if err := c.cmd.Wait(); err != nil {
			t.Fatalf("oversize wait: %v", err)
		}
	})
}

func TestAGYFixtureRejectsWrongClients(t *testing.T) {
	binary := agentFixture(t)

	expectExit2 := func(t *testing.T, cmd *exec.Cmd) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) || exitErr.ExitCode() != 2 {
				t.Fatalf("exit = %v, want exit code 2", err)
			}
		case <-ctx.Done():
			_ = cmd.Process.Kill()
			t.Fatal("timed out waiting for exit 2")
		}
	}

	t.Run("missing-flag", func(t *testing.T) {
		geminiDir := makeAGYDir(t)
		c := startAGYClient(t, binary, "success", geminiDir, t.TempDir(), t.TempDir(),
			"acp", "--stdio", "--disable-telemetry", "--gemini-dir="+geminiDir, "--agent", "vela")
		_ = c.stdin.Close()
		expectExit2(t, c.cmd)
	})

	t.Run("no-elicitation", func(t *testing.T) {
		c := startAGYClient(t, binary, "success", makeAGYDir(t), t.TempDir(), t.TempDir())
		c.call("initialize", map[string]any{"protocolVersion": 1, "clientCapabilities": map[string]any{}})
		_ = c.stdin.Close()
		expectExit2(t, c.cmd)
	})

	t.Run("prompt-before-effort", func(t *testing.T) {
		c := startAGYClient(t, binary, "success", makeAGYDir(t), t.TempDir(), t.TempDir())
		sid, _, _ := c.initAndSession(t.TempDir(), "")
		c.call("session/set_config_option", map[string]any{"sessionId": sid, "configId": "model", "value": "gemini-4-hydrogen"})
		_, _ = c.readMsg()
		_, _ = c.readMsg()
		c.call("session/prompt", map[string]any{"sessionId": sid, "prompt": []map[string]any{{"type": "text", "text": "early"}}})
		_ = c.stdin.Close()
		expectExit2(t, c.cmd)
	})

	t.Run("cwd-not-empty", func(t *testing.T) {
		nonEmpty := t.TempDir()
		if err := os.WriteFile(filepath.Join(nonEmpty, "file.txt"), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		c := startAGYClient(t, binary, "success", makeAGYDir(t), t.TempDir(), t.TempDir())
		c.call("initialize", map[string]any{
			"protocolVersion":    1,
			"clientCapabilities": map[string]any{"elicitation": map[string]any{"form": map[string]any{}}},
		})
		_, _ = c.readMsg()
		c.call("session/new", map[string]any{"cwd": nonEmpty, "mcpServers": []any{}})
		_ = c.stdin.Close()
		expectExit2(t, c.cmd)
	})
}
