package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/minhntothex/vela/frontend"
	"github.com/minhntothex/vela/internal/app"
	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/desktop"
	"github.com/minhntothex/vela/internal/process"
	"github.com/minhntothex/vela/internal/storage"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"
)

func newApp(handler http.Handler, services ...application.Service) *application.App {
	return application.New(application.Options{
		Name:   "Vela",
		Assets: application.AssetOptions{Handler: handler},
		Services: append([]application.Service{
			application.NewService(desktop.NewService(func() (string, error) {
				return application.Get().Dialog.OpenFile().CanChooseFiles(false).CanChooseDirectories(true).PromptForSingleSelection()
			})),
		}, services...),
	})
}

func windowOptions() application.WebviewWindowOptions {
	return application.WebviewWindowOptions{
		Title:  "Vela",
		Width:  1200,
		Height: 800,
		// A shorter window can cut Allow and Deny off a question about a command.
		MinWidth:  640,
		MinHeight: 520,
		URL:       "/",
	}
}

func confirmProbe(ctx context.Context, agent, path string, names bool) bool {
	response := make(chan bool, 1)
	title, action, message := probeMessage(agent, path, names)
	dialog := application.Get().Dialog.Question().SetTitle(title).SetMessage(message)
	dialog.AddButton(action).OnClick(func() { response <- true })
	dialog.AddButton("Cancel").SetAsCancel().SetAsDefault().OnClick(func() { response <- false })
	dialog.Show()
	select {
	case ok := <-response:
		return ok
	case <-ctx.Done():
		return false
	case <-time.After(2 * time.Minute):
		return false
	}
}

// probeMessage is what the native dialog shows before Vela runs an executable
// that the page named: exactly the arguments it will pass.
func probeMessage(agent, path string, names bool) (title, action, message string) {
	title, action = "Check "+agent+" installation?", "Check"
	run := "--version"
	if agent == "claude" {
		run += " and auth status --json"
	}
	if names {
		title, action = "Read the MCP server names of Codex?", "Read"
		run = "app-server --stdio, without a thread or a turn, to read your Codex configuration,"
	}
	return title, action, "Only continue if you trust this executable. Vela will run " + run + " using:\n\n" + path
}

