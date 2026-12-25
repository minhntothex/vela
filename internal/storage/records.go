package storage

import "github.com/minhntothex/vela/internal/executor"

type Status string

const (
	Pending          Status = "pending"
	Running          Status = "running"
	AwaitingApproval Status = "awaiting_approval"
	Paused           Status = "paused"
	Completed        Status = "completed"
	Failed           Status = "failed"
	Cancelled        Status = "cancelled"
	Skipped          Status = "skipped"
	Interrupted      Status = "interrupted"
)

// Run references the workflow version frozen before dispatch.
type Run struct {
	ID                string
	WorkflowVersionID string
	ParentRunID       string
	Status            Status
	Steps             []StepRun
}

// StepRun retains all attempts in dispatch order, including failed attempts.
type StepRun struct {
	StepID   string
	Status   Status
	Attempts []Attempt
}

type Attempt struct {
	ID     string
	Status Status
	Reason string
	// UsageLimit is set when a subscription limit stopped the attempt.
	UsageLimit executor.LimitKind
}
