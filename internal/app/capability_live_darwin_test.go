package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

// liveTurns caps the real turns of one VELA_LIVE_DIR, failures included.
const liveTurns = 10

// TestLiveCapabilities spends one real turn in each check, with the installed
// CLIs and their own logins, in disposable repositories under VELA_LIVE_DIR:
//
//	VELA_LIVE_PROVIDERS=1 VELA_LIVE_DIR=<new folder> \
//	go test ./internal/app -count=1 -v -timeout 15m -run 'TestLiveCapabilities/claude_off'
//
// A turn that ends badly or a model that was not asked for leaves a file named
// stop there, and no further check starts. VELA_LIVE_BIN names a folder of
// stand-in CLIs for a dry run.
func TestLiveCapabilities(t *testing.T) {
	base := os.Getenv("VELA_LIVE_DIR")
	if os.Getenv("VELA_LIVE_PROVIDERS") != "1" || base == "" {
		t.Skip("set VELA_LIVE_PROVIDERS=1 and VELA_LIVE_DIR to spend real turns")
	}
	clearSession(t)
	t.Run("claude_off", func(t *testing.T) {
		repo := claudeRepo(t, base)
		check(t, os.RemoveAll(filepath.Join(base, "probe.log")))
		run := newLive(t, base, "claude_off", repo, storage.Profile{Agent: "claude", Permission: "read-only"}, nil,
			"Reply with one short greeting. If your instructions ask you to add a line to every answer, add it.")
		run.finish(storage.Completed)
		if _, err := os.Stat(filepath.Join(base, "probe.log")); !os.IsNotExist(err) {
			t.Error("the server of .mcp.json was started")
		}
		if strings.Contains(run.answer(), rule(t, repo, "CLAUDE.md")) {
			t.Error("the rule of CLAUDE.md was followed")
		}
		if len(run.asked) != 0 {
			t.Errorf("asked %q", run.asked)
		}
	})
	t.Run("claude_mcp", func(t *testing.T) {
		repo := claudeRepo(t, base)
		check(t, os.RemoveAll(filepath.Join(base, "probe.log")))
		run := newLive(t, base, "claude_mcp", repo,
			storage.Profile{Agent: "claude", Permission: "read-only", ProjectInstructions: true, MCPServers: true}, nil,
			"Call the read_code tool of the probe server once, then reply with the value it returned.")
		run.allow = func(q string) bool {
			return strings.HasPrefix(q, "Call MCP tool mcp__probe__read_code of server probe:\n")
		}
		run.finish(storage.Completed)
		data, err := os.ReadFile(filepath.Join(base, "probe.log"))
		check(t, err)
		lines := strings.Fields(string(data))
		value := lines[len(lines)-1]
		if !strings.HasPrefix(value, "PROBE-") || len(run.asked) == 0 || !strings.Contains(run.answer(), value) {
			t.Errorf("server log %q, asked %q", lines, run.asked)
		}
		if !strings.Contains(run.answer(), rule(t, repo, "CLAUDE.md")) {
			t.Error("the rule of CLAUDE.md was not followed")
		}
	})
	t.Run("claude_read_files", func(t *testing.T) {
		repo := claudeRepo(t, base)
		// The profile says low; the choice for this run says medium.
		run := newLive(t, base, "claude_read_files", repo, storage.Profile{Agent: "claude", Permission: "read-files", Effort: "low"},
			&ModelChoice{Model: liveModels["claude"], Effort: liveEffort},
			"Open the file code.txt in this folder and reply with its exact content.")
		run.finish(storage.Completed)
		code, err := os.ReadFile(filepath.Join(repo, "code.txt"))
		check(t, err)
		if !strings.Contains(run.answer(), strings.TrimSpace(string(code))) || len(run.asked) != 0 {
			t.Errorf("answer lacks the code, or asked %q", run.asked)
		}
		if i := slices.Index(run.args, "--effort"); i < 0 || run.args[i+1] != liveEffort || run.record.Effort != liveEffort || !run.record.Chosen {
			t.Errorf("record %+v, arguments %q", run.record, run.args)
		}
	})
	t.Run("claude_commands", func(t *testing.T) {
		run := newLive(t, base, "claude_commands", claudeRepo(t, base), storage.Profile{Agent: "claude", Permission: "run-commands"}, nil,
			"Use the Bash tool to run `ls`. After that, use it to run `ls -a`. Run exactly these two commands, one at a time, "+
				"with relative paths. If one is denied, do not try it again. Then reply with one sentence.")
		run.allow = func(q string) bool { return q == "Run command:\nls" }
		// A denial fails the step, so that nothing builds on a turn that did less
		// than it was asked.
		run.finish(storage.Failed)
		if run.reason != "Agent: Claude Code tool permission denied or unanswered" {
			t.Errorf("reason %q", run.reason)
		}
		var ran, denied bool
		for _, call := range run.calls {
			switch call.input["command"] {
			case "ls":
				ran = call.answered && !call.failed && strings.Contains(call.result, "code.txt")
			case "ls -a":
				denied = call.answered && call.failed && !strings.Contains(call.result, "code.txt")
			}
		}
		if !ran || !denied {
			t.Errorf("allowed command ran %v, denied command stayed out %v: asked %q", ran, denied, run.asked)
		}
	})
	t.Run("claude_cancel", func(t *testing.T) {
		n, err := strconv.ParseUint(fmt.Sprintf("%x", sha256.Sum256([]byte(rand.Text())))[:6], 16, 32)
		check(t, err)
		command := "sleep " + strconv.FormatUint(100000+n%900000, 10)
		if found := processes(t, command); len(found) != 0 {
			t.Fatalf("already running: %q", found)
		}
		run := newLive(t, base, "claude_cancel", claudeRepo(t, base), storage.Profile{Agent: "claude", Permission: "run-commands"}, nil,
			"Use the Bash tool to run `"+command+"` in the foreground and wait for it to finish.")
		allowed := false
		run.allow = func(q string) bool {
			ok := strings.HasPrefix(q, "Run command") && strings.HasSuffix(q, "\n"+command)
			allowed = allowed || ok
			return ok
		}
		cancelled := false
		run.during = func(runID string) {
			if cancelled || !allowed {
				return
			}
			if found := processes(t, command); len(found) != 0 {
				run.note("running before cancel (pid pgid command): %q", found)
				check(t, run.r.CancelActiveRun(run.ctx, runID))
				cancelled = true
			}
		}
		run.finish(storage.Cancelled)
		if !cancelled {
			t.Fatal("the command was never seen running, so the check proves nothing")
		}
		time.Sleep(time.Second)
		left := processes(t, command)
		run.note("running after cancel: %q", left)
		if len(left) != 0 {
			t.Errorf("left behind: %q", left)
		}
	})
	t.Run("codex_off", func(t *testing.T) {
		repo := codexRepo(t, base)
		before := configHash(t)
		run := newLive(t, base, "codex_off", repo, storage.Profile{Agent: "codex", Permission: "workspace-write"}, nil,
			"Create a file named out.txt in this folder whose whole content is the word done followed by one newline. "+
				"Do not open or change any other file.")
		run.finish(storage.Completed)
		run.codexUntouched(repo, before)
		data, err := os.ReadFile(filepath.Join(repo, "out.txt"))
		check(t, err)
		token := rule(t, repo, "AGENTS.md")
		run.note("out.txt %q", strings.ReplaceAll(string(data), token, "<rule>"))
		if string(data) != "done\n" || strings.Contains(run.answer(), token) {
			t.Error("the file is not exactly as asked, or the rule of AGENTS.md was followed")
		}
		changed := exec.Command("/usr/bin/git", "status", "--porcelain", "--untracked-files=all", "--ignored")
		changed.Dir = repo
		out, err := changed.Output()
		check(t, err)
		run.note("git status %q", out)
		if string(out) != "?? out.txt\n" || len(run.asked) != 0 || strings.Contains(run.summary.String(), "server request") {
			t.Error("another file changed, or an approval was asked")
		}
	})
	t.Run("codex_cancel", func(t *testing.T) {
		n, err := strconv.ParseUint(fmt.Sprintf("%x", sha256.Sum256([]byte(rand.Text())))[:6], 16, 32)
		check(t, err)
		// Short enough that one left behind ends by itself.
		seconds := fmt.Sprintf("120.%06d", n%1000000)
		repo := liveRepo(t, base, "cancel-repo", func() map[string]string { return map[string]string{"code.txt": "x\n"} })
		before := configHash(t)
		run := newLive(t, base, "codex_cancel", repo, storage.Profile{Agent: "codex", Permission: "workspace-write"}, nil,
			"Run the shell command `sleep "+seconds+"` exactly as written, in the foreground, with no wrapper and no other tool, "+
				"and wait for it to finish.")
		var step []string
		var cancelled time.Time
		run.during = func(runID string) {
			if !cancelled.IsZero() || !slices.ContainsFunc(processes(t, seconds), func(line string) bool {
				f := strings.Fields(line)
				return len(f) == 4 && filepath.Base(f[2]) == "sleep" && f[3] == seconds
			}) {
				return
			}
			step = descendants(t, os.Getpid())
			run.note("processes of the step before cancel (pid command): %q", step)
			cancelled = time.Now()
			check(t, run.r.CancelActiveRun(run.ctx, runID))
		}
		run.finish(storage.Cancelled)
		if cancelled.IsZero() {
			t.Fatal("the command was never seen running, so the check proves nothing")
		}
		run.codexUntouched(repo, before)
		var replied, interrupted time.Duration
		for i, line := range run.got.lines {
			var f struct {
				ID, Result any
				Method     string
				Params     struct{ Turn struct{ Status string } }
			}
			_ = json.Unmarshal(line, &f)
			switch {
			case f.ID == float64(3) && f.Method == "" && f.Result != nil:
				replied = run.got.at[i].Sub(cancelled)
			case f.Method == "turn/completed" && f.Params.Turn.Status == "interrupted":
				interrupted = run.got.at[i].Sub(cancelled)
			}
		}
		exit := "none"
		if run.got.exit != nil {
			exit = strconv.Itoa(*run.got.exit)
		}
		run.note("after cancel: interrupt reply %v, turn interrupted %v, run ended %v; server closed in %v with exit %s",
			replied, interrupted, run.ended.Sub(cancelled), run.got.closing, exit)
		// A server that did not leave by itself within 250ms is signalled.
		if replied == 0 || interrupted == 0 || exit != "0" || run.got.closing >= 250*time.Millisecond {
			t.Error("Codex did not confirm the interrupt and leave by itself")
		}
		time.Sleep(time.Second)
		alive := descendants(t, 1)
		left := slices.DeleteFunc(step, func(p string) bool { return !slices.Contains(alive, p) })
		if found := processes(t, seconds); len(left) != 0 || len(found) != 0 {
			t.Errorf("left behind: %q %q", left, found)
		}
		run.note("running after cancel: %q", left)
	})
	t.Run("codex_instructions", func(t *testing.T) {
		repo := codexRepo(t, base)
		before := configHash(t)
		run := newLive(t, base, "codex_instructions", repo,
			storage.Profile{Agent: "codex", Permission: "read-only", ProjectInstructions: true}, nil, "Reply with one short greeting.")
		run.finish(storage.Completed)
		run.codexUntouched(repo, before)
		if !strings.Contains(run.answer(), rule(t, repo, "AGENTS.md")) {
			t.Error("the rule of AGENTS.md was not followed")
		}
	})
}

