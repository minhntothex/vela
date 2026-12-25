package executor_test

import (
	"math"
	"testing"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

func TestOnlyAFailedResultCarriesAUsageLimit(t *testing.T) {
	key := executor.AttemptKey{RunID: "run", StepID: "plan", AttemptID: "1"}
	limit := executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: time.Unix(1798207200, 0)}
	for _, status := range []executor.Status{executor.Completed, executor.Failed, executor.Cancelled, executor.Interrupted} {
		got, ok := executor.NewCompletion(key).Accept(executor.Event{Key: key, Kind: executor.Terminal,
			Result: executor.Result{Status: status, UsageLimit: limit}})
		want := executor.UsageLimit{}
		if status == executor.Failed {
			want = limit
		}
		if !ok || got.UsageLimit != want {
			t.Fatalf("%s: result = %+v, accepted = %t", status, got, ok)
		}
	}
}

func TestResetTime(t *testing.T) {
	now := time.Unix(1798100000, 0)
	const month = 31 * 24 * 60 * 60
	for unix, known := range map[int64]bool{
		math.MinInt64: false, 0: false, now.Unix(): false, now.Unix() + 1: true,
		now.Unix() + month: true, now.Unix() + month + 1: false, math.MaxInt64: false,
	} {
		want := time.Time{}
		if known {
			want = time.Unix(unix, 0)
		}
		if got := executor.ResetTime(unix, now); got != want {
			t.Errorf("ResetTime(%d) = %v, want %v", unix, got, want)
		}
	}
}
