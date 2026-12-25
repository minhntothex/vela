package adapters_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/adapters/claude"
	"github.com/minhntothex/vela/internal/adapters/codex"
	"github.com/minhntothex/vela/internal/executor"
)

// tapped logs the methods that go to Codex and what comes back for turn/steer.
type tapped struct {
	codex.Transport
	t       *testing.T
	methods *[]string
}

func (p tapped) Open(ctx context.Context, workspace string) (codex.Session, error) {
	session, err := p.Transport.Open(ctx, workspace)
	return tappedSession{session, p}, err
}

type tappedSession struct {
	codex.Session
	tap tapped
}

func (s tappedSession) Send(ctx context.Context, line []byte) error {
	var f struct{ Method string }
	if json.Unmarshal(line, &f) == nil && strings.HasPrefix(f.Method, "turn/") {
		*s.tap.methods = append(*s.tap.methods, f.Method)
		s.tap.t.Log("sent", f.Method)
	}
	return s.Session.Send(ctx, line)
}

func (s tappedSession) Receive(ctx context.Context) ([]byte, error) {
	line, err := s.Session.Receive(ctx)
	var f struct {
		ID     json.RawMessage
		Method string
		Error  json.RawMessage
		Params struct {
			Item struct{ Type, Phase string }
		}
	}
	if err == nil && json.Unmarshal(line, &f) == nil {
		switch {
		case f.Method == "" && string(f.ID) >= "1000" && len(f.ID) == 4:
			s.tap.t.Logf("reply %s, error %s", f.ID, f.Error)
		case f.Method == "item/completed" || f.Method == "turn/completed":
			s.tap.t.Log("got", f.Method, f.Params.Item.Type, f.Params.Item.Phase)
		}
	}
	return line, err
}

// TestLiveQuestions spends real agent turns: one with Claude Code and up to
// four with Codex.
func TestLiveQuestions(t *testing.T) {
	if os.Getenv("VELA_LIVE_PROVIDERS") != "1" {
		t.Skip("enable with VELA_LIVE_PROVIDERS=1 and an existing authenticated installation")
	}
	const ask = "Use your tool for asking the user a question. Ask exactly one question, 'Which fruit?', with the options Apple and Pear. "
	for _, tc := range []struct {
		name, agent, prompt string
		delay               time.Duration
	}{
		{"claude", "claude", ask + "Then reply with only the chosen fruit in capitals.", 2 * time.Second},
		{"codex while the turn goes on", "codex", ask + "Do not end your turn after asking. Run the shell command sleep 20 up to three times while you wait. When the answer arrives, reply with only the chosen fruit in capitals.", 8 * time.Second},
		{"codex after the turn", "codex", ask + "Then end your turn at once. When the answer arrives, reply with only the chosen fruit in capitals.", 40 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
			defer cancel()
			workspace := t.TempDir()
			var methods []string
			var adapter executor.Adapter
			if tc.agent == "claude" {
				transport, err := claude.NewProcessTransport("")
				if err != nil {
					t.Fatal(err)
				}
				adapter = claude.Adapter{Transport: transport, Model: "claude-haiku-5-5", Effort: "medium"}
			} else {
				transport, err := codex.NewProcessTransport("")
				if err != nil {
					t.Fatal(err)
				}
				adapter = codex.Adapter{Transport: tapped{transport, t, &methods}, Model: "gpt-6-luna", Effort: "medium"}
			}
			asked := 0
			var result executor.Result
			err := executor.RunAdapter(ctx, adapter, executor.Attempt{
				Key:       executor.AttemptKey{RunID: "run", StepID: "ask", AttemptID: "first"},
				Workspace: workspace, Prompt: tc.prompt,
				Ask: func(ctx context.Context, inquiry executor.Inquiry) ([]string, error) {
					asked++
					t.Logf("asked %+v", inquiry.Questions)
					select {
					case <-time.After(tc.delay):
					case <-ctx.Done():
						return nil, ctx.Err()
					}
					t.Log("answering")
					answers := make([]string, len(inquiry.Questions))
					for i := range answers {
						answers[i] = "Pear"
					}
					return answers, nil
				},
				ProviderError: func(text string) { t.Log("provider:", text) },
			}, func(event executor.Event) {
				if event.Kind == executor.Terminal {
					result = event.Result
				}
			})
			t.Logf("%s %q %s; sent %v", result.Status, result.FinalResponse, result.Reason, methods)
			if err != nil || asked == 0 || result.Status != executor.Completed || !strings.Contains(strings.ToUpper(result.FinalResponse), "PEAR") {
				t.Fatalf("asked %d times, %v", asked, err)
			}
		})
	}
}