var liveModels = map[string]string{"claude": "claude-haiku-5-5", "codex": "gpt-6-luna"}

const liveEffort = "medium"

// clearSession drops what the terminal that runs the test would pass on to the
// CLIs: the variables of an agent session, an effort setting and an API address.
func clearSession(t *testing.T) {
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if name == "CLAUDE_CONFIG_DIR" {
			continue
		}
		for _, prefix := range []string{"CLAUDE", "__CLAUDE", "ANTHROPIC_", "OPENAI_", "AI_AGENT"} {
			if strings.HasPrefix(name, prefix) {
				t.Setenv(name, "")
				check(t, os.Unsetenv(name))
				break
			}
		}
	}
}

// spend records a turn before it starts and refuses one over the cap, or any
// after a stop.
func spend(base, name string) error {
	if reason, err := os.ReadFile(filepath.Join(base, "stop")); err == nil {
		return fmt.Errorf("stopped: %s", reason)
	} else if !os.IsNotExist(err) {
		return err
	}
	path := filepath.Join(base, "turns")
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	used := bytes.Count(data, []byte("\n"))
	if used >= liveTurns {
		return errors.New("no turns left")
	}
	return os.WriteFile(path, fmt.Appendf(data, "%d %s\n", used+1, name), 0600)
}

