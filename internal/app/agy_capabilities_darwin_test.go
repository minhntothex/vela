package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
	"github.com/minhntothex/vela/internal/workflow"
)

func TestAGYProfileValidationRules(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "db"))
	n := 0
	for _, level := range []string{"", "read-only", "read-files", "workspace-write", "run-commands", "admin"} {
		for bits := range 16 {
			n++
			p := storage.Profile{
				Name: fmt.Sprintf("agy-%d", n), Agent: "agy", Permission: level,
				Model: "gemini-4-neon", Effort: "medium",
				ProjectInstructions: bits&1 != 0, MCPServers: bits&2 != 0, Skills: bits&4 != 0, EditWithoutAsking: bits&8 != 0,
			}
			var want error
			switch {
			case level == "admin" || level == "read-files":
				want = errPermission
			case p.Skills:
				want = errSkills
			case p.MCPServers:
				want = errAGYMCP
			case p.EditWithoutAsking:
				want = errAutoEdit
			}
			saved, err := m.SaveProfile(t.Context(), p)
			if !errors.Is(err, want) {
				t.Fatalf("%+v: %v, want %v", p, err, want)
			}
			if want == nil {
				wantLevel := level
				if wantLevel == "" {
					wantLevel = "read-only"
				}
				if saved.Permission != wantLevel || saved.ProjectInstructions != p.ProjectInstructions || saved.MCPServers || saved.Skills || saved.EditWithoutAsking {
					t.Fatalf("saved %+v from %+v", saved, p)
				}
			}
		}
	}

	// Required model and effort, and effort/model format checks.
	for _, tc := range []struct {
		name    string
		model   string
		eff     string
		want    error
		wantMsg string
	}{
		{"missing model", "", "medium", errAGYModel, ""},
		{"missing effort", "gemini-4-neon", "", errAGYEffort, ""},
		{"max effort refused", "gemini-4-neon", "max", nil, "Unsupported effort for this agent."},
		{"bad model", "bad model", "medium", nil, "Enter a model ID or alias"},
		{"xhigh accepted", "gemini-4-neon", "xhigh", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := m.SaveProfile(t.Context(), storage.Profile{
				Name: "opt-" + tc.name, Agent: "agy", Permission: "read-only",
				Model: tc.model, Effort: tc.eff,
			})
			if tc.want != nil {
				if !errors.Is(err, tc.want) {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
			} else if tc.wantMsg != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantMsg) {
					t.Fatalf("got %v, want substring %q", err, tc.wantMsg)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}

	// Unknown agent error names all three agents.
	if _, err := m.SaveProfile(t.Context(), storage.Profile{Name: "bad", Agent: "other"}); err == nil || err.Error() != "Choose Claude Code, Codex or Antigravity." {
		t.Fatalf("unknown agent error = %v", err)
	}
}

func TestAGYWorkflowValidationAndChoices(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "db"))
	def := workflow.Definition{
		Version: 1, Name: "AGY flow",
		Steps: []workflow.Step{{ID: "plan", Type: workflow.Agent, Agent: "agy", Prompt: "Check."}},
	}
	if err := m.ValidateWorkflow(def); err != nil {
		t.Fatalf("ValidateWorkflow(agy): %v", err)
	}

	bad := def
	bad.Steps = []workflow.Step{{ID: "plan", Type: workflow.Agent, Agent: "other", Prompt: "Check."}}
	if err := m.ValidateWorkflow(bad); err == nil || !strings.Contains(err.Error(), "Choose Claude Code, Codex or Antigravity.") {
		t.Fatalf("unknown agent workflow error = %v", err)
	}

	// Step model/effort overrides for AGY require both values and reject max.
	if err := m.checkChoices(def, map[string]ModelChoice{"plan": {Model: "gemini-4-neon", Effort: "high"}}); err != nil {
		t.Fatalf("valid AGY choice failed: %v", err)
	}
	for _, tc := range []struct {
		choice  ModelChoice
		want    error
		wantMsg string
	}{
		{ModelChoice{Model: "", Effort: "high"}, errAGYModel, ""},
		{ModelChoice{Model: "gemini-4-neon", Effort: ""}, errAGYEffort, ""},
		{ModelChoice{Model: "gemini-4-neon", Effort: "max"}, nil, "Unsupported effort for this agent."},
	} {
		err := m.checkChoices(def, map[string]ModelChoice{"plan": tc.choice})
		if tc.want != nil {
			if !errors.Is(err, tc.want) {
				t.Fatalf("choice %+v: got %v, want %v", tc.choice, err, tc.want)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.wantMsg) {
			t.Fatalf("choice %+v: got %v, want substring %q", tc.choice, err, tc.wantMsg)
		}
	}
}

