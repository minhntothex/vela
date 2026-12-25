package codex

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

func TestCodexSessionKeepAndFork(t *testing.T) {
	forkedThread := strings.Replace(thread, `"T"`, `"thr-2"`, 1)
	forkedStarted := strings.Replace(started, `"T"`, `"thr-2"`, 1)
	forkedFinal := strings.Replace(final, `"T"`, `"thr-2"`, 1)
	forkedCompleted := strings.Replace(completed, `"T"`, `"thr-2"`, 1)

	// 1. Plain (no Keep, no From): thread/start with ephemeral:true, Result.Session empty.
	sPlain := &script{frames: []string{initialized, thread, started, final, completed}}
	a := Adapter{Transport: &transport{session: sPlain}, ProjectInstructions: true, MCPServers: true, Skills: true}
	var term executor.Result
	if err := a.Run(t.Context(), attempt(t), func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	reqPlain, _ := json.Marshal(sPlain.sent[2])
	if *sPlain.sent[2].Method != "thread/start" || !strings.Contains(string(reqPlain), `"ephemeral":true`) || strings.Contains(string(reqPlain), "excludeTurns") || term.Session != "" {
		t.Fatalf("plain req=%s session=%q", reqPlain, term.Session)
	}

	// 2. Keep: thread/start with ephemeral:false, sandbox read-only, Result.Session set.
	sKeep := &script{frames: []string{initialized, thread, started, final, completed}}
	a.Transport = &transport{session: sKeep}
	attKeep := attempt(t)
	attKeep.Session = executor.Session{Keep: true}
	if err := a.Run(t.Context(), attKeep, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	reqKeep, _ := json.Marshal(sKeep.sent[2])
	if *sKeep.sent[2].Method != "thread/start" || !strings.Contains(string(reqKeep), `"ephemeral":false`) || !strings.Contains(string(reqKeep), `"sandbox":"read-only"`) || term.Session != "T" {
		t.Fatalf("keep req=%s session=%q", reqKeep, term.Session)
	}

	// 3. Fork only (read-only continuing a writing thread): thread/fork with threadId, excludeTurns:true, ephemeral:true, read-only turn.
	sFork := &script{frames: []string{initialized, forkedThread, forkedStarted, forkedFinal, forkedCompleted}}
	a.Transport = &transport{session: sFork}
	a.WorkspaceWrite = false
	attFork := attempt(t)
	attFork.Session = executor.Session{From: "T"}
	if err := a.Run(t.Context(), attFork, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	reqFork, _ := json.Marshal(sFork.sent[2])
	reqTurn, _ := json.Marshal(sFork.sent[3])
	if *sFork.sent[2].Method != "thread/fork" ||
		!strings.Contains(string(reqFork), `"threadId":"T"`) ||
		!strings.Contains(string(reqFork), `"excludeTurns":true`) ||
		!strings.Contains(string(reqFork), `"ephemeral":true`) ||
		!strings.Contains(string(reqFork), `"sandbox":"read-only"`) ||
		strings.Contains(string(reqTurn), `"sandboxPolicy"`) ||
		term.Session != "" {
		t.Fatalf("fork req=%s turn=%s session=%q", reqFork, reqTurn, term.Session)
	}

	// 4. Keep + Fork: thread/fork with ephemeral:false, Result.Session set to forked ID.
	sBoth := &script{frames: []string{initialized, forkedThread, forkedStarted, forkedFinal, forkedCompleted}}
	a.Transport = &transport{session: sBoth}
	attBoth := attempt(t)
	attBoth.Session = executor.Session{Keep: true, From: "T"}
	if err := a.Run(t.Context(), attBoth, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	reqBoth, _ := json.Marshal(sBoth.sent[2])
	if *sBoth.sent[2].Method != "thread/fork" || !strings.Contains(string(reqBoth), `"ephemeral":false`) || term.Session != "thr-2" {
		t.Fatalf("both req=%s session=%q", reqBoth, term.Session)
	}

	// 5. Unknown thread: fixed sentence, never echoes ID.
	sMissing := &script{frames: []string{initialized, `{"id":1,"error":{"code":-32000,"message":"no rollout found for thread id thr-missing-1"}}`}}
	a.Transport = &transport{session: sMissing}
	if err := a.Run(t.Context(), attFork, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Reason != executor.SessionUnavailable || strings.Contains(term.Reason, "thr-missing-1") {
		t.Fatalf("unknown thread: term=%+v", term)
	}

	// 6. Other thread/fork error -> threadRejected.
	sOtherErr := &script{frames: []string{initialized, `{"id":1,"error":{"code":-32000,"message":"invalid model"}}`}}
	a.Transport = &transport{session: sOtherErr}
	if err := a.Run(t.Context(), attFork, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Reason != string(threadRejected) {
		t.Fatalf("other error: term=%+v", term)
	}

	// 7. Invalid session ID (leading hyphen or space) refused before transport opens.
	for _, bad := range []string{"-bad", "bad id"} {
		a.Transport = &transport{session: nil}
		attBad := attempt(t)
		attBad.Session = executor.Session{From: bad}
		if err := a.Run(t.Context(), attBad, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				term = e.Result
			}
		}); err != nil {
			t.Fatal(err)
		}
		if term.Status != executor.Failed {
			t.Fatalf("bad session %q: term=%+v", bad, term)
		}
	}

	// 8. Same thread ID reported again -> fails.
	sSame := &script{frames: []string{initialized, thread}}
	a.Transport = &transport{session: sSame}
	if err := a.Run(t.Context(), attFork, func(e executor.Event) {
		if e.Kind == executor.Terminal {
			term = e.Result
		}
	}); err != nil {
		t.Fatal(err)
	}
	if term.Status != executor.Failed || term.Session != "" {
		t.Fatalf("same thread ID: term=%+v", term)
	}
}