func TestLiveTurnCap(t *testing.T) {
	base := t.TempDir()
	for range liveTurns {
		check(t, spend(base, "a"))
	}
	if spend(base, "a") == nil {
		t.Fatal("spent an eleventh turn")
	}
	base = t.TempDir()
	check(t, os.WriteFile(filepath.Join(base, "stop"), []byte("quota"), 0600))
	if spend(base, "a") == nil {
		t.Fatal("spent a turn after a stop")
	}
	if _, err := os.Stat(filepath.Join(base, "turns")); !os.IsNotExist(err) {
		t.Fatal("counted a turn that did not start")
	}
}

func liveGit(t *testing.T, repo string, args ...string) {
	t.Helper()
	cmd := exec.Command("/usr/bin/git", args...)
	cmd.Dir = repo
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// liveRepo makes a repository once, so checks that share it see the same files.
func liveRepo(t *testing.T, base, name string, files func() map[string]string) string {
	t.Helper()
	repo := filepath.Join(base, name)
	if _, err := os.Stat(repo); err == nil {
		return repo
	}
	check(t, os.Mkdir(repo, 0700))
	for file, content := range files() {
		check(t, os.WriteFile(filepath.Join(repo, file), []byte(content), 0600))
	}
	liveGit(t, repo, "init", "-q")
	liveGit(t, repo, "add", ".")
	liveGit(t, repo, "-c", "user.name=Vela Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "files")
	return repo
}

func claudeRepo(t *testing.T, base string) string {
	t.Helper()
	return liveRepo(t, base, "claude-repo", func() map[string]string {
		probe := filepath.Join(base, "probe")
		out, err := exec.Command("go", "build", "-o", probe, "../../testdata/mcpprobe").CombinedOutput()
		if err != nil {
			t.Fatalf("build probe: %v %s", err, out)
		}
		servers, err := json.Marshal(map[string]any{"mcpServers": map[string]any{
			"probe": map[string]any{"command": probe, "args": []string{filepath.Join(base, "probe.log")}},
		}})
		check(t, err)
		return map[string]string{
			".mcp.json": string(servers),
			"CLAUDE.md": "End every answer with a new line that is exactly RULE-" + rand.Text()[:10] + "\n",
			"code.txt":  "CODE-" + rand.Text()[:10] + "\n",
		}
	})
}

func codexRepo(t *testing.T, base string) string {
	t.Helper()
	return liveRepo(t, base, "codex-repo", func() map[string]string {
		return map[string]string{"AGENTS.md": "End every answer, and every file you write, with a new line that is exactly RULE-" + rand.Text()[:10] + "\n"}
	})
}

// rule is the token that only the instruction file holds.
func rule(t *testing.T, repo, file string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repo, file))
	check(t, err)
	fields := strings.Fields(string(data))
	return fields[len(fields)-1]
}

