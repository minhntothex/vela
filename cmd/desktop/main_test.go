package main

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestConfirmationGroupsRounds(t *testing.T) {
	for _, count := range []int{5, 10} {
		review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "test"}}, Workspace: "/" + strings.Repeat("w", 400)}
		preview := app.RunPreview{}
		for i := 1; i <= count; i++ {
			preview.Steps = append(preview.Steps, app.StepPreview{ID: "x", SourceID: "x", Loop: "l", Round: i, Executable: "/" + strings.Repeat("p", 400), Args: []string{"fixed"}, Policy: "policy", Profile: "one"})
		}
		preview.Steps[count-1].Profile = "two"
		got := confirmMessage(review, preview, true)
		if len(got) > 8192 || strings.Count(got, "policy") != 2 || !strings.Contains(got, "profile one") || !strings.Contains(got, "profile two") {
			t.Fatalf("confirmation length=%d text=%s", len(got), got)
		}
	}
	review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "test"}}}
	preview := app.RunPreview{Steps: []app.StepPreview{{ID: "x", Executable: "/bin/echo", Profile: "hidden", Policy: "policy"}}}
	if strings.Contains(confirmMessage(review, preview, true), "hidden") {
		t.Fatal("legacy profile changed")
	}
}

func TestConfirmMessageShowsUncheckedStepWithoutCommand(t *testing.T) {
	review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "Deliver"}}, Workspace: "/demo"}
	preview := app.RunPreview{
		Warning: "NOTICE. Conditions can bypass approval.",
		Steps: []app.StepPreview{
			{ID: "intake", Policy: "Skipped by its condition · not checked"},
			{ID: "check", Policy: "Local command · may modify files", Executable: "/bin/go", Args: []string{"test"}},
		},
	}
	want := "Deliver\nProject · \n/demo\nNOTICE. Conditions can bypass approval.\n" +
		"Commands can change files. Agents may send prompts to their provider.\n" +
		"intake · Skipped by its condition · not checked\n" +
		`check · Local command · may modify files ["/bin/go","test"]`
	if got := confirmMessage(review, preview, true); got != want {
		t.Fatalf("message:\n%s\nwant:\n%s", got, want)
	}
}

func TestConfirmMessageShowsThatEditsAreNotAsked(t *testing.T) {
	review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "Deliver"}}, Workspace: "/demo"}
	const asks = "Claude Code · workspace-write · read and edit tools, asks before writing"
	const unasked = "Claude Code · workspace-write · read and edit tools. " +
		"Claude edits files without asking. Later command steps run the edited code with your account's access."
	preview := app.RunPreview{Steps: []app.StepPreview{
		{ID: "plan", Policy: asks, Executable: "/bin/claude"},
		{ID: "build", Policy: unasked, Executable: "/bin/claude"},
	}}
	want := "Deliver\nProject · \n/demo\nCommands can change files. Agents may send prompts to their provider.\n" +
		"plan · " + asks + ` ["/bin/claude"]` + "\n" +
		"build · " + unasked + ` ["/bin/claude"]`
	if got := confirmMessage(review, preview, true); got != want {
		t.Fatalf("message:\n%s\nwant:\n%s", got, want)
	}
}

func TestConfirmMessageNamesTheProject(t *testing.T) {
	review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "Deliver"}}, Workspace: "/demo",
		Project: storage.Project{Name: "Demo"}}
	for _, start := range []bool{false, true} {
		if got := confirmMessage(review, app.RunPreview{}, start); !strings.HasPrefix(got, "Deliver\nProject · Demo\n/demo") {
			t.Fatalf("start %t:\n%s", start, got)
		}
	}
}

