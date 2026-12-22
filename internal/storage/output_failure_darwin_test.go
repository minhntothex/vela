package storage

import (
	"context"
	"errors"
	"testing"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
)

func TestOutputFailureAttemptReasons(t *testing.T) {
	for _, tc := range []struct {
		status Status
		cause  error
		want   string
	}{
		{Failed, artifacts.OutputMissing, "missing output"},
		{Failed, artifacts.OutputEmpty, "empty output"},
		{Failed, artifacts.OutputTruncated, "truncated output"},
		{Failed, artifacts.OutputTooLarge, "output too large"},
		{Failed, artifacts.OutputUnchanged, "unchanged output"},
		{Failed, artifacts.OutputError("private output path"), "failed"},
		{Failed, errors.Join(artifacts.OutputEmpty, errors.New("log write failed")), "failed"},
		{Failed, errors.Join(artifacts.OutputEmpty, context.DeadlineExceeded), "timeout"},
		{Cancelled, errors.Join(artifacts.OutputEmpty, context.Canceled), "cancelled"},
		{Failed, errors.Join(artifacts.OutputEmpty, executor.ErrCleanup), "cleanup failed"},
	} {
		if got := AttemptReason(tc.status, tc.cause); got != tc.want {
			t.Fatalf("%v: got %q, want %q", tc.cause, got, tc.want)
		}
	}
}