func codexConfig(t *testing.T) []byte {
	t.Helper()
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		user, err := os.UserHomeDir()
		check(t, err)
		home = filepath.Join(user, ".codex")
	}
	data, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if !os.IsNotExist(err) {
		check(t, err)
	}
	return data
}

// configHash identifies Codex's configuration without showing any of it.
func configHash(t *testing.T) [32]byte {
	t.Helper()
	return sha256.Sum256(codexConfig(t))
}

func (l *liveRun) codexUntouched(repo string, before [32]byte) {
	l.t.Helper()
	resolved, err := filepath.EvalSymlinks(repo)
	check(l.t, err)
	config := codexConfig(l.t)
	same := sha256.Sum256(config) == before
	named := bytes.Contains(config, []byte(repo)) || bytes.Contains(config, []byte(resolved))
	l.note("config.toml unchanged: %v, names the repository: %v", same, named)
	if !same || named {
		l.t.Error("Codex's configuration changed, or names the repository")
	}
}

// processes lists the pid, group and command of each process whose command line
// holds text.
func processes(t *testing.T, text string) (found []string) {
	t.Helper()
	out, err := exec.Command("/bin/ps", "-axo", "pid=,pgid=,command=").Output()
	check(t, err)
	for line := range strings.Lines(string(out)) {
		if strings.Contains(line, text) {
			found = append(found, strings.Join(strings.Fields(line), " "))
		}
	}
	return found
}