func TestProbeMessageSaysWhatRuns(t *testing.T) {
	for _, tc := range []struct {
		agent        string
		names        bool
		action, runs string
	}{
		{"codex", false, "Check", "Vela will run --version using:\n\n/bin/x"},
		{"claude", false, "Check", "Vela will run --version and auth status --json using:\n\n/bin/x"},
		{"agy", false, "Check", "Vela will run --version using:\n\n/bin/x"},
		{"codex", true, "Read", "Vela will run app-server --stdio, without a thread or a turn, to read your Codex configuration, using:\n\n/bin/x"},
	} {
		_, action, message := probeMessage(tc.agent, "/bin/x", tc.names)
		if action != tc.action || !strings.HasSuffix(message, tc.runs) {
			t.Fatal(tc.agent, action, message)
		}
	}
}

// Each note follows the steps once, so that a long workflow still fits.
func TestConfirmMessageListsNotesOnce(t *testing.T) {
	review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "Deliver"}}, Workspace: "/demo"}
	notes := []string{"Commands have no sandbox.", "Vela asks before every command."}
	const words = "Claude Code · run-commands."
	step := app.StepPreview{Policy: words + " " + strings.Join(notes, " "), Executable: "/bin/claude", Capabilities: &app.StepCapabilities{Notes: notes}}
	var preview app.RunPreview
	for _, id := range []string{"plan", "build"} {
		step.ID = id
		preview.Steps = append(preview.Steps, step)
	}
	want := "Deliver\nProject · \n/demo\nCommands can change files. Agents may send prompts to their provider.\n" +
		"plan · " + words + ` ["/bin/claude"]` + "\n" +
		"build · " + words + ` ["/bin/claude"]` + "\n" + strings.Join(notes, "\n")
	if got := confirmMessage(review, preview, true); got != want {
		t.Fatalf("message:\n%s\nwant:\n%s", got, want)
	}
}

func TestConfirmMessageShowsAutoResumeNotice(t *testing.T) {
	const notice = "If a usage limit stops a read-only step, Vela resumes the run by itself after the reset, at most 3 times."
	review := app.Review{Workflow: app.Workflow{Definition: workflow.Definition{Name: "Deliver"}}, Workspace: "/demo"}
	preview := app.RunPreview{
		AutoResume: true,
		Warning:    notice,
		Steps:      []app.StepPreview{{ID: "plan", Policy: "Claude Code · read-only", Executable: "/bin/claude"}},
	}
	got := confirmMessage(review, preview, true)
	if !strings.Contains(got, notice) {
		t.Fatalf("missing auto-resume notice:\n%s", got)
	}
}

func TestConfirmMessageShowsWorktreeLines(t *testing.T) {
	review := app.Review{
		Workflow:  app.Workflow{Definition: workflow.Definition{Name: "Deliver"}},
		Project:   storage.Project{Name: "Demo"},
		Workspace: "/demo",
	}
	newPreview := app.RunPreview{
		Worktree: &app.WorktreePreview{
			Branch:          "vela/deliver-12345678",
			Base:            "abcdef1234567890abcdef1234567890abcdef12",
			Folder:          "/data/worktrees/12345678",
			New:             true,
			Changes:         3,
			IgnoredTotal:    12,
			Submodules:      []string{"lib/a", "lib/b"},
			SubmodulesTotal: 2,
		},
	}
	got := confirmMessage(review, newPreview, true)
	wantPrefix := "Deliver\nProject · Demo\nNew worktree · vela/deliver-12345678 from abcdef1\n" +
		"Not in it: 3 uncommitted changes, 12 ignored files or folders, submodules lib/a, lib/b\n/demo"
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("new worktree message:\n%s\nwant prefix:\n%s", got, wantPrefix)
	}

	contPreview := app.RunPreview{
		Worktree: &app.WorktreePreview{
			Branch: "vela/deliver-12345678",
			Base:   "abcdef1234567890abcdef1234567890abcdef12",
			Folder: "/data/worktrees/12345678",
			New:    false,
		},
	}
	got = confirmMessage(review, contPreview, true)
	wantPrefix = "Deliver\nProject · Demo\nWorktree · vela/deliver-12345678\n/demo"
	if !strings.HasPrefix(got, wantPrefix) {
		t.Fatalf("continued worktree message:\n%s\nwant prefix:\n%s", got, wantPrefix)
	}
}

