// Package engine schedules ordered workflow runs.
package engine

import "github.com/minhntothex/vela/internal/storage"

type Status = storage.Status
type Run = storage.Run
type StepRun = storage.StepRun
type Attempt = storage.Attempt

const (
	Pending          = storage.Pending
	Running          = storage.Running
	AwaitingApproval = storage.AwaitingApproval
	Paused           = storage.Paused
	Completed        = storage.Completed
	Failed           = storage.Failed
	Cancelled        = storage.Cancelled
	Skipped          = storage.Skipped
	Interrupted      = storage.Interrupted
)