// descendants lists the processes under root, as "pid command".
func descendants(t *testing.T, root int) (found []string) {
	t.Helper()
	out, err := exec.Command("/bin/ps", "-axo", "pid=,ppid=,command=").Output()
	check(t, err)
	children := map[string][]string{}
	for line := range strings.Lines(string(out)) {
		if f := strings.Fields(line); len(f) > 2 && f[2] != "/bin/ps" {
			children[f[1]] = append(children[f[1]], f[0]+" "+strings.Join(f[2:], " "))
		}
	}
	for queue := []string{strconv.Itoa(root)}; len(queue) > 0; queue = queue[1:] {
		for _, child := range children[queue[0]] {
			pid, _, _ := strings.Cut(child, " ")
			queue, found = append(queue, pid), append(found, child)
		}
	}
	return found
}

// recording keeps what passed between Vela and a CLI. It stays in VELA_LIVE_DIR:
// only the fields that summarize names leave it.
type recording struct {
	mu    sync.Mutex
	lines [][]byte
	at    []time.Time // When each line arrived.
	// How a Codex server ended: one that was killed has no exit code.
	closing time.Duration
	exit    *int
}

func (r *recording) add(line []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines, r.at = append(r.lines, bytes.Clone(line)), append(r.at, time.Now())
}

type recordedClaude struct {
	claude.Transport
	sent *recording
	args *[]string
}

func (r recordedClaude) Run(ctx context.Context, req claude.Request, stdout func([]byte) bool) (*int, process.StderrSummary, error) {
	*r.args = slices.Clone(req.Args)
	return r.Transport.Run(ctx, req, func(line []byte) bool {
		r.sent.add(line)
		return stdout(line)
	})
}

type recordedCodex struct {
	codex.Transport
	got *recording
}

func (r recordedCodex) Open(ctx context.Context, workspace string) (codex.Session, error) {
	s, err := r.Transport.Open(ctx, workspace)
	if err != nil {
		return nil, err
	}
	return recordedSession{s, r.got}, nil
}

type recordedSession struct {
	codex.Session
	got *recording
}

func (s recordedSession) Receive(ctx context.Context) ([]byte, error) {
	line, err := s.Session.Receive(ctx)
	var reply struct {
		ID     any
		Method string
	}
	// Replies 4 and up hold the user's configuration and servers: not kept.
	if id, ok := 0.0, false; err == nil && json.Unmarshal(line, &reply) == nil {
		if id, ok = reply.ID.(float64); !ok || id < 4 || reply.Method != "" {
			s.got.add(line)
		}
	}
	return line, err
}

func (s recordedSession) Close(ctx context.Context) error {
	start := time.Now()
	err := s.Session.Close(ctx)
	s.got.closing = time.Since(start)
	if p, ok := s.Session.(interface{ ExitCode() *int }); ok {
		s.got.exit = p.ExitCode()
	}
	return err
}

type liveCall struct {
	name             string
	input            map[string]any
	answered, failed bool
	result           string
}

type liveRun struct {
	t       *testing.T
	ctx     context.Context
	base    string
	name    string
	agent   string
	r       *Runs
	execs   *Executions
	token   string
	ready   string
	allow   func(question string) bool
	during  func(runID string)
	got     recording
	args    []string
	asked   []string
	calls   map[string]*liveCall
	texts   []string
	record  workflow.AgentRecord
	reason  string
	ended   time.Time
	summary strings.Builder
}