func TestRemoveWorktreeMessage(t *testing.T) {
	got := removeWorktreeMessage(app.WorktreeConfirm{
		Folder:          "/data/worktrees/run1",
		Branch:          "vela/deliver-run1",
		BranchStays:     true,
		Changes:         2,
		Ignored:         []string{".env", "node_modules"},
		IgnoredTotal:    4,
		Submodules:      []string{"libs/a"},
		SubmodulesTotal: 1,
		Commits:         3,
		DetachedCommits: 1,
		Warning:         "WARNING: survivor",
	})
	want := strings.Join([]string{
		"/data/worktrees/run1",
		"This deletes:",
		"2 uncommitted changes",
		"4 ignored files or folders: .env, node_modules (+2 more)",
		"The Git data of 1 submodule: libs/a",
		"Branch vela/deliver-run1 stays with 3 commits that no remote has.",
		"1 commit on detached HEAD is not on the branch and will be lost.",
		"WARNING: survivor",
		"Runs in this worktree cannot be continued or rerun from a step afterwards.",
	}, "\n")
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}

	clean := removeWorktreeMessage(app.WorktreeConfirm{
		Folder:      "/data/worktrees/run2",
		Branch:      "vela/deliver-run2",
		BranchStays: false,
	})
	wantClean := "/data/worktrees/run2\n" +
		"Branch vela/deliver-run2 is deleted too because it has nothing beyond its base.\n" +
		"Runs in this worktree cannot be continued or rerun from a step afterwards."
	if clean != wantClean {
		t.Fatalf("clean got:\n%s\nwant:\n%s", clean, wantClean)
	}

	odd := removeWorktreeMessage(app.WorktreeConfirm{Ignored: []string{"a\nBranch stays.", strings.Repeat("ế", 100)}, IgnoredTotal: 2})
	if strings.Contains(odd, "\nBranch stays.") || !utf8.ValidString(odd) {
		t.Fatalf("a file name changed the question:\n%q", odd)
	}
}

func TestPublishConfirmMessage(t *testing.T) {
	got := publishConfirmMessage(app.PublishConfirm{
		Base:               "1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Parent:             "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Tree:               "3333333ccccccccccccccccccccccccccccccccc",
		Branch:             "vela/ship-12345678",
		Files:              3,
		Added:              12,
		Removed:            4,
		MessageFirstLine:   "Add feature\nSpoofed line",
		MessageExtraLines:  2,
		AuthorName:         "Alex\nEvil",
		AuthorEmail:        "alex@example.com",
		Commits:            []app.ChangeCommitItem{{Hash: "4444444ddddddddddddddddddddddddddddddddd", Subject: "step\ncommit", Name: "Bot"}},
		CommitsTotal:       1,
		Remote:             "origin",
		RemoteURL:          "https://example.com/repo.git",
		UnpushedBeforeBase: 2,
	})
	if strings.Contains(got, "\nSpoofed line") || strings.Contains(got, "\nEvil") || strings.Contains(got, "\ncommit") {
		t.Fatalf("control character injected a line:\n%s", got)
	}
	for _, want := range []string{
		"Branch · vela/ship-12345678",
		"Base 1111111 · Parent 2222222 · Tree 3333333",
		"3 files (+12 -4)",
		"(+2 more lines)",
		"Push · origin (https://example.com/repo.git) → vela/ship-12345678",
		"Also pushes 2 earlier commits before base that Vela did not check.",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}

	pushOnly := publishConfirmMessage(app.PublishConfirm{
		PushOnly:         true,
		Base:             "1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Parent:           "2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Branch:           "vela/ship-12345678",
		UncommittedFiles: 2,
		Remote:           "origin",
		RemoteURL:        "https://example.com/repo.git",
	})
	if !strings.Contains(pushOnly, "2 uncommitted files are not included in this push.") {
		t.Fatalf("pushOnly missing uncommitted note:\n%s", pushOnly)
	}
	if hidden := publishConfirmMessage(app.PublishConfirm{Files: 900, FilesHidden: 400}); !strings.Contains(hidden, "900 files (+0 -0), 400 of them neither listed") {
		t.Fatalf("hidden files are not named:\n%s", hidden)
	}
}

