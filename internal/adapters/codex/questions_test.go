package codex

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/process"
)

// channelSession delivers frames on a channel and respects Receive cancellation without losing frames.
type channelSession struct {
	mu     sync.Mutex
	in     chan string
	sent   []frame
	onSend func(frame)
}

func newChannelSession() *channelSession {
	return &channelSession{in: make(chan string, 32)}
}

func (c *channelSession) push(lines ...string) {
	for _, l := range lines {
		c.in <- l
	}
}

func (c *channelSession) sentFrames() []frame {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]frame, len(c.sent))
	copy(out, c.sent)
	return out
}

func (c *channelSession) Send(_ context.Context, line []byte) error {
	var f frame
	if err := json.Unmarshal(line, &f); err != nil {
		return err
	}
	c.mu.Lock()
	c.sent = append(c.sent, f)
	cb := c.onSend
	c.mu.Unlock()
	if cb != nil {
		cb(f)
	}
	return nil
}

func (c *channelSession) Receive(ctx context.Context) ([]byte, error) {
	select {
	case line := <-c.in:
		return []byte(line), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *channelSession) Close(context.Context) error          { return nil }
func (c *channelSession) StderrSummary() process.StderrSummary { return process.StderrSummary{} }

type channelTransport struct{ s *channelSession }

func (t *channelTransport) Probe(context.Context) (string, []byte, error) {
	return "/bin/codex", nil, nil
}
func (t *channelTransport) Open(context.Context, string) (Session, error) { return t.s, nil }

func TestCodexQuestionsOffAndOn(t *testing.T) {
	qItem := `{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"id":"q1","type":"agentMessage","phase":"final_answer","text":"","questions":[{"title":"Pick env?","options":["dev","prod"]}]}}}`
	emptyFinal := `{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"id":"m2","type":"agentMessage","phase":"final_answer","text":""}}}`

	// 1. Setting off: question + empty final_answer -> fails with QuestionsOff.
	sOff := &script{frames: []string{initialized, thread, started, qItem, emptyFinal, completed}}
	a := Adapter{Transport: &transport{session: sOff}, ProjectInstructions: true, MCPServers: true, Skills: true}
	var term executor.Result
	if err := a.Run(t.Context(), attempt(t), func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Reason != executor.QuestionsOff {
		t.Fatalf("off term = %+v, want QuestionsOff", term)
	}

	// 2. Setting off, but a real final_answer follows -> succeeds with that response.
	sOffOk := &script{frames: []string{initialized, thread, started, qItem, emptyFinal, final, completed}}
	a.Transport = &transport{session: sOffOk}
	if err := a.Run(t.Context(), attempt(t), func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Completed || term.FinalResponse != "VELA_OK" {
		t.Fatalf("off with final = %+v", term)
	}

	// 3. Setting on: answered while turn is active -> wakes receive without losing frames, sends turn/steer.
	t.Run("steer_while_active", func(t *testing.T) {
		sess := newChannelSession()
		sess.push(initialized, thread, started, qItem)
		answerReady := make(chan struct{})
		sess.onSend = func(f frame) {
			if f.Method != nil && *f.Method == "turn/steer" {
				sess.push(`{"id":`+string(f.ID)+`,"result":{"turnId":"U"}}`, final, completed)
			}
		}
		a := Adapter{Transport: &channelTransport{s: sess}, ProjectInstructions: true, MCPServers: true, Skills: true}
		att := attempt(t)
		att.Ask = func(ctx context.Context, inq executor.Inquiry) ([]string, error) {
			close(answerReady)
			return []string{"prod"}, nil
		}
		var res executor.Result
		if err := a.Run(t.Context(), att, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				res = e.Result
			}
		}); err != nil {
			t.Fatal(err)
		}
		<-answerReady
		if res.Status != executor.Completed || res.FinalResponse != "VELA_OK" {
			t.Fatalf("steer result = %+v", res)
		}
		var sawSteer bool
		for _, f := range sess.sentFrames() {
			if f.Method != nil && *f.Method == "turn/steer" {
				sawSteer = true
				raw, _ := json.Marshal(f.Params)
				if !strings.Contains(string(raw), `"expectedTurnId":"U"`) || !strings.Contains(string(raw), "Pick env?") || !strings.Contains(string(raw), "prod") {
					t.Fatalf("bad steer params: %s", raw)
				}
			}
		}
		if !sawSteer {
			t.Fatal("expected turn/steer")
		}
	})

	// 4. Setting on: answered AFTER turn ended -> starts new turn/start on same thread with same sandbox/effort.
	t.Run("new_turn_after_end", func(t *testing.T) {
		sess := newChannelSession()
		sess.push(initialized, thread, started, qItem, emptyFinal, completed)
		allowAnswer := make(chan struct{})
		sess.onSend = func(f frame) {
			if f.Method != nil && *f.Method == "turn/start" && string(f.ID) != "2" {
				sess.push(
					`{"id":`+string(f.ID)+`,"result":{"turn":{"id":"U2","status":"inProgress"}}}`,
					`{"method":"item/completed","params":{"threadId":"T","turnId":"U2","item":{"id":"m9","type":"agentMessage","phase":"final_answer","text":"second turn done"}}}`,
					`{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U2","status":"completed"}}}`,
				)
			}
		}
		a := Adapter{Transport: &channelTransport{s: sess}, WorkspaceWrite: true, Effort: "medium", ProjectInstructions: true, MCPServers: true, Skills: true}
		att := attempt(t)
		att.Ask = func(ctx context.Context, inq executor.Inquiry) ([]string, error) {
			<-allowAnswer
			return []string{"dev"}, nil
		}
		// Let turn 1 complete while Ask is still waiting.
		close(allowAnswer)
		var res executor.Result
		if err := a.Run(t.Context(), att, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				res = e.Result
			}
		}); err != nil {
			t.Fatal(err)
		}
		if res.Status != executor.Completed || res.FinalResponse != "second turn done" {
			t.Fatalf("after end result = %+v", res)
		}
		turnStarts := 0
		for _, f := range sess.sentFrames() {
			if f.Method != nil && *f.Method == "turn/start" {
				turnStarts++
				if turnStarts == 2 {
					raw, _ := json.Marshal(f.Params)
					if !strings.Contains(string(raw), `"workspaceWrite"`) || !strings.Contains(string(raw), `"effort":"medium"`) {
						t.Fatalf("second turn missing sandbox/effort: %s", raw)
					}
				}
			}
		}
		if turnStarts != 2 {
			t.Fatalf("turnStarts = %d, want 2", turnStarts)
		}
	})

	// 5. Steer sent, turn completes before steer reply:
	//    (a) userMessage item NOT in turn -> starts new turn.
	//    (b) userMessage item IS in turn -> does NOT start duplicate turn.
	t.Run("steer_in_between_not_taken", func(t *testing.T) {
		sess := newChannelSession()
		sess.push(initialized, thread, started, qItem)
		sess.onSend = func(f frame) {
			if f.Method != nil && *f.Method == "turn/steer" {
				// Turn ends BEFORE steer reply arrives, without userMessage item.
				sess.push(completed)
			} else if f.Method != nil && *f.Method == "turn/start" && string(f.ID) != "2" {
				sess.push(
					`{"id":`+string(f.ID)+`,"result":{"turn":{"id":"U2","status":"inProgress"}}}`,
					`{"method":"item/completed","params":{"threadId":"T","turnId":"U2","item":{"id":"m9","type":"agentMessage","phase":"final_answer","text":"recovered"}}}`,
					`{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U2","status":"completed"}}}`,
				)
			}
		}
		a := Adapter{Transport: &channelTransport{s: sess}, ProjectInstructions: true, MCPServers: true, Skills: true}
		att := attempt(t)
		att.Ask = func(context.Context, executor.Inquiry) ([]string, error) { return []string{"dev"}, nil }
		var res executor.Result
		if err := a.Run(t.Context(), att, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				res = e.Result
			}
		}); err != nil {
			t.Fatal(err)
		}
		if res.Status != executor.Completed || res.FinalResponse != "recovered" {
			t.Fatalf("in-between not taken = %+v", res)
		}
	})

	t.Run("steer_in_between_taken", func(t *testing.T) {
		sess := newChannelSession()
		sess.push(initialized, thread, started, qItem)
		answerText := "Question: Pick env?\nAnswer: dev"
		userMsgItem := `{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"id":"u1","type":"userMessage","content":[{"type":"text","text":"` + strings.ReplaceAll(answerText, "\n", `\n`) + `"}]}}}`
		sess.onSend = func(f frame) {
			if f.Method != nil && *f.Method == "turn/steer" {
				// Turn records userMessage and finishes BEFORE steer reply arrives.
				sess.push(userMsgItem, final, completed)
			}
		}
		a := Adapter{Transport: &channelTransport{s: sess}, ProjectInstructions: true, MCPServers: true, Skills: true}
		att := attempt(t)
		att.Ask = func(context.Context, executor.Inquiry) ([]string, error) { return []string{"dev"}, nil }
		var res executor.Result
		if err := a.Run(t.Context(), att, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				res = e.Result
			}
		}); err != nil {
			t.Fatal(err)
		}
		if res.Status != executor.Completed || res.FinalResponse != "VELA_OK" {
			t.Fatalf("in-between taken = %+v", res)
		}
		turnStarts := 0
		for _, f := range sess.sentFrames() {
			if f.Method != nil && *f.Method == "turn/start" {
				turnStarts++
			}
		}
		if turnStarts != 1 {
			t.Fatalf("expected 1 turn/start (no duplicate), got %d", turnStarts)
		}
	})

	// 6. ErrUnanswered between turns -> No one answered, no interrupt sent.
	t.Run("unanswered_between_turns", func(t *testing.T) {
		sess := newChannelSession()
		sess.push(initialized, thread, started, qItem, emptyFinal, completed)
		a := Adapter{Transport: &channelTransport{s: sess}, ProjectInstructions: true, MCPServers: true, Skills: true}
		att := attempt(t)
		att.Ask = func(context.Context, executor.Inquiry) ([]string, error) {
			// Wait until the reader has drained completed so no turn is active.
			for len(sess.in) > 0 {
				// Yield until channel is empty.
				select {
				case <-t.Context().Done():
					return nil, t.Context().Err()
				default:
				}
			}
			return nil, executor.ErrUnanswered
		}
		var res executor.Result
		if err := a.Run(t.Context(), att, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				res = e.Result
			}
		}); err != nil {
			t.Fatal(err)
		}
		if res.Status != executor.Failed || res.Reason != executor.Unanswered {
			t.Fatalf("unanswered = %+v", res)
		}
		for _, f := range sess.sentFrames() {
			if f.Method != nil && *f.Method == "turn/interrupt" {
				t.Fatal("unexpected turn/interrupt when no turn is active")
			}
		}
	})

	// 7. ErrUnanswered while turn is active -> interrupts turn and ends with No one answered.
	t.Run("unanswered_while_active", func(t *testing.T) {
		sess := newChannelSession()
		sess.push(initialized, thread, started, qItem)
		sess.onSend = func(f frame) {
			if f.Method != nil && *f.Method == "turn/interrupt" {
				sess.push(`{"id":`+string(f.ID)+`,"result":{}}`, `{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U","status":"interrupted"}}}`)
			}
		}
		a := Adapter{Transport: &channelTransport{s: sess}, ProjectInstructions: true, MCPServers: true, Skills: true}
		att := attempt(t)
		att.Ask = func(context.Context, executor.Inquiry) ([]string, error) {
			return nil, executor.ErrUnanswered
		}
		var res executor.Result
		if err := a.Run(t.Context(), att, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				res = e.Result
			}
		}); err != nil {
			t.Fatal(err)
		}
		if res.Status != executor.Failed || res.Reason != executor.Unanswered {
			t.Fatalf("unanswered active = %+v", res)
		}
		sawInterrupt := false
		for _, f := range sess.sentFrames() {
			if f.Method != nil && *f.Method == "turn/interrupt" {
				sawInterrupt = true
			}
		}
		if !sawInterrupt {
			t.Fatal("expected turn/interrupt when turn is active")
		}
	})
}