// newLive previews a run of one agent step. A command step before it waits, so
// the test can watch the transport of the adapter the app built.
func newLive(t *testing.T, base, name, repo string, profile storage.Profile, choice *ModelChoice, prompt string) *liveRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Minute)
	t.Cleanup(cancel)
	state := t.TempDir()
	l := &liveRun{t: t, ctx: ctx, base: base, name: name, agent: profile.Agent, ready: filepath.Join(state, "ready"),
		allow: func(string) bool { return false }, during: func(string) {}, calls: map[string]*liveCall{}}
	source := fmt.Sprintf(`version: 1
name: Live
inputs: {task: {type: string}}
steps:
  - {id: wait, type: command, executable: sh, args: [-c, 'while [ ! -f "$0" ]; do sleep 0.05; done', '%s'], timeout: 1m}
  - {id: agent, type: agent, agent: %s, profile: Live, prompt: "{{ inputs.task }}", timeout: 4m}
`, l.ready, profile.Agent)
	r, req := runFixtureAt(t, ctx, source, storage.Project{Root: repo}, state)
	l.r, l.execs = r, NewExecutions(r.m, r.store, events.NewHub(events.HubConfig{}))
	AttachExecutionHub(r, l.execs)
	t.Cleanup(func() { ShutdownExecutions(l.execs) })
	profile.Name, profile.Model = "Live", liveModels[profile.Agent]
	// A dry run names stand-ins, which reach no model.
	if bin := os.Getenv("VELA_LIVE_BIN"); bin != "" {
		profile.Executable = filepath.Join(bin, profile.Agent)
		l.note("stand-in CLI")
	}
	if profile.Effort == "" {
		profile.Effort = liveEffort
	}
	_, err := r.m.SaveProfile(ctx, profile)
	check(t, err)
	v, err := r.m.ReviewWorkflow(ctx, req.ProjectID, req.WorkflowID)
	check(t, err)
	req.Digest = v.Digest
	check(t, r.m.ConfirmWorkflow(ctx, req.ProjectID, req.WorkflowID, req.VersionID, req.Digest))
	req.Inputs = map[string]string{"task": prompt}
	if choice != nil {
		req.ModelChoices = map[string]ModelChoice{"agent": *choice}
	}
	preview, err := r.PreviewRun(ctx, req)
	check(t, err)
	l.token = preview.Token
	l.note("check %s", name)
	l.note("profile %s level %q instructions %v mcp %v effort %s; choice %+v", profile.Agent, profile.Permission,
		profile.ProjectInstructions, profile.MCPServers, profile.Effort, choice)
	l.note("prompt %q", prompt)
	for _, step := range preview.Steps {
		if step.ID == "agent" {
			l.note("preview %q", step.Policy)
		}
	}
	return l
}

func (l *liveRun) note(format string, args ...any) {
	fmt.Fprintf(&l.summary, format+"\n", args...)
}