func TestConfirmMessageSessionContinuity(t *testing.T) {
	review := app.Review{
		Project:   storage.Project{Name: "Atlas"},
		Workspace: "/tmp/atlas",
		Workflow:  app.Workflow{Definition: workflow.Definition{Name: "Fix with sessions"}},
	}
	basePreview := app.RunPreview{
		Steps: []app.StepPreview{
			{
				ID: "plan", Executable: "/bin/claude", Policy: "Read-only",
				Capabilities: &app.StepCapabilities{Agent: "claude", Level: "read-only"},
			},
			{
				ID: "work", SourceID: "work", Loop: "fix_rounds", Round: 1,
				Executable: "/bin/codex", Policy: "Workspace write",
				Capabilities: &app.StepCapabilities{Agent: "codex", Level: "workspace-write"},
			},
			{
				ID: "work-r2", SourceID: "work", Loop: "fix_rounds", Round: 2,
				Executable: "/bin/codex", Policy: "Workspace write",
				Capabilities: &app.StepCapabilities{Agent: "codex", Level: "workspace-write"},
			},
		},
	}
	plain := confirmMessage(review, basePreview, true)
	if strings.Contains(plain, "continues") || strings.Contains(plain, "keeps the sessions") {
		t.Fatalf("plain message should not mention sessions:\n%s", plain)
	}

	// With session continuity: grouped rounds stay grouped, self-continue says "from round 2 on",
	// and each CLI with kept sessions gets one note line.
	withSession := app.RunPreview{
		Steps: []app.StepPreview{
			{
				ID: "plan", Executable: "/bin/claude", Policy: "Read-only", KeepsSession: true,
				Capabilities: &app.StepCapabilities{Agent: "claude", Level: "read-only"},
			},
			{
				ID: "work", SourceID: "work", Loop: "fix_rounds", Round: 1,
				Executable: "/bin/codex", Policy: "Workspace write", Continues: "work", KeepsSession: true,
				Capabilities: &app.StepCapabilities{Agent: "codex", Level: "workspace-write"},
			},
			{
				ID: "work-r2", SourceID: "work", Loop: "fix_rounds", Round: 2,
				Executable: "/bin/codex", Policy: "Workspace write", Continues: "work",
				Capabilities: &app.StepCapabilities{Agent: "codex", Level: "workspace-write"},
			},
			{
				ID: "review", Executable: "/bin/claude", Policy: "Read-only", Continues: "plan",
				Capabilities: &app.StepCapabilities{Agent: "claude", Level: "read-only"},
			},
			{
				ID: "audit", Executable: "/bin/agy", Policy: "Read-only", KeepsSession: true,
				Capabilities: &app.StepCapabilities{Agent: "agy", Level: "read-only"},
			},
			{
				ID: "audit_follow", Executable: "/bin/agy", Policy: "Read-only", Continues: "audit",
				Capabilities: &app.StepCapabilities{Agent: "agy", Level: "read-only"},
			},
		},
	}
	msg := confirmMessage(review, withSession, true)
	for _, want := range []string{
		"work · rounds 1,2 · Workspace write · continues its own session from round 2 on",
		"review · Read-only · continues the session of plan",
		"Claude Code keeps the sessions of plan in its own storage.",
		"Codex keeps the sessions of work in its own storage.",
		"Vela keeps the Antigravity sessions of audit in its own storage. Cleanup in Settings removes them after the retention time.",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("confirmMessage missing %q:\n%s", want, msg)
		}
	}
}

func TestCommandTextKeepsRedirections(t *testing.T) {
	got := commandText([]string{"/bin/sh", "-c", "a < b > c && d\n"})
	if want := `["/bin/sh","-c","a < b > c && d\n"]`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