func TestCodexItemsOfOtherShapes(t *testing.T) {
	// Raw reasoning is a list of strings, a user message a list of objects.
	reasoning := `{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"id":"r1","type":"reasoning","summary":["s"],"content":["thinking"]}}}`
	image := `{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"id":"u1","type":"userMessage","content":[{"type":"localImage","path":"/x"}]}}}`
	a := Adapter{Transport: &transport{session: &script{frames: []string{initialized, thread, started, reasoning, image, final, completed}}},
		ProjectInstructions: true, MCPServers: true, Skills: true}
	var got executor.Result
	if err := a.Run(t.Context(), attempt(t), func(e executor.Event) {
		if e.Kind == executor.Terminal {
			got = e.Result
		}
	}); err != nil || got.Status != executor.Completed || got.FinalResponse != "VELA_OK" {
		t.Fatalf("result = %+v, %v", got, err)
	}
}

func TestCodexRefusedSteerWaitsForTheNextTurn(t *testing.T) {
	question := `{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"id":"q1","type":"agentMessage","phase":"final_answer","text":"","questions":[{"title":"Pick env?","options":[]}]}}}`
	sess := newChannelSession()
	sess.push(initialized, thread, started, final, question)
	steers := 0
	sess.onSend = func(f frame) {
		switch {
		case f.Method == nil:
		case *f.Method == "turn/steer":
			// The turn goes on, so sending again would only be refused again.
			if steers++; steers == 1 {
				sess.push(`{"id":`+string(f.ID)+`,"error":{"code":-32600,"message":"cannot steer"}}`,
					`{"method":"item/completed","params":{"threadId":"T","turnId":"U","item":{"id":"m2","type":"agentMessage","phase":"final_answer","text":"still waiting"}}}`, completed)
			}
		case *f.Method == "turn/start" && string(f.ID) != "2":
			sess.push(`{"id":`+string(f.ID)+`,"result":{"turn":{"id":"U2","status":"inProgress"}}}`,
				`{"method":"item/completed","params":{"threadId":"T","turnId":"U2","item":{"id":"m3","type":"agentMessage","phase":"final_answer","text":"done"}}}`,
				`{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U2","status":"completed"}}}`)
		}
	}
	att := attempt(t)
	att.Ask = func(context.Context, executor.Inquiry) ([]string, error) { return []string{"dev"}, nil }
	a := Adapter{Transport: &channelTransport{s: sess}, ProjectInstructions: true, MCPServers: true, Skills: true}
	var got executor.Result
	if err := a.Run(t.Context(), att, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			got = e.Result
		}
	}); err != nil || got.Status != executor.Completed || got.FinalResponse != "done" || steers != 1 {
		t.Fatalf("result = %+v after %d steers, %v", got, steers, err)
	}
}