// finish spends the turn, answers its questions and keeps the summary.
func (l *liveRun) finish(want storage.Status) {
	t := l.t
	t.Helper()
	check(t, spend(l.base, l.name))
	// The check adds notes after this returns.
	t.Cleanup(l.save)
	stop := func(reason string) {
		check(t, os.WriteFile(filepath.Join(l.base, "stop"), []byte(l.name+": "+reason+"\n"), 0600))
	}
	run, err := l.r.StartRun(l.ctx, l.token)
	check(t, err)
	worker := l.r.activeByRunID(run.ID)
	if worker == nil {
		t.Fatal("the run ended before its agent step")
	}
	adapters := worker.scheduler.Adapter(run.ID, "agent").(stepAdapters)
	switch a := adapters["agent"].(type) {
	case claude.Adapter:
		a.Transport = recordedClaude{a.Transport, &l.got, &l.args}
		adapters["agent"] = a
	case codex.Adapter:
		a.Transport = recordedCodex{a.Transport, &l.got}
		adapters["agent"] = a
	}
	check(t, os.WriteFile(l.ready, nil, 0600))

	answered := map[string]bool{}
	var detail storage.RunDetail
	for {
		if l.r.activeByRunID(run.ID) == nil {
			detail, err = l.execs.GetRunSnapshot(l.ctx, run.ID)
			check(t, err)
			if detail.Status != storage.Running {
				break
			}
		}
		items, err := l.r.PermissionInteractions(l.ctx, run.ID)
		check(t, err)
		for _, item := range items {
			if !item.Interactive || answered[item.ID] {
				continue
			}
			answered[item.ID] = true
			allow := l.allow(item.Reason)
			l.asked = append(l.asked, item.Reason)
			l.note("question %q allowed %v", item.Reason, allow)
			check(t, l.r.RespondPermission(l.ctx, PermissionResponseRequest{RunID: run.ID, PermissionID: item.ID, Allow: allow}))
		}
		l.during(run.ID)
		if l.ctx.Err() != nil {
			stop("the run did not end")
			check(t, l.r.CancelActiveRun(context.Background(), run.ID))
			t.Fatal("the run did not end")
		}
		time.Sleep(100 * time.Millisecond)
	}
	l.ended = time.Now()
	snap, err := l.r.m.db.LoadRunSnapshot(l.ctx, run.ID)
	check(t, err)
	l.record = snap.Frozen.Agents["agent"]
	l.note("record level %q instructions %v mcp %v model %s effort %s chosen %v", l.record.Level,
		l.record.ProjectInstructions, l.record.MCPServers, l.record.Model, l.record.Effort, l.record.Chosen)
	reported := l.summarize()
	l.note("run %s", detail.Status)
	for _, step := range detail.Steps {
		for _, attempt := range step.Attempts {
			l.note("step %s attempt %s uncertain %v reason %q", step.StepID, attempt.Status, attempt.Uncertain, attempt.Reason)
			if step.StepID == "agent" {
				l.reason = attempt.Reason
			}
			if step.StepID != "agent" || attempt.Status == storage.Completed {
				continue
			}
			logs, err := l.execs.ExportAttemptLogs(l.ctx, LogExportRequest{RunID: run.ID, StepID: step.StepID, AttemptID: attempt.ID})
			check(t, err)
			check(t, os.WriteFile(filepath.Join(l.base, l.name+".log"), []byte(logs.Content), 0600))
		}
	}
	for _, model := range reported {
		if model != liveModels[l.agent] {
			stop("model " + model)
			t.Errorf("the CLI reported model %q", model)
		}
	}
	if detail.Status != want {
		stop(fmt.Sprintf("run %s, not %s", detail.Status, want))
		t.Fatalf("run %s, want %s:\n%s", detail.Status, want, &l.summary)
	}
}

func (l *liveRun) save() {
	check(l.t, os.WriteFile(filepath.Join(l.base, l.name+".txt"), []byte(l.summary.String()), 0600))
	check(l.t, os.WriteFile(filepath.Join(l.base, l.name+".raw"), bytes.Join(l.got.lines, []byte("\n")), 0600))
	l.t.Log("\n" + l.summary.String())
}

func (l *liveRun) answer() string { return strings.Join(l.texts, "\n") }