// confirmMessage is the text the native dialog shows before trust or a run.
func confirmMessage(review app.Review, preview app.RunPreview, start bool) string {
	var lines []string
	if tp := preview.Test; tp != nil {
		lines = append(lines, "Test of step "+sanitizeLine(tp.Step, 200))
	}
	lines = append(lines, review.Workflow.Definition.Name, "Project · "+review.Project.Name)
	if start && preview.Test != nil {
		tp := preview.Test
		if len(tp.Conditions) > 0 {
			conds := make([]string, len(tp.Conditions))
			for i, c := range tp.Conditions {
				conds[i] = c.Ref + " " + c.Test
			}
			lines = append(lines, "Conditions not evaluated: "+boundedNames(conds, len(conds)))
		}
		if tp.Loop != "" {
			lines = append(lines, "Belongs to loop "+sanitizeLine(tp.Loop, 200)+" · runs once")
		}
		if len(tp.EarlierApprovals) > 0 {
			lines = append(lines, "Earlier approvals not asked: "+boundedNames(tp.EarlierApprovals, len(tp.EarlierApprovals)))
		}
		if tp.StartsNewSession {
			lines = append(lines, "Starts a new session")
		}
	}
	if wt := preview.Worktree; wt != nil {
		if wt.New {
			short := wt.Base
			if len(short) > 7 {
				short = short[:7]
			}
			lines = append(lines, "New worktree · "+wt.Branch+" from "+short)
			if lacks := worktreeLacksLine(wt); lacks != "" {
				lines = append(lines, lacks)
			}
		} else {
			lines = append(lines, "Worktree · "+wt.Branch)
		}
	}
	lines = append(lines, review.Workspace)
	if preview.Warning != "" {
		lines = append(lines, preview.Warning)
	}
	if start {
		lines = append(lines, "Commands can change files. Agents may send prompts to their provider.")
		type group struct {
			step   app.StepPreview
			rounds []string
		}
		var groups []group
		indices := map[string]int{}
		profiles := map[string]map[string]bool{}
		for _, step := range preview.Steps {
			if step.Loop == "" || step.SourceID == "" {
				continue
			}
			key := step.Loop + ":" + step.SourceID
			if profiles[key] == nil {
				profiles[key] = map[string]bool{}
			}
			profiles[key][step.Profile] = true
		}
		for _, step := range preview.Steps {
			if step.Loop != "" && step.SourceID == "" {
				continue
			}
			key := step.ID
			if step.Loop != "" {
				data, _ := json.Marshal([]any{step.Loop, step.SourceID, step.Executable, step.Args, step.Policy, step.Profile})
				key = string(data)
			}
			if i, ok := indices[key]; ok {
				groups[i].rounds = append(groups[i].rounds, strconv.Itoa(step.Round))
				continue
			}
			indices[key] = len(groups)
			g := group{step: step}
			if step.Loop != "" {
				g.rounds = append(g.rounds, strconv.Itoa(step.Round))
			}
			groups = append(groups, g)
		}
		// Each note is listed once after the steps, so that a long workflow
		// still fits the dialog.
		var notes []string
		var claudeKept, codexKept, agyKept []string
		for _, step := range preview.Steps {
			if step.Capabilities == nil {
				continue
			}
			for _, note := range step.Capabilities.Notes {
				if !slices.Contains(notes, note) {
					notes = append(notes, note)
				}
			}
			if step.KeepsSession {
				name := step.ID
				if step.SourceID != "" {
					name = step.SourceID
				}
				switch step.Capabilities.Agent {
				case "claude":
					if !slices.Contains(claudeKept, name) {
						claudeKept = append(claudeKept, name)
					}
				case "codex":
					if !slices.Contains(codexKept, name) {
						codexKept = append(codexKept, name)
					}
				case "agy":
					if !slices.Contains(agyKept, name) {
						agyKept = append(agyKept, name)
					}
				}
			}
		}
		if len(claudeKept) > 0 {
			notes = append(notes, "Claude Code keeps the sessions of "+strings.Join(claudeKept, ", ")+" in its own storage.")
		}
		if len(codexKept) > 0 {
			notes = append(notes, "Codex keeps the sessions of "+strings.Join(codexKept, ", ")+" in its own storage.")
		}
		if len(agyKept) > 0 {
			notes = append(notes, "Vela keeps the Antigravity sessions of "+strings.Join(agyKept, ", ")+" in its own storage. Cleanup in Settings removes them after the retention time.")
		}
		for _, g := range groups {
			step := g.step
			label := step.ID
			if step.Loop != "" {
				label = step.SourceID + " · rounds " + strings.Join(g.rounds, ",")
			}
			// A step that was not checked has no command to show.
			if step.Executable == "" {
				lines = append(lines, label+" · "+step.Policy)
				continue
			}
			argv := commandText(append([]string{step.Executable}, step.Args...))
			policy := step.Policy
			if c := step.Capabilities; c != nil && len(c.Notes) > 0 {
				policy = strings.TrimSuffix(policy, " "+strings.Join(c.Notes, " "))
			}
			profile := ""
			if step.Loop != "" && len(profiles[step.Loop+":"+step.SourceID]) > 1 {
				profile = " · profile " + step.Profile
			}
			continues := ""
			if step.Continues != "" {
				if step.Continues == step.ID || (step.SourceID != "" && step.Continues == step.SourceID) {
					continues = " · continues its own session from round 2 on"
				} else {
					continues = " · continues the session of " + step.Continues
				}
			}
			lines = append(lines, label+" · "+policy+profile+continues+" "+argv)
		}
		lines = append(lines, notes...)
	} else {
		for _, path := range review.Project.ContextFiles {
			lines = append(lines, "Context · "+path)
		}
		for _, step := range review.Workflow.Definition.Steps {
			if !step.Disabled && step.PromptFile != "" {
				lines = append(lines, "Prompt · "+step.PromptFile)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func sanitizeLine(s string, limit int) string {
	// A line break or invisible character in user/Git text could spoof a line of the question.
	s = strings.ToValidUTF8(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Zl, r) || unicode.Is(unicode.Zp, r) {
			return unicode.ReplacementChar
		}
		return r
	}, s), "")
	if limit > 3 && len(s) > limit {
		return strings.ToValidUTF8(s[:limit-3], "") + "..."
	}
	return s
}

func boundedNames(names []string, total int) string {
	const limit = 200
	var out strings.Builder
	shown := 0
	for _, name := range names {
		name = sanitizeLine(name, limit)
		sep := ""
		if shown > 0 {
			sep = ", "
		}
		if shown > 0 && out.Len()+len(sep)+len(name) > limit {
			break
		}
		out.WriteString(sep)
		out.WriteString(name)
		shown++
	}
	if total > shown {
		out.WriteString(" (+" + strconv.Itoa(total-shown) + " more)")
	}
	return out.String()
}

// commandText shows a command as a JSON list. json.Marshal would write <, >
// and & as \u003c, \u003e and \u0026, which hides redirections from the reader.
func commandText(argv []string) string {
	var out strings.Builder
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(argv)
	return strings.TrimSuffix(out.String(), "\n")
}

// removeWorktreeMessage builds the native confirmation text for RemoveWorktree.
func removeWorktreeMessage(c app.WorktreeConfirm) string {
	lines := []string{c.Folder}
	if c.Changes > 0 || c.IgnoredTotal > 0 || c.SubmodulesTotal > 0 {
		lines = append(lines, "This deletes:")
	}
	if c.Changes == 1 {
		lines = append(lines, "1 uncommitted change")
	} else if c.Changes > 1 {
		lines = append(lines, strconv.Itoa(c.Changes)+" uncommitted changes")
	}
	if c.IgnoredTotal > 0 {
		label := " ignored files or folders"
		if c.IgnoredTotal == 1 {
			label = " ignored file or folder"
		}
		line := strconv.Itoa(c.IgnoredTotal) + label
		if len(c.Ignored) > 0 {
			line += ": " + boundedNames(c.Ignored, c.IgnoredTotal)
		}
		lines = append(lines, line)
	}
	if c.SubmodulesTotal > 0 {
		label := " submodules"
		if c.SubmodulesTotal == 1 {
			label = " submodule"
		}
		line := "The Git data of " + strconv.Itoa(c.SubmodulesTotal) + label
		if len(c.Submodules) > 0 {
			line += ": " + boundedNames(c.Submodules, c.SubmodulesTotal)
		}
		lines = append(lines, line)
	}
	if c.BranchStays {
		switch {
		case c.Commits == 1:
			lines = append(lines, "Branch "+c.Branch+" stays with 1 commit that no remote has.")
		case c.Commits > 1:
			lines = append(lines, "Branch "+c.Branch+" stays with "+strconv.Itoa(c.Commits)+" commits that no remote has.")
		default:
			lines = append(lines, "Branch "+c.Branch+" stays.")
		}
	} else {
		lines = append(lines, "Branch "+c.Branch+" is deleted too because it has nothing beyond its base.")
	}
	if c.DetachedCommits == 1 {
		lines = append(lines, "1 commit on detached HEAD is not on the branch and will be lost.")
	} else if c.DetachedCommits > 1 {
		lines = append(lines, strconv.Itoa(c.DetachedCommits)+" commits on detached HEAD are not on the branch and will be lost.")
	}
	if c.Warning != "" {
		lines = append(lines, c.Warning)
	}
	lines = append(lines, "Runs in this worktree cannot be continued or rerun from a step afterwards.")
	return strings.Join(lines, "\n")
}

func confirmRemoveWorktree(ctx context.Context, c app.WorktreeConfirm) bool {
	message := removeWorktreeMessage(c)
	if len(message) > 8192 {
		app.ConfirmationTooLong(ctx)
		return false
	}
	response := make(chan bool, 1)
	dialog := application.Get().Dialog.Question().SetTitle("Remove this worktree?").SetMessage(message)
	dialog.AddButton("Remove worktree").OnClick(func() { response <- true })
	dialog.AddButton("Cancel").SetAsCancel().SetAsDefault().OnClick(func() { response <- false })
	dialog.Show()
	select {
	case ok := <-response:
		return ok
	case <-ctx.Done():
		return false
	case <-time.After(2 * time.Minute):
		return false
	}
}

func shortHash(h string) string {
	if len(h) > 7 {
		return h[:7]
	}
	return h
}

// publishConfirmMessage builds the native confirmation text for CommitChange and PushChange.
func publishConfirmMessage(c app.PublishConfirm) string {
	var lines []string
	lines = append(lines, "Branch · "+sanitizeLine(c.Branch, 200))
	if c.PushOnly {
		lines = append(lines, "Base "+shortHash(c.Base)+" · Tip "+shortHash(c.Parent))
		if c.UncommittedFiles == 1 {
			lines = append(lines, "1 uncommitted file is not included in this push.")
		} else if c.UncommittedFiles > 1 {
			lines = append(lines, strconv.Itoa(c.UncommittedFiles)+" uncommitted files are not included in this push.")
		}
	} else {
		lines = append(lines, "Base "+shortHash(c.Base)+" · Parent "+shortHash(c.Parent)+" · Tree "+shortHash(c.Tree))
		fileWord := "files"
		if c.Files == 1 {
			fileWord = "file"
		}
		count := strconv.Itoa(c.Files) + " " + fileWord + " (+" + strconv.Itoa(c.Added) + " -" + strconv.Itoa(c.Removed) + ")"
		if c.FilesHidden > 0 {
			count += ", " + strconv.Itoa(c.FilesHidden) + " of them neither listed in the review nor in the line counts"
		}
		lines = append(lines, count)
		msgLine := "Message · " + sanitizeLine(c.MessageFirstLine, 200)
		if c.MessageExtraLines == 1 {
			msgLine += " (+1 more line)"
		} else if c.MessageExtraLines > 1 {
			msgLine += " (+" + strconv.Itoa(c.MessageExtraLines) + " more lines)"
		}
		lines = append(lines, msgLine)
		lines = append(lines, "Author · "+sanitizeLine(c.AuthorName, 200)+" <"+sanitizeLine(c.AuthorEmail, 200)+">")
	}
	if c.CommitsTotal > 0 {
		label := "Earlier commits on this branch: " + strconv.Itoa(c.CommitsTotal)
		lines = append(lines, label)
		shown := min(len(c.Commits), 5)
		for i := 0; i < shown; i++ {
			cm := c.Commits[i]
			lines = append(lines, "  "+shortHash(cm.Hash)+" "+sanitizeLine(cm.Subject, 120)+" ("+sanitizeLine(cm.Name, 80)+")")
		}
		if c.CommitsTotal > shown {
			lines = append(lines, "  (+"+strconv.Itoa(c.CommitsTotal-shown)+" more)")
		}
	}
	if c.Remote != "" {
		lines = append(lines, "Push · "+sanitizeLine(c.Remote, 100)+" ("+sanitizeLine(c.RemoteURL, 200)+") → "+sanitizeLine(c.Branch, 200))
		if c.UnpushedBeforeBase == 1 {
			lines = append(lines, "Also pushes 1 earlier commit before base that Vela did not check.")
		} else if c.UnpushedBeforeBase > 1 {
			lines = append(lines, "Also pushes "+strconv.Itoa(c.UnpushedBeforeBase)+" earlier commits before base that Vela did not check.")
		}
	}
	return strings.Join(lines, "\n")
}

func confirmPublish(ctx context.Context, c app.PublishConfirm) bool {
	message := publishConfirmMessage(c)
	if len(message) > 8192 {
		app.ConfirmationTooLong(ctx)
		return false
	}
	title, button := "Commit this change?", "Commit"
	if c.PushOnly {
		title, button = "Push this branch?", "Push"
	} else if c.Remote != "" {
		title, button = "Commit and push this change?", "Commit and push"
	}
	response := make(chan bool, 1)
	dialog := application.Get().Dialog.Question().SetTitle(title).SetMessage(message)
	dialog.AddButton(button).OnClick(func() { response <- true })
	dialog.AddButton("Cancel").SetAsCancel().SetAsDefault().OnClick(func() { response <- false })
	dialog.Show()
	select {
	case ok := <-response:
		return ok
	case <-ctx.Done():
		return false
	case <-time.After(2 * time.Minute):
		return false
	}
}

func worktreeLacksLine(wt *app.WorktreePreview) string {
	var parts []string
	if wt.Changes == 1 {
		parts = append(parts, "1 uncommitted change")
	} else if wt.Changes > 1 {
		parts = append(parts, strconv.Itoa(wt.Changes)+" uncommitted changes")
	}
	if wt.IgnoredTotal == 1 {
		parts = append(parts, "1 ignored file or folder")
	} else if wt.IgnoredTotal > 1 {
		parts = append(parts, strconv.Itoa(wt.IgnoredTotal)+" ignored files or folders")
	}
	if wt.SubmodulesTotal > 0 && len(wt.Submodules) > 0 {
		label := "submodules "
		if wt.SubmodulesTotal == 1 {
			label = "submodule "
		}
		item := label + strings.Join(wt.Submodules, ", ")
		if wt.SubmodulesTotal > len(wt.Submodules) {
			item += " (+" + strconv.Itoa(wt.SubmodulesTotal-len(wt.Submodules)) + " more)"
		}
		parts = append(parts, item)
	}
	if len(parts) == 0 {
		return ""
	}
	return "Not in it: " + strings.Join(parts, ", ")
}

func confirmRun(ctx context.Context, review app.Review, preview app.RunPreview, start bool) bool {
	title, action := app.ConfirmDialogCopy(app.ConfirmActionFromContext(ctx), start)
	message := confirmMessage(review, preview, start)
	if len(message) > 8192 {
		app.ConfirmationTooLong(ctx)
		return false
	}
	response := make(chan bool, 1)
	dialog := application.Get().Dialog.Question().SetTitle(title).SetMessage(message)
	dialog.AddButton(action).OnClick(func() { response <- true })
	dialog.AddButton("Cancel").SetAsCancel().SetAsDefault().OnClick(func() { response <- false })
	dialog.Show()
	select {
	case ok := <-response:
		return ok
	case <-ctx.Done():
		return false
	case <-time.After(2 * time.Minute):
		return false
	}
}

func saveFileDialog(_ context.Context, filename string) (string, error) {
	return application.Get().Dialog.SaveFile().
		SetFilename(filename).
		CanCreateDirectories(true).
		PromptForSingleSelection()
}

// limitPause checks the last run-level transition, including a pause request
// that may have arrived in an earlier event batch.
func limitPause(ctx context.Context, db interface {
	PreviousRunStatus(context.Context, string, int64) (storage.Status, error)
}, snap storage.RunDetail) bool {
	if snap.Status != storage.Paused || !snap.LimitReached {
		return false
	}
	previous, err := db.PreviousRunStatus(ctx, snap.RunID, snap.LastSequence)
	return err == nil && previous != storage.PauseRequested
}

// usageLimit reports the usage limit that has just paused a run. A pause the
// user requests after a Resume, before the next attempt starts, keeps the same
// limited attempt and stays silent: only a limit returns the step to pending
// right before the run pauses.
func usageLimit(ctx context.Context, db interface {
	EventsAfter(context.Context, string, int64) ([]storage.RunEvent, error)
}, snap storage.RunDetail) *desktop.UsageLimit {
	if snap.Status != storage.Paused || snap.UsageLimit == nil {
		return nil
	}
	before, err := db.EventsAfter(ctx, snap.RunID, snap.LastSequence-2)
	if err != nil || len(before) == 0 || before[0].Key.StepID == "" || before[0].Status != storage.Pending {
		return nil
	}
	limit := &desktop.UsageLimit{Agent: snap.UsageLimit.Agent, Sequence: snap.LastSequence}
	if ms := snap.UsageLimit.ResetsMS; ms > 0 {
		limit.ResetsAt = time.UnixMilli(ms)
	}
	return limit
}

func main() {
	// Before anything looks up or starts a program.
	stopShellPath := process.LoadShellPath()
	defer stopShellPath()
	base, err := os.UserConfigDir()
	if err != nil {
		log.Fatal("cannot locate application data")
	}
	db, err := storage.Open(context.Background(), filepath.Join(base, "Vela", "vela.db"))
	if err != nil {
		log.Fatal("cannot open application data")
	}
	defer db.Close()
	management := app.NewDesktop(db)
	store, err := artifacts.Open(filepath.Join(base, "Vela"), 1<<20)
	if err != nil {
		log.Fatal("cannot open artifact store")
	}
	defer store.Close()
	runs := app.NewRuns(management, store, confirmRun)
	app.AttachWorktreesDir(runs, filepath.Join(base, "Vela", "worktrees"))
	app.AttachAGYDir(runs, filepath.Join(base, "Vela", "agy"))
	app.AttachWorktreeConfirm(runs, confirmRemoveWorktree)
	app.AttachPublishConfirm(runs, confirmPublish)
	executions := app.NewExecutions(management, store, nil)
	app.AttachExecutionHub(runs, executions)
	app.AttachSaveDialog(executions, saveFileDialog)
	stopRecovery := app.StartRunRecovery(runs)
	defer stopRecovery()
	stopAutoResume := app.StartAutoResume(runs)
	defer stopAutoResume()
	local := app.NewLocal(management, confirmProbe)
	app.AttachLocalRuns(local, runs)
	host := newApp(desktop.Assets(frontend.Assets()), application.NewService(management), application.NewService(local), application.NewService(runs), application.NewService(executions))
	app.AttachOpenFolder(runs, func(path string) error {
		return host.Env.OpenFileManager(path, false)
	})
	window := host.Window.NewWithOptions(windowOptions())

	nativeNotes := notifications.New()
	nativeReady := nativeNotes.ServiceStartup(context.Background(), application.ServiceOptions{}) == nil
	notifier := desktop.NewNotifier(desktop.NotifierConfig{
		Enabled: func(ctx context.Context) bool {
			prefs, err := management.Settings(ctx)
			return err == nil && prefs.Notifications
		},
		Describe: func(ctx context.Context, runID string) (desktop.RunDescriptor, bool) {
			snap, err := executions.GetRunSnapshot(ctx, runID)
			if err != nil {
				return desktop.RunDescriptor{}, false
			}
			desc := desktop.RunDescriptor{
				WorkflowName: snap.WorkflowName,
				ProjectName:  snap.ProjectName,
				TestStep:     snap.TestStep,
				Status:       string(snap.Status),
			}
			if snap.NextStep >= 0 && snap.NextStep < len(snap.Steps) {
				desc.CurrentStepID = snap.Steps[snap.NextStep].StepID
			}
			desc.LimitReached = limitPause(ctx, db, snap)
			desc.UsageLimit = usageLimit(ctx, db, snap)
			if len(snap.PendingQuestions) > 0 {
				q := snap.PendingQuestions[len(snap.PendingQuestions)-1]
				desc.PendingQuestion = &desktop.PendingQuestion{ID: q.ID, StepID: q.StepID}
			}
			for i := len(snap.Steps) - 1; i >= 0; i-- {
				for j := len(snap.Steps[i].Attempts) - 1; j >= 0; j-- {
					if r := snap.Steps[i].Attempts[j].Reason; r != "" {
						desc.FailureReason = r
						break
					}
				}
				if desc.FailureReason != "" {
					break
				}
			}
			return desc, true
		},
		Send: func(note desktop.Notification) error {
			if !nativeReady {
				return nil
			}
			authorized, err := nativeNotes.CheckNotificationAuthorization()
			if err != nil {
				return err
			}
			if !authorized {
				authorized, err = nativeNotes.RequestNotificationAuthorization()
				if err != nil || !authorized {
					return err
				}
			}
			return nativeNotes.SendNotification(notifications.NotificationOptions{
				ID:       note.ID,
				Title:    note.Title,
				Body:     note.Body,
				ThreadID: note.RunID,
				Data:     map[string]any{"runId": note.RunID},
			})
		},
		Emit: func(note desktop.Notification) {
			host.Event.Emit("vela:notification", note)
		},
		OpenRun: func(runID string) {
			window.Show()
			window.Focus()
			host.Event.Emit("vela:navigate:run", map[string]string{"runId": runID})
		},
	})
	if nativeReady {
		nativeNotes.OnNotificationResponse(func(result notifications.NotificationResult) {
			if result.Error != nil {
				return
			}
			if runID, ok := result.Response.UserInfo["runId"].(string); ok {
				notifier.HandleResponse(runID)
			}
		})
	}
	app.AttachAutoResumeCallbacks(
		runs,
		func(runID string) {
			host.Event.Emit("vela:auto-resume", runID)
		},
		func(runID string, sequence int64, reason string) {
			notifier.NotifyAutoResumeStopped(context.Background(), runID, sequence, reason)
		},
	)

	eventsSub := app.SubscribeAllRuns(executions)
	go func() {
		for batch := range eventsSub.C() {
			host.Event.Emit("vela:execution:batch", batch)
		}
	}()
	notifySub := app.SubscribeAllRuns(executions)
	go func() {
		for batch := range notifySub.C() {
			notifier.HandleBatch(context.Background(), batch)
		}
	}()
	host.OnShutdown(func() {
		stopShellPath() // Release anything still waiting for PATH.
		stopAutoResume()
		stopRecovery()
		app.ShutdownRuns(runs)
		app.ShutdownExecutions(executions)
		if nativeReady {
			_ = nativeNotes.ServiceShutdown()
		}
	})
	if err := host.Run(); err != nil {
		log.Fatal(err)
	}
}