func TestAGYProfileRequiredAndUnavailable(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "db"))
	// AGY step without a profile is refused instead of falling back to an empty profile.
	if _, err := profileFor(workflow.Step{ID: "plan", Type: workflow.Agent, Agent: "agy"}, storage.Project{}, nil); !errors.Is(err, errAGYProfile) {
		t.Fatalf("profileFor without profile = %v, want %v", err, errAGYProfile)
	}

	// DetectProfile refuses AGY with the shared unavailable error.
	saved, err := m.SaveProfile(t.Context(), storage.Profile{
		Name: "AGY Reader", Agent: "agy", Permission: "read-only", Model: "gemini-4-neon", Effort: "medium",
	})
	check(t, err)
	local := NewLocal(m, func(context.Context, string, string, bool) bool { return true })
	if _, err := local.DetectProfile(t.Context(), saved.ID); !errors.Is(err, errAGYUnavailable) {
		t.Fatalf("DetectProfile(agy) = %v, want %v", err, errAGYUnavailable)
	}

	// configure refuses AGY with the same shared unavailable error.
	bin := filepath.Join(t.TempDir(), "agy")
	writeScript(t, bin, "exit 0\n")
	l := &launchPlan{
		adapters: stepAdapters{}, binaries: map[string]os.FileInfo{},
		askPermission: (&Runs{}).askPermission,
	}
	saved.Executable = bin
	if _, err := l.configure(workflow.Step{ID: "plan", Type: workflow.Agent, Agent: "agy"}, saved, false); !errors.Is(err, errAGYUnavailable) {
		t.Fatalf("configure(agy) = %v, want %v", err, errAGYUnavailable)
	}
}

func TestAGYCapabilitiesWordsAndNotes(t *testing.T) {
	for _, tc := range []struct {
		level string
		inst  bool
		words string
		notes []string
	}{
		{
			level: "read-only", inst: false,
			words: "Antigravity · read-only · reads files in the project",
			notes: []string{noteAGYPrivate},
		},
		{
			level: "read-only", inst: true,
			words: "Antigravity · read-only · reads files in the project · project instructions",
			notes: []string{noteAGYPrivate},
		},
		{
			level: "workspace-write", inst: false,
			words: "Antigravity · workspace-write · reads and writes files in the project, asks before each write",
			notes: []string{noteAGYPrivate, noteDenied},
		},
		{
			level: "workspace-write", inst: true,
			words: "Antigravity · workspace-write · reads and writes files in the project, asks before each write · project instructions",
			notes: []string{noteAGYPrivate, noteDenied},
		},
		{
			level: "run-commands", inst: false,
			words: "Antigravity · run-commands · reads, writes and runs commands, asks before every command",
			notes: []string{noteAGYPrivate, noteAGYSandbox, noteAGYUnasked, noteAGYRelies, noteDenied},
		},
		{
			level: "run-commands", inst: true,
			words: "Antigravity · run-commands · reads, writes and runs commands, asks before every command · project instructions",
			notes: []string{noteAGYPrivate, noteAGYSandbox, noteAGYUnasked, noteAGYRelies, noteDenied},
		},
	} {
		p := storage.Profile{
			Agent: "agy", Permission: tc.level, ProjectInstructions: tc.inst,
			Model: "gemini-4-neon", Effort: "medium",
		}
		c := capabilitiesOf("agy", p)
		if got := c.words(); got != tc.words {
			t.Fatalf("%s inst=%t words:\n got: %q\nwant: %q", tc.level, tc.inst, got, tc.words)
		}
		if !slices.Equal(c.Notes, tc.notes) {
			t.Fatalf("%s inst=%t notes:\n got: %#v\nwant: %#v", tc.level, tc.inst, c.Notes, tc.notes)
		}
	}
}