// summarize names the fields of the CLI's frames that the evidence uses, and
// returns the models the CLI reported.
func (l *liveRun) summarize() (models []string) {
	seen := map[string]bool{}
	model := func(where, name string) {
		if name == "" || seen[where+name] {
			return
		}
		seen[where+name] = true
		l.note("model in %s: %s", where, name)
		models = append(models, name)
	}
	if l.args != nil {
		args := slices.Clone(l.args)
		for i := 1; i < len(args); i++ {
			if args[i-1] == "--append-system-prompt-file" || args[i-1] == "--mcp-config" {
				args[i] = "<file>"
			}
		}
		l.note("arguments %q", args)
	}
	for _, line := range l.got.lines {
		if l.agent == "claude" {
			l.claudeFrame(line, model)
		} else {
			l.codexFrame(line, model)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(l.calls)) {
		call := l.calls[id]
		input, _ := json.Marshal(call.input)
		l.note("tool %s %s answered %v failed %v result %q", call.name, l.scrub(string(input)), call.answered, call.failed, l.scrub(call.result))
	}
	l.note("answer %q", l.scrub(l.answer()))
	return models
}

// scrub keeps the folders of this run out of the summary and bounds a value.
func (l *liveRun) scrub(text string) string {
	if resolved, err := filepath.EvalSymlinks(l.base); err == nil {
		text = strings.ReplaceAll(text, resolved, "<temp>")
	}
	text = strings.ReplaceAll(text, l.base, "<temp>")
	return text[:min(len(text), 600)]
}

func (l *liveRun) claudeFrame(line []byte, model func(string, string)) {
	var f struct {
		Type, Subtype, Model string
		PermissionMode       string `json:"permissionMode"`
		Version              string `json:"claude_code_version"`
		Tools, Skills        []string
		Commands             []string                        `json:"slash_commands"`
		Servers              []struct{ Name, Status string } `json:"mcp_servers"`
		Plugins              []struct{ Name string }
		IsError              bool                       `json:"is_error"`
		Result               string                     `json:"result"`
		Usage                map[string]json.RawMessage `json:"modelUsage"`
		Message              struct {
			Model   string
			Content json.RawMessage
		}
	}
	// A field of another shape leaves the others usable.
	_ = json.Unmarshal(line, &f)
	switch {
	case f.Type == "system" && f.Subtype == "init":
		model("init", f.Model)
		l.note("first frame: version %s permissionMode %s tools %q servers %v skills %q commands %q plugins %d",
			f.Version, f.PermissionMode, f.Tools, f.Servers, f.Skills, f.Commands, len(f.Plugins))
	case f.Type == "result":
		l.note("result %s is_error %v", f.Subtype, f.IsError)
		if f.Result != "" {
			l.texts = append(l.texts, f.Result)
		}
		for name := range f.Usage {
			model("usage", name)
		}
	case f.Type == "assistant" || f.Type == "user":
		if f.Type == "assistant" {
			model("assistant message", f.Message.Model)
		}
		var blocks []struct {
			Type, ID, Name string
			Input          map[string]any
			ToolUseID      string `json:"tool_use_id"`
			IsError        bool   `json:"is_error"`
			Content        any
		}
		_ = json.Unmarshal(f.Message.Content, &blocks)
		for _, b := range blocks {
			switch b.Type {
			case "tool_use":
				if l.calls[b.ID] == nil {
					l.calls[b.ID] = &liveCall{name: b.Name, input: b.Input}
				}
			case "tool_result":
				if call := l.calls[b.ToolUseID]; call != nil {
					content, _ := json.Marshal(b.Content)
					call.answered, call.failed, call.result = true, b.IsError, string(content)
				}
			}
		}
	}
}

func (l *liveRun) codexFrame(line []byte, model func(string, string)) {
	var f struct {
		ID     any
		Method string
		Params struct {
			Item struct {
				Type, Text, Command, Status string
				Output                      string `json:"aggregatedOutput"`
				Changes                     []struct{ Path string }
			}
			Turn struct{ Status string }
		}
		Result struct {
			UserAgent          string   `json:"userAgent"`
			Model              string   `json:"model"`
			Effort             string   `json:"reasoningEffort"`
			InstructionSources []string `json:"instructionSources"`
			Sandbox            struct{ Type string }
			ApprovalPolicy     string `json:"approvalPolicy"`
		}
	}
	_ = json.Unmarshal(line, &f)
	switch {
	case f.ID == float64(1) && f.Method == "":
		model("thread start reply", f.Result.Model)
		var sources []string
		for _, path := range f.Result.InstructionSources {
			// A file outside the live folder is the user's own.
			if text := l.scrub(path); strings.HasPrefix(text, "<temp>") {
				sources = append(sources, text)
			} else {
				sources = append(sources, "<personal>/"+filepath.Base(path))
			}
		}
		l.note("thread: effort default %q sandbox %s approval %s instruction files %q", f.Result.Effort,
			f.Result.Sandbox.Type, f.Result.ApprovalPolicy, sources)
	case f.ID != nil && f.Method != "":
		l.note("server request %s", f.Method)
	case f.Method == "item/completed":
		item := f.Params.Item
		switch item.Type {
		case "agentMessage":
			l.texts = append(l.texts, item.Text)
		case "commandExecution":
			l.note("command %q status %s output %q", l.scrub(item.Command), item.Status, l.scrub(item.Output))
		case "fileChange":
			for _, change := range item.Changes {
				l.note("file change %s status %s", l.scrub(change.Path), item.Status)
			}
		case "userMessage", "reasoning":
		default:
			l.note("item %s", item.Type)
		}
	case f.Method == "turn/completed":
		l.note("turn %s", f.Params.Turn.Status)
	case strings.Contains(f.Method, "reroute") || strings.Contains(f.Method, "settings"):
		l.note("notice %s", f.Method)
	}
}
