package main

import (
	"context"
	"testing"

	"github.com/minhntothex/vela/internal/storage"
)

type replayStub struct{ prior storage.Status }

func (s replayStub) PreviousRunStatus(_ context.Context, _ string, _ int64) (storage.Status, error) {
	return s.prior, nil
}

func TestLimitPauseHistory(t *testing.T) {
	snap := storage.RunDetail{
		RunID: "r", Status: storage.Paused, LastSequence: 4, LimitReached: true,
		Steps: []storage.StepDetail{{Kind: "loop_limit"}},
	}
	passed := snap
	passed.LimitReached = false
	if limitPause(t.Context(), replayStub{prior: storage.Running}, passed) {
		t.Fatal("passed boundary notified")
	}
	for _, tc := range []struct {
		name  string
		prior storage.Status
		want  bool
	}{
		{"boundary", storage.Running, true},
		{"requested", storage.PauseRequested, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := limitPause(t.Context(), replayStub{prior: tc.prior}, snap); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}
