// Package executor defines the boundary between a workflow attempt and its adapter.
package executor

import (
	"context"
	"time"

	"github.com/minhntothex/vela/internal/process"
)

// ErrCleanup requires retaining workspace ownership until cleanup is verified.
var ErrCleanup = process.ErrCleanup

// AttemptKey is assigned before dispatch. A retry gets a new AttemptID.
type AttemptKey struct {
	RunID     string
	StepID    string
	AttemptID string
}

type Attempt struct {
	Key       AttemptKey
	Workspace string
	Prompt    string
	// ProviderError accepts untrusted diagnostics only for immediate redaction.
	ProviderError func(string)
}

// Only Available satisfies a required capability.
type Availability uint8

const (
	Unknown Availability = iota
	Available
	Unavailable
)

type Capabilities struct {
	Executable     string
	Version        string
	Authentication Availability
	Interrupt      Availability
	Permissions    Availability
	Questions      Availability
}

type Adapter interface {
	Detect(context.Context) (Capabilities, error)

	// Run owns one session until the attempt ends. Correlate provider IDs
	// before emitting events. For a one-shot process, wait for a clean exit
	// before reporting success. Context cancellation requests interruption.
	// Return an error if no terminal outcome could be established. Returning
	// nil or acknowledging a request never substitutes for a terminal event.
	Run(ctx context.Context, attempt Attempt, emit func(Event)) error
}

type EventKind string

const (
	Acknowledged        EventKind = "acknowledged"
	PromptAccepted      EventKind = "prompt_accepted"
	Idle                EventKind = "idle"
	Activity            EventKind = "activity"
	Diagnostic          EventKind = "diagnostic"
	PartialText         EventKind = "partial_text"
	PermissionRequested EventKind = "permission_requested"
	QuestionAsked       EventKind = "question_asked"
	ProcessExited       EventKind = "process_exited"
	Terminal            EventKind = "terminal"
)

type Event struct {
	Key       AttemptKey
	Kind      EventKind
	Text      string
	RequestID string // Correlates an interaction independently of the attempt.
	ExitCode  *int   // ProcessExited only. Nil means no exit code was observed.
	Result    Result // Terminal only.
}

type Status string

const (
	Completed   Status = "completed"
	Failed      Status = "failed"
	Cancelled   Status = "cancelled"
	Interrupted Status = "interrupted"
)

// Result describes the adapter outcome. Required outputs still need validation
// before the workflow can advance.
type Result struct {
	Status        Status
	FinalResponse string
	Reason        string
	UsageLimit    UsageLimit // Failed only. The zero value is no limit.
}

type LimitKind string

const (
	LimitUsage   LimitKind = "usage"
	LimitCredits LimitKind = "credits"
)

// UsageLimit is a subscription limit the provider reported.
type UsageLimit struct {
	Kind     LimitKind
	ResetsAt time.Time // Zero when unknown.
}

// ResetTime reads a provider's reset time in Unix seconds. A time that is not
// ahead of now, or more than 31 days ahead, is not believed and reads as unknown.
func ResetTime(unix int64, now time.Time) time.Time {
	// Compared as integers: time.Unix wraps around on a huge value.
	if unix <= now.Unix() || unix > now.Unix()+31*24*60*60 {
		return time.Time{}
	}
	return time.Unix(unix, 0)
}
