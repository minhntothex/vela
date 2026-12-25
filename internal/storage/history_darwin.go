package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/minhntothex/vela/internal/artifacts"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/workflow"
)

const (
	defaultHistoryLimit = 50
	maxHistoryLimit     = 200
	defaultReplayLimit  = 200
	maxReplayLimit      = 1000
	historyCursorPrefix = "v1:"
)

var (
	ErrInvalidCursor = errors.New("invalid history cursor")
	ErrInvalidFilter = errors.New("invalid history filter")
)

// HistoryFilter selects a consistent paginated slice of runs.
type HistoryFilter struct {
	ProjectID           string   `json:"projectId"`
	WorkflowID          string   `json:"workflowId"`
	Statuses            []Status `json:"statuses"`
	Query               string   `json:"query"`
	After               string   `json:"after"`
	Before              string   `json:"before"`
	PendingDecisionOnly bool     `json:"pendingDecisionOnly"`
	Tests               string   `json:"tests,omitempty"`
	Limit               int      `json:"limit"`
	Cursor              string   `json:"cursor"`
}

// RunSummary is a compact persisted overview entry for history and overview lists.
type RunSummary struct {
	RunID                  string `json:"runId"`
	ParentRunID            string `json:"parentRunId,omitempty"`
	ProjectID              string `json:"projectId,omitempty"`
	ProjectName            string `json:"projectName,omitempty"`
	WorkflowID             string `json:"workflowId"`
	WorkflowVersionID      string `json:"workflowVersionId"`
	WorkflowName           string `json:"workflowName"`
	Status                 Status `json:"status"`
	CurrentStepID          string `json:"currentStepId,omitempty"`
	CurrentStepName        string `json:"currentStepName,omitempty"` // Set where a loop run reads differently from the ID.
	CompletedSteps         int    `json:"completedSteps"`
	TotalSteps             int    `json:"totalSteps"`
	LastSequence           int64  `json:"lastSequence"`
	StartedAt              string `json:"startedAt"`
	UpdatedAt              string `json:"updatedAt"`
	FailureReason          string `json:"failureReason,omitempty"`
	PendingApprovalID      string `json:"pendingApprovalId,omitempty"`
	PendingPermissionCount int    `json:"pendingPermissionCount,omitempty"`
	PendingQuestionCount   int    `json:"pendingQuestionCount,omitempty"`
	Uncertain              bool   `json:"uncertain,omitempty"`
	UsageLimit             bool   `json:"usageLimit,omitempty"` // Paused or failed at a usage limit.
	TestStep               string `json:"testStep,omitempty"`
}

// UsageLimit is the subscription limit that stopped the current step.
type UsageLimit struct {
	StepID           string             `json:"stepId"`
	Agent            string             `json:"agent"`
	Kind             executor.LimitKind `json:"kind"`
	ResetsMS         int64              `json:"resetsMs,omitempty"` // 0 when unknown.
	ChangedWorkspace bool               `json:"changedWorkspace,omitempty"`
}

// HistoryPage is one keyset-paginated result set ordered newest-first.
type HistoryPage struct {
	Items      []RunSummary `json:"items"`
	NextCursor string       `json:"nextCursor,omitempty"`
	HasMore    bool         `json:"hasMore"`
}

// WorktreeSummary is the static worktree identity stored with a run.
type WorktreeSummary struct {
	Folder  string `json:"folder"`
	Branch  string `json:"branch"`
	Base    string `json:"base"`
	Missing bool   `json:"missing,omitempty"`
}

// RunDetail is a consistent transactional snapshot of one run at LastSequence.
type RunDetail struct {
	RunID              string              `json:"runId"`
	ParentRunID        string              `json:"parentRunId,omitempty"`
	ProjectID          string              `json:"projectId,omitempty"`
	ProjectName        string              `json:"projectName,omitempty"`
	WorkflowID         string              `json:"workflowId"`
	WorkflowVersionID  string              `json:"workflowVersionId"`
	WorkflowName       string              `json:"workflowName"`
	Status             Status              `json:"status"`
	NextStep           int                 `json:"nextStep"`
	LastSequence       int64               `json:"lastSequence"`
	StartedAt          string              `json:"startedAt"`
	UpdatedAt          string              `json:"updatedAt"`
	FromStep           string              `json:"fromStep,omitempty"`
	Feedback           string              `json:"feedback,omitempty"`
	Uncertain          bool                `json:"uncertain,omitempty"`
	LimitReached       bool                `json:"limitReached,omitempty"`
	UsageLimit         *UsageLimit         `json:"usageLimit,omitempty"`
	TestStep           string              `json:"testStep,omitempty"`
	Worktree           *WorktreeSummary    `json:"worktree,omitempty"`
	Commits            []RunCommit         `json:"commits,omitempty"`
	Pushes             []RunPush           `json:"pushes,omitempty"`
	Inputs             map[string]string   `json:"inputs"`
	Steps              []StepDetail        `json:"steps"`
	PendingApproval    *ApprovalSummary    `json:"pendingApproval,omitempty"`
	Approvals          []ApprovalSummary   `json:"approvals"`
	PendingPermissions []PermissionSummary `json:"pendingPermissions"`
	PendingQuestions   []QuestionSummary   `json:"pendingQuestions,omitempty"`
}

type StepDetail struct {
	StepID           string                `json:"stepId"`
	SourceID         string                `json:"sourceId,omitempty"`
	Loop             string                `json:"loop,omitempty"`
	Round            int                   `json:"round,omitempty"`
	Limit            bool                  `json:"limit,omitempty"`
	Generated        int                   `json:"generatedConditions,omitempty"`
	SkipReason       string                `json:"skipReason,omitempty"`
	GeneratedResults []StepConditionResult `json:"generatedResults,omitempty"`
	Position         int                   `json:"position"`
	Kind             string                `json:"kind"`
	Disabled         bool                  `json:"disabled"`
	Status           Status                `json:"status"`
	Agent            string                `json:"agent,omitempty"`
	Profile          string                `json:"profile,omitempty"`
	Action           string                `json:"action,omitempty"`
	Target           string                `json:"target,omitempty"`
	ReusedFrom       *ReusedAttemptRef     `json:"reusedFrom,omitempty"`
	Attempts         []AttemptDetail       `json:"attempts"`
	Artifacts        []ArtifactSummary     `json:"artifacts,omitempty"`
	// ConditionDecision is set only for a verified record. A step skipped
	// after a "run" outcome was skipped manually.
	ConditionDecision *StepConditionDecision `json:"conditionDecision,omitempty"`
}

// StepConditionDecision says how a step's condition resolved. It carries
// references and outcomes, never compared values.
type StepConditionDecision struct {
	Outcome ConditionOutcome      `json:"outcome"`
	Results []StepConditionResult `json:"results"`
}

// StepConditionResult mirrors workflow.ConditionResult with client keys.
type StepConditionResult struct {
	Ref   string `json:"ref"`
	Test  string `json:"test"`
	Match bool   `json:"match"`
}

type ReusedAttemptRef struct {
	RunID     string `json:"runId"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
}

type AttemptDetail struct {
	ID            string            `json:"id"`
	Number        int               `json:"number"`
	Status        Status            `json:"status"`
	Reason        string            `json:"reason,omitempty"`
	Uncertain     bool              `json:"uncertain,omitempty"`
	StartedAt     string            `json:"startedAt,omitempty"`
	FinishedAt    string            `json:"finishedAt,omitempty"`
	SessionID     string            `json:"sessionId,omitempty"`
	ContinuedFrom *ReusedAttemptRef `json:"continuedFrom,omitempty"`
	Questions     []QuestionSummary `json:"questions,omitempty"`
	Artifacts     []ArtifactSummary `json:"artifacts"`
}

type ArtifactSummary struct {
	RunID     string `json:"runId"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Filename  string `json:"filename"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
}

type ApprovalSummary struct {
	ID              string            `json:"id"`
	StepID          string            `json:"stepId"`
	Target          string            `json:"target"`
	Action          string            `json:"action,omitempty"`
	Decision        string            `json:"decision"`
	Feedback        string            `json:"feedback,omitempty"`
	EvidenceVersion string            `json:"evidenceVersion"`
	ExpiresMS       int64             `json:"expiresMs"`
	CreatedMS       int64             `json:"createdMs"`
	DecidedMS       int64             `json:"decidedMs,omitempty"`
	Evidence        []ArtifactSummary `json:"evidence,omitempty"`
}

type PermissionSummary struct {
	ID        string `json:"id"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
	Provider  string `json:"provider"`
	RequestID string `json:"requestId"`
	ExpiresMS int64  `json:"expiresMs"`
	CreatedMS int64  `json:"createdMs"`
}

type QuestionSummary struct {
	ID        string              `json:"id"`
	StepID    string              `json:"stepId"`
	AttemptID string              `json:"attemptId"`
	Provider  string              `json:"provider"`
	RequestID string              `json:"requestId"`
	Questions []executor.Question `json:"questions"`
	Answers   []string            `json:"answers,omitempty"`
	State     string              `json:"state"`
	CreatedMS int64               `json:"createdMs"`
	ExpiresMS int64               `json:"expiresMs"`
	DecidedMS int64               `json:"decidedMs,omitempty"`
}

func parseHistoryCursor(cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	raw, ok := strings.CutPrefix(cursor, historyCursorPrefix)
	if !ok || raw == "" {
		return 0, ErrInvalidCursor
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, ErrInvalidCursor
	}
	return id, nil
}

func formatHistoryCursor(rowID int64) string {
	return historyCursorPrefix + strconv.FormatInt(rowID, 10)
}

func normalizeFilterTime(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", nil
	}
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(value))
	if err != nil {
		return "", ErrInvalidFilter
	}
	return t.UTC().Format("2006-01-02T15:04:05.000Z"), nil
}

func validRunStatusFilter(s Status) bool {
	switch s {
	case Pending, Running, AwaitingApproval, Paused, Completed, Failed, Cancelled, Interrupted:
		return true
	default:
		return false
	}
}

// EventsAfterLimit returns a bounded page of durable events strictly after
// the given sequence, along with the run's current last_sequence from the same
// SQLite transaction.
func (s *Store) EventsAfterLimit(ctx context.Context, runID string, after int64, limit int) ([]RunEvent, bool, int64, error) {
	if strings.TrimSpace(runID) == "" || after < 0 {
		return nil, false, 0, ErrInvalidFilter
	}
	if limit <= 0 {
		limit = defaultReplayLimit
	}
	if limit > maxReplayLimit {
		limit = maxReplayLimit
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, false, 0, err
	}
	defer tx.Rollback()

	var lastSeq int64
	if err := tx.QueryRowContext(ctx, "SELECT last_sequence FROM workflow_runs WHERE run_id=?", runID).Scan(&lastSeq); err != nil {
		return nil, false, 0, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence,coalesce(step_id,''),coalesce(attempt_id,''),status,recorded_at
 FROM run_events WHERE run_id=? AND sequence>? ORDER BY sequence LIMIT ?`, runID, after, limit+1)
	if err != nil {
		return nil, false, 0, err
	}
	defer rows.Close()

	events := []RunEvent{}
	for rows.Next() {
		var e RunEvent
		e.Key.RunID = runID
		if err := rows.Scan(&e.Sequence, &e.Key.StepID, &e.Key.AttemptID, &e.Status, &e.RecordedAt); err != nil {
			return nil, false, 0, err
		}
		events = append(events, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, 0, err
	}
	hasMore := false
	if len(events) > limit {
		hasMore = true
		events = events[:limit]
	}
	return events, hasMore, lastSeq, nil
}

// AttemptExists reports whether the persisted attempt exists in SQLite.
func (s *Store) AttemptExists(ctx context.Context, key executor.AttemptKey) (bool, error) {
	if strings.TrimSpace(key.RunID) == "" || strings.TrimSpace(key.StepID) == "" || strings.TrimSpace(key.AttemptID) == "" {
		return false, nil
	}
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
 SELECT 1 FROM step_attempts WHERE run_id=? AND step_id=? AND attempt_id=?)`,
		key.RunID, key.StepID, key.AttemptID).Scan(&exists)
	return exists, err
}

// ListRuns returns a consistent, keyset-paginated slice of runs ordered newest-first.
func (s *Store) ListRuns(ctx context.Context, filter HistoryFilter) (HistoryPage, error) {
	beforeRowID, err := parseHistoryCursor(filter.Cursor)
	if err != nil {
		return HistoryPage{}, err
	}
	afterTS, err := normalizeFilterTime(filter.After)
	if err != nil {
		return HistoryPage{}, err
	}
	beforeTS, err := normalizeFilterTime(filter.Before)
	if err != nil {
		return HistoryPage{}, err
	}
	if afterTS != "" && beforeTS != "" && afterTS > beforeTS {
		return HistoryPage{}, ErrInvalidFilter
	}
	for _, st := range filter.Statuses {
		if !validRunStatusFilter(st) {
			return HistoryPage{}, ErrInvalidFilter
		}
	}
	if filter.Tests != "" && filter.Tests != "exclude" && filter.Tests != "only" {
		return HistoryPage{}, ErrInvalidFilter
	}
	limit := filter.Limit
	if limit <= 0 {
		limit = defaultHistoryLimit
	}
	if limit > maxHistoryLimit {
		limit = maxHistoryLimit
	}
	queryLower := strings.ToLower(strings.TrimSpace(filter.Query))

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return HistoryPage{}, err
	}
	defer tx.Rollback()

	var where []string
	var args []any
	if beforeRowID > 0 {
		where = append(where, "r.rowid < ?")
		args = append(args, beforeRowID)
	}
	if filter.ProjectID != "" {
		where = append(where, "coalesce(s.project_id,'') = ?")
		args = append(args, filter.ProjectID)
	}
	if filter.WorkflowID != "" {
		where = append(where, "v.workflow_id = ?")
		args = append(args, filter.WorkflowID)
	}
	switch filter.Tests {
	case "exclude":
		where = append(where, "coalesce(json_extract(s.frozen_json,'$.Test.Step'),'') = ''")
	case "only":
		where = append(where, "coalesce(json_extract(s.frozen_json,'$.Test.Step'),'') <> ''")
	}
	if len(filter.Statuses) > 0 {
		placeholders := make([]string, len(filter.Statuses))
		for i, st := range filter.Statuses {
			placeholders[i] = "?"
			args = append(args, st)
		}
		where = append(where, "r.status IN ("+strings.Join(placeholders, ",")+")")
	}
	if afterTS != "" {
		where = append(where, "coalesce((SELECT e.recorded_at FROM run_events e WHERE e.run_id=r.run_id AND e.sequence=1),'') >= ?")
		args = append(args, afterTS)
	}
	if beforeTS != "" {
		where = append(where, "coalesce((SELECT e.recorded_at FROM run_events e WHERE e.run_id=r.run_id AND e.sequence=1),'') <= ?")
		args = append(args, beforeTS)
	}
	if filter.PendingDecisionOnly {
		where = append(where, `(
 EXISTS(SELECT 1 FROM approvals a JOIN active_gates g ON g.run_id=a.run_id AND g.step_id=a.step_id AND g.target=a.target AND g.last_sequence=a.sequence
  WHERE a.run_id=r.run_id AND a.decision='pending' AND a.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER))
 OR EXISTS(SELECT 1 FROM permission_requests pr JOIN decision_runs dr ON dr.run_id=pr.run_id
  JOIN step_runs sr ON sr.run_id=dr.run_id AND sr.position=dr.next_step
  JOIN step_attempts sa ON sa.run_id=dr.run_id AND sa.step_id=sr.step_id AND sa.attempt_id=pr.attempt_id
  WHERE pr.run_id=r.run_id AND pr.decision='pending' AND pr.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER)
  AND sr.kind='agent' AND dr.status='running' AND sr.status='running' AND sa.status='running')
 OR EXISTS(SELECT 1 FROM agent_questions aq JOIN decision_runs dr ON dr.run_id=aq.run_id
  JOIN step_runs sr ON sr.run_id=dr.run_id AND sr.position=dr.next_step
  JOIN step_attempts sa ON sa.run_id=dr.run_id AND sa.step_id=sr.step_id AND sa.attempt_id=aq.attempt_id
  WHERE aq.run_id=r.run_id AND aq.state='pending' AND aq.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER)
  AND sr.kind='agent' AND dr.status='running' AND sr.status='running' AND sa.status='running')
)`)
	}

	const searchable = `SELECT r.rowid, r.run_id, coalesce(s.project_id,''), coalesce(p.config,''),
 v.workflow_id, v.id,
 coalesce((SELECT sr.step_id FROM step_runs sr WHERE sr.run_id=r.run_id AND sr.position=r.next_step),
  coalesce((SELECT sr.step_id FROM step_runs sr WHERE sr.run_id=r.run_id AND sr.status IN ('failed','cancelled','interrupted','awaiting_approval') ORDER BY sr.position DESC LIMIT 1),'')),
 coalesce((SELECT sa.reason FROM step_attempts sa WHERE sa.run_id=r.run_id AND sa.reason<>'' ORDER BY sa.rowid DESC LIMIT 1),''),
 coalesce(json_extract(s.frozen_json,'$.Test.Step'),'')`
	const details = `coalesce(r.parent_id,''), r.status, r.last_sequence,
 (SELECT count(*) FROM step_runs sr WHERE sr.run_id=r.run_id AND sr.kind<>'loop_limit' AND sr.status IN ('completed','skipped')),
 (SELECT count(*) FROM step_runs sr WHERE sr.run_id=r.run_id AND sr.kind<>'loop_limit'),
 coalesce((SELECT e.recorded_at FROM run_events e WHERE e.run_id=r.run_id AND e.sequence=1),''),
 coalesce((SELECT e.recorded_at FROM run_events e WHERE e.run_id=r.run_id AND e.sequence=r.last_sequence),''),
 coalesce((SELECT a.id FROM approvals a JOIN active_gates g ON g.run_id=a.run_id AND g.step_id=a.step_id AND g.target=a.target AND g.last_sequence=a.sequence
  WHERE a.run_id=r.run_id AND a.decision='pending' AND a.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER) ORDER BY a.rowid DESC LIMIT 1),''),
 (SELECT count(*) FROM permission_requests pr JOIN decision_runs dr ON dr.run_id=pr.run_id
  JOIN step_runs sr ON sr.run_id=dr.run_id AND sr.position=dr.next_step
  JOIN step_attempts sa ON sa.run_id=dr.run_id AND sa.step_id=sr.step_id AND sa.attempt_id=pr.attempt_id
  WHERE pr.run_id=r.run_id AND pr.decision='pending' AND pr.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER)
  AND sr.kind='agent' AND dr.status='running' AND sr.status='running' AND sa.status='running'),
 (SELECT count(*) FROM agent_questions aq JOIN decision_runs dr ON dr.run_id=aq.run_id
  JOIN step_runs sr ON sr.run_id=dr.run_id AND sr.position=dr.next_step
  JOIN step_attempts sa ON sa.run_id=dr.run_id AND sa.step_id=sr.step_id AND sa.attempt_id=aq.attempt_id
  WHERE aq.run_id=r.run_id AND aq.state='pending' AND aq.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER)
  AND sr.kind='agent' AND dr.status='running' AND sr.status='running' AND sa.status='running'),
 EXISTS(SELECT 1 FROM step_attempts sa WHERE sa.run_id=r.run_id AND sa.uncertain),
 r.status IN ('paused','failed') AND coalesce((SELECT sa.limit_kind<>'' FROM step_runs sr JOIN step_attempts sa USING(run_id,step_id)
  WHERE sr.run_id=r.run_id AND sr.position=r.next_step ORDER BY sa.rowid DESC LIMIT 1),0)`

	// Keep Unicode matching in Go. Only compute summary counts and decisions for matches.
	sqlQuery := searchable
	var detailStmt *sql.Stmt
	if queryLower == "" {
		sqlQuery += ", " + details
	} else {
		detailStmt, err = tx.PrepareContext(ctx, "SELECT "+details+" FROM workflow_runs r WHERE r.rowid=?")
		if err != nil {
			return HistoryPage{}, err
		}
		defer detailStmt.Close()
	}
	sqlQuery += `
FROM workflow_runs r
JOIN run_snapshots s USING(run_id)
JOIN workflow_versions v ON v.id=s.workflow_version_id
LEFT JOIN projects p ON p.id=s.project_id`

	if len(where) > 0 {
		sqlQuery += " WHERE " + strings.Join(where, " AND ")
	}
	sqlQuery += " ORDER BY r.rowid DESC"
	if queryLower == "" {
		sqlQuery += " LIMIT ?"
		args = append(args, limit+1)
	}

	rows, err := tx.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return HistoryPage{}, err
	}
	defer rows.Close()

	versions := make(map[string]versionNames)
	projectNames := make(map[string]string)

	type rowItem struct {
		rowID   int64
		summary RunSummary
	}
	collected := make([]rowItem, 0, limit+1)
	for rows.Next() {
		var rowID int64
		var projectConfig string
		var item RunSummary
		fields := []any{&rowID, &item.RunID, &item.ProjectID, &projectConfig,
			&item.WorkflowID, &item.WorkflowVersionID, &item.CurrentStepID, &item.FailureReason, &item.TestStep}
		extra := []any{&item.ParentRunID, &item.Status, &item.LastSequence,
			&item.CompletedSteps, &item.TotalSteps, &item.StartedAt, &item.UpdatedAt,
			&item.PendingApprovalID, &item.PendingPermissionCount, &item.PendingQuestionCount, &item.Uncertain, &item.UsageLimit,
		}
		if detailStmt == nil {
			fields = append(fields, extra...)
		}
		if err := rows.Scan(fields...); err != nil {
			return HistoryPage{}, err
		}
		if item.ProjectID != "" {
			if name, ok := projectNames[item.ProjectID]; ok {
				item.ProjectName = name
			} else {
				var p Project
				if projectConfig != "" && json.Unmarshal([]byte(projectConfig), &p) == nil {
					item.ProjectName = p.Name
				}
				projectNames[item.ProjectID] = item.ProjectName
			}
		}
		version, ok := versions[item.WorkflowVersionID]
		if !ok {
			version, err = loadVersionNames(ctx, tx, item.WorkflowVersionID)
			if err != nil {
				return HistoryPage{}, err
			}
			versions[item.WorkflowVersionID] = version
		}
		item.WorkflowName = version.workflow
		if item.TestStep == "" {
			if name := StepName(version.steps, item.CurrentStepID); name != item.CurrentStepID {
				item.CurrentStepName = name
			}
		}

		if detailStmt != nil {
			if !matchesRunQuery(item, queryLower) {
				continue
			}
			if len(collected) < limit {
				if err := detailStmt.QueryRowContext(ctx, rowID).Scan(extra...); err != nil {
					return HistoryPage{}, err
				}
			}
		}
		collected = append(collected, rowItem{rowID: rowID, summary: item})
		if len(collected) > limit {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return HistoryPage{}, err
	}

	hasMore := false
	if len(collected) > limit {
		hasMore = true
		collected = collected[:limit]
	}
	items := make([]RunSummary, len(collected))
	for i, c := range collected {
		items[i] = c.summary
	}
	nextCursor := ""
	if hasMore && len(collected) > 0 {
		nextCursor = formatHistoryCursor(collected[len(collected)-1].rowID)
	}
	return HistoryPage{
		Items:      items,
		NextCursor: nextCursor,
		HasMore:    hasMore,
	}, nil
}

type versionNames struct {
	workflow string
	steps    []StepDetail // Only for a workflow with loops.
}

func loadVersionNames(ctx context.Context, tx *sql.Tx, versionID string) (versionNames, error) {
	var raw []byte
	if err := tx.QueryRowContext(ctx, "SELECT definition_yaml FROM workflow_versions WHERE id=?", versionID).Scan(&raw); err != nil {
		return versionNames{}, err
	}
	def, err := workflow.Parse(bytes.NewReader(raw))
	if err != nil {
		return versionNames{}, err
	}
	names := versionNames{workflow: def.Name}
	// A definition that cannot be expanded must not fail the list: it shows IDs.
	if len(def.Loops) > 0 {
		if expanded, err := workflow.Expand(def); err == nil {
			names.steps = OriginSteps(expanded)
		}
	}
	return names, nil
}

// OriginSteps is what StepName needs of an expanded definition.
func OriginSteps(d workflow.Definition) []StepDetail {
	var steps []StepDetail
	for _, o := range d.Origins() {
		steps = append(steps, StepDetail{StepID: o.ID, SourceID: o.SourceID, Loop: o.Loop, Round: o.Round, Limit: o.Limit})
	}
	return steps
}

// StepName reads a step of a loop run as the monitor does. Any other ID stays.
func StepName(steps []StepDetail, id string) string {
	for _, step := range steps {
		if step.StepID != id {
			continue
		}
		if step.Limit {
			return step.Loop + " result"
		}
		if step.Loop != "" {
			return fmt.Sprintf("%s · round %d", step.SourceID, step.Round)
		}
		break
	}
	return id
}

func matchesRunQuery(item RunSummary, queryLower string) bool {
	return strings.Contains(strings.ToLower(item.RunID), queryLower) ||
		strings.Contains(strings.ToLower(item.WorkflowID), queryLower) ||
		strings.Contains(strings.ToLower(item.WorkflowName), queryLower) ||
		strings.Contains(strings.ToLower(item.ProjectName), queryLower) ||
		strings.Contains(strings.ToLower(item.CurrentStepID), queryLower) ||
		strings.Contains(strings.ToLower(item.TestStep), queryLower) ||
		strings.Contains(strings.ToLower(item.FailureReason), queryLower)
}

// LoadRunDetail reads a consistent snapshot of one run, including its exact
// LastSequence cursor, steps, attempts, artifacts, approvals, and live permissions.
// It returns ErrStale when a stored condition decision cannot be verified.
func (s *Store) LoadRunDetail(ctx context.Context, runID string) (RunDetail, error) {
	if strings.TrimSpace(runID) == "" {
		return RunDetail{}, ErrInvalidFilter
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return RunDetail{}, err
	}
	defer tx.Rollback()

	var detail RunDetail
	var projectConfig string
	err = tx.QueryRowContext(ctx, `SELECT r.run_id, coalesce(r.parent_id,''), coalesce(s.project_id,''), coalesce(p.config,''),
 v.workflow_id, v.id, s.from_step, s.feedback,
 r.status, r.next_step, r.last_sequence,
 coalesce((SELECT e.recorded_at FROM run_events e WHERE e.run_id=r.run_id AND e.sequence=1),''),
 coalesce((SELECT e.recorded_at FROM run_events e WHERE e.run_id=r.run_id AND e.sequence=r.last_sequence),''),
 EXISTS(SELECT 1 FROM step_attempts a WHERE a.run_id=r.run_id AND a.uncertain)
FROM workflow_runs r
JOIN run_snapshots s USING(run_id)
JOIN workflow_versions v ON v.id=s.workflow_version_id
LEFT JOIN projects p ON p.id=s.project_id
WHERE r.run_id=?`, runID).Scan(
		&detail.RunID, &detail.ParentRunID, &detail.ProjectID, &projectConfig,
		&detail.WorkflowID, &detail.WorkflowVersionID,
		&detail.FromStep, &detail.Feedback,
		&detail.Status, &detail.NextStep, &detail.LastSequence,
		&detail.StartedAt, &detail.UpdatedAt, &detail.Uncertain,
	)
	if err != nil {
		return RunDetail{}, err
	}

	if projectConfig != "" {
		var proj Project
		if json.Unmarshal([]byte(projectConfig), &proj) == nil {
			detail.ProjectName = proj.Name
		}
	}
	run, err := loadRunSteps(ctx, tx, runID)
	if err != nil {
		return RunDetail{}, err
	}
	def := run.Version.Definition
	detail.WorkflowName = def.Name
	if run.Frozen.Test != nil {
		detail.TestStep = run.Frozen.Test.Step
	}
	detail.Inputs = run.Frozen.Inputs
	if detail.Inputs == nil {
		detail.Inputs = map[string]string{}
	}
	if wt := run.Frozen.Worktree; wt != nil {
		detail.Worktree = &WorktreeSummary{Folder: wt.Root, Branch: wt.Branch, Base: wt.Base}
	}
	if detail.Commits, err = listRunCommits(ctx, tx, runID); err != nil {
		return RunDetail{}, err
	}
	if detail.Pushes, err = listRunPushes(ctx, tx, runID); err != nil {
		return RunDetail{}, err
	}

	stepDefByID := make(map[string]workflow.Step, len(def.Steps))
	for _, st := range def.Steps {
		stepDefByID[st.ID] = st
	}

	reused, err := loadSources(ctx, tx, runID)
	if err != nil {
		return RunDetail{}, err
	}

	allArtifacts, err := readArtifacts(ctx, tx, runID)
	if err != nil {
		return RunDetail{}, err
	}
	artifactsByAttempt := make(map[executor.AttemptKey][]ArtifactSummary)
	for _, m := range allArtifacts {
		artifactsByAttempt[m.Key] = append(artifactsByAttempt[m.Key], artifactSummaryFromMeta(m))
	}

	type attemptTimes struct {
		startedAt  string
		finishedAt string
	}
	timeByAttempt := make(map[executor.AttemptKey]attemptTimes)
	eventRows, err := tx.QueryContext(ctx, `SELECT step_id, attempt_id, status, recorded_at
 FROM run_events WHERE run_id=? AND step_id IS NOT NULL AND attempt_id IS NOT NULL ORDER BY sequence`, runID)
	if err != nil {
		return RunDetail{}, err
	}
	for eventRows.Next() {
		var stepID, attemptID, recordedAt string
		var status Status
		if err := eventRows.Scan(&stepID, &attemptID, &status, &recordedAt); err != nil {
			eventRows.Close()
			return RunDetail{}, err
		}
		k := executor.AttemptKey{RunID: runID, StepID: stepID, AttemptID: attemptID}
		t := timeByAttempt[k]
		if t.startedAt == "" {
			t.startedAt = recordedAt
		}
		if status != Running {
			t.finishedAt = recordedAt
		}
		timeByAttempt[k] = t
	}
	if err := eventRows.Err(); err != nil {
		eventRows.Close()
		return RunDetail{}, err
	}
	eventRows.Close()

	stepRows, err := tx.QueryContext(ctx, `SELECT s.step_id, s.position, s.kind, s.disabled, s.status,
 coalesce(a.attempt_id,''), coalesce(a.status,''), coalesce(a.reason,''), coalesce(a.uncertain,0),
 coalesce(a.limit_kind,''), coalesce(a.limit_resets_ms,0), coalesce(a.limit_changed_workspace,0),
 coalesce(a.session_id,''), coalesce(a.continued_run_id,''), coalesce(a.continued_step_id,''), coalesce(a.continued_attempt_id,'')
FROM step_runs s LEFT JOIN step_attempts a USING(run_id,step_id)
WHERE s.run_id=? ORDER BY s.position, a.rowid`, runID)
	if err != nil {
		return RunDetail{}, err
	}
	defer stepRows.Close()

	detail.Steps = []StepDetail{}
	var latest UsageLimit // Of the last attempt of the current step.
	for stepRows.Next() {
		var stepID, kind string
		var pos int
		var disabled bool
		var stepStatus Status
		var attemptID, reason string
		var attemptStatus Status
		var uncertain bool
		var limit UsageLimit
		var sessionID, cRun, cStep, cAttempt string
		if err := stepRows.Scan(&stepID, &pos, &kind, &disabled, &stepStatus, &attemptID, &attemptStatus, &reason, &uncertain,
			&limit.Kind, &limit.ResetsMS, &limit.ChangedWorkspace,
			&sessionID, &cRun, &cStep, &cAttempt); err != nil {
			return RunDetail{}, err
		}
		if len(detail.Steps) == 0 || detail.Steps[len(detail.Steps)-1].StepID != stepID {
			sd := StepDetail{
				StepID:   stepID,
				Position: pos,
				Kind:     kind,
				Disabled: disabled,
				Status:   stepStatus,
				Attempts: []AttemptDetail{},
			}
			if defStep, ok := stepDefByID[stepID]; ok {
				sd.Agent = defStep.Agent
				sd.Profile = defStep.Profile
				sd.Action = defStep.Action
				sd.Target = defStep.Target
			}
			if src, ok := reused[stepID]; ok {
				sd.ReusedFrom = &ReusedAttemptRef{
					RunID:     src.RunID,
					StepID:    src.StepID,
					AttemptID: src.AttemptID,
				}
				if reusedArts := artifactsByAttempt[src]; len(reusedArts) > 0 {
					sd.Artifacts = reusedArts
				}
			}
			detail.Steps = append(detail.Steps, sd)
		}
		if attemptID != "" {
			cur := &detail.Steps[len(detail.Steps)-1]
			k := executor.AttemptKey{RunID: runID, StepID: stepID, AttemptID: attemptID}
			times := timeByAttempt[k]
			arts := artifactsByAttempt[k]
			if arts == nil {
				arts = []ArtifactSummary{}
			}
			ad := AttemptDetail{
				ID:         attemptID,
				Number:     len(cur.Attempts) + 1,
				Status:     attemptStatus,
				Reason:     reason,
				Uncertain:  uncertain,
				StartedAt:  times.startedAt,
				FinishedAt: times.finishedAt,
				Artifacts:  arts,
			}
			if executor.ValidSessionID(sessionID) {
				ad.SessionID = sessionID
			}
			if cRun != "" && cStep != "" && cAttempt != "" {
				ad.ContinuedFrom = &ReusedAttemptRef{RunID: cRun, StepID: cStep, AttemptID: cAttempt}
			}
			cur.Attempts = append(cur.Attempts, ad)
			if pos == detail.NextStep {
				limit.StepID, limit.Agent = stepID, cur.Agent
				latest = limit
			}
		}
	}
	if err := stepRows.Err(); err != nil {
		return RunDetail{}, err
	}
	if latest.Kind != "" && (detail.Status == Paused || detail.Status == Failed) {
		detail.UsageLimit = &latest
	}

	stored := make([]StepRun, len(detail.Steps))
	for i, step := range detail.Steps {
		stored[i] = StepRun{StepID: step.StepID, Status: step.Status}
		for _, a := range step.Attempts {
			stored[i].Attempts = append(stored[i].Attempts, Attempt{ID: a.ID, Status: a.Status, Reason: a.Reason})
		}
	}
	conditions, err := loadConditions(ctx, tx, run, stored)
	if err != nil {
		return RunDetail{}, err
	}
	if err := checkLimits(ctx, tx, run, conditions, stored, detail.Status, detail.NextStep); err != nil {
		return RunDetail{}, err
	}
	if detail.Status == Paused && detail.NextStep >= 0 && detail.NextStep < len(def.Steps) && def.Steps[detail.NextStep].Type.LoopLimit() {
		checkpoint := Checkpoint{Run: Run{ID: runID, Steps: stored}, Reused: reused, Artifacts: allArtifacts}
		detail.LimitReached = limitReached(def, checkpoint, def.Steps[detail.NextStep].ID)
	}
	origins := make(map[string]workflow.Origin)
	for _, origin := range def.Origins() {
		origins[origin.ID] = origin
	}
	for i := range detail.Steps {
		step := &detail.Steps[i]
		origin, expanded := origins[step.StepID]
		if expanded {
			step.SourceID, step.Loop, step.Round, step.Limit = origin.SourceID, origin.Loop, origin.Round, origin.Limit
			step.Generated = origin.Generated
		} else {
			step.SourceID = step.StepID
		}
		decision, ok := conditions[step.StepID]
		if !ok {
			continue
		}
		results := make([]StepConditionResult, len(decision.Results))
		for j, result := range decision.Results {
			results[j] = StepConditionResult(result)
		}
		generated := min(origin.Generated, len(results))
		step.GeneratedResults = results[:generated]
		step.ConditionDecision = &StepConditionDecision{Outcome: decision.Outcome, Results: results[generated:]}
		if step.Status == Skipped && decision.Outcome == ConditionOwnFalse {
			for j, result := range decision.Results {
				if !result.Match {
					step.SkipReason = "condition"
					if j < origin.Generated {
						step.SkipReason = "loop_passed"
						step.ConditionDecision = nil
					}
					break
				}
			}
		}
	}

	detail.Approvals, detail.PendingApproval, err = loadRunApprovals(ctx, tx, runID)
	if err != nil {
		return RunDetail{}, err
	}
	detail.PendingPermissions, err = loadRunPendingPermissions(ctx, tx, runID)
	if err != nil {
		return RunDetail{}, err
	}
	questionsByAttempt, pendingQuestions, err := loadRunQuestions(ctx, tx, runID)
	if err != nil {
		return RunDetail{}, err
	}
	if len(pendingQuestions) > 0 {
		detail.PendingQuestions = pendingQuestions
	}
	for i := range detail.Steps {
		step := &detail.Steps[i]
		for j := range step.Attempts {
			k := executor.AttemptKey{RunID: runID, StepID: step.StepID, AttemptID: step.Attempts[j].ID}
			if qs := questionsByAttempt[k]; len(qs) > 0 {
				step.Attempts[j].Questions = qs
			}
		}
	}
	return detail, nil
}

func artifactSummaryFromMeta(m artifacts.Metadata) ArtifactSummary {
	return ArtifactSummary{
		RunID:     m.Key.RunID,
		StepID:    m.Key.StepID,
		AttemptID: m.Key.AttemptID,
		Name:      m.Name,
		Source:    string(m.Source),
		Filename:  m.Filename,
		Size:      m.Size,
		SHA256:    hex.EncodeToString(m.SHA256[:]),
	}
}

func loadRunApprovals(ctx context.Context, tx *sql.Tx, runID string) ([]ApprovalSummary, *ApprovalSummary, error) {
	rows, err := tx.QueryContext(ctx, `SELECT a.id, a.step_id, a.target, a.scope, a.expires_ms, a.decision, a.feedback, a.created_ms, coalesce(a.decided_ms,0),
 a.decision='pending' AND a.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER) AND EXISTS (
  SELECT 1 FROM active_gates g WHERE g.run_id=a.run_id AND g.step_id=a.step_id AND g.target=a.target AND g.last_sequence=a.sequence)
FROM approvals a WHERE a.run_id=? ORDER BY a.rowid`, runID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	all := []ApprovalSummary{}
	var pending *ApprovalSummary
	for rows.Next() {
		var a ApprovalSummary
		var scopeRaw []byte
		var livePending bool
		if err := rows.Scan(&a.ID, &a.StepID, &a.Target, &scopeRaw, &a.ExpiresMS, &a.Decision, &a.Feedback, &a.CreatedMS, &a.DecidedMS, &livePending); err != nil {
			return nil, nil, err
		}
		digest := sha256.Sum256(scopeRaw)
		a.EvidenceVersion = hex.EncodeToString(digest[:])
		var scope GateScope
		if json.Unmarshal(scopeRaw, &scope) == nil {
			a.Action = scope.Action
			if len(scope.Evidence) > 0 {
				a.Evidence = make([]ArtifactSummary, 0, len(scope.Evidence))
				for _, m := range scope.Evidence {
					a.Evidence = append(a.Evidence, artifactSummaryFromMeta(m))
				}
			}
		}
		all = append(all, a)
		if livePending {
			copyApproval := a
			pending = &copyApproval
		}
	}
	return all, pending, rows.Err()
}

func loadRunPendingPermissions(ctx context.Context, tx *sql.Tx, runID string) ([]PermissionSummary, error) {
	rows, err := tx.QueryContext(ctx, `SELECT pr.id, pr.step_id, pr.attempt_id, pr.provider, pr.request_id, pr.expires_ms, pr.created_ms
FROM permission_requests pr
JOIN decision_runs dr ON dr.run_id=pr.run_id
JOIN step_runs sr ON sr.run_id=dr.run_id AND sr.position=dr.next_step AND sr.step_id=pr.step_id
JOIN step_attempts sa ON sa.run_id=dr.run_id AND sa.step_id=sr.step_id AND sa.attempt_id=pr.attempt_id
WHERE pr.run_id=? AND pr.decision='pending' AND pr.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER)
 AND sr.kind='agent' AND dr.status='running' AND sr.status='running' AND sa.status='running'
 AND sa.rowid=(SELECT max(rowid) FROM step_attempts WHERE run_id=dr.run_id AND step_id=sr.step_id)
ORDER BY pr.created_ms, pr.id`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := []PermissionSummary{}
	for rows.Next() {
		var p PermissionSummary
		if err := rows.Scan(&p.ID, &p.StepID, &p.AttemptID, &p.Provider, &p.RequestID, &p.ExpiresMS, &p.CreatedMS); err != nil {
			return nil, err
		}
		list = append(list, p)
	}
	return list, rows.Err()
}

func loadRunQuestions(ctx context.Context, tx *sql.Tx, runID string) (map[executor.AttemptKey][]QuestionSummary, []QuestionSummary, error) {
	rows, err := tx.QueryContext(ctx, `SELECT q.id, q.step_id, q.attempt_id, q.provider, q.request_id,
 q.questions_json, q.answers_json, q.state, q.created_ms, q.expires_ms, coalesce(q.decided_ms,0),
 q.state='pending' AND q.expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER) AND EXISTS (
  SELECT 1 FROM decision_runs dr
  JOIN step_runs sr ON sr.run_id=dr.run_id AND sr.position=dr.next_step AND sr.step_id=q.step_id
  JOIN step_attempts sa ON sa.run_id=dr.run_id AND sa.step_id=sr.step_id AND sa.attempt_id=q.attempt_id
  WHERE dr.run_id=q.run_id AND sr.kind='agent' AND dr.status='running' AND sr.status='running' AND sa.status='running'
   AND sa.rowid=(SELECT max(rowid) FROM step_attempts WHERE run_id=dr.run_id AND step_id=sr.step_id))
FROM agent_questions q WHERE q.run_id=? ORDER BY q.created_ms, q.id`, runID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()

	byAttempt := make(map[executor.AttemptKey][]QuestionSummary)
	var pending []QuestionSummary
	for rows.Next() {
		var item QuestionSummary
		var qRaw, aRaw string
		var livePending bool
		if err := rows.Scan(&item.ID, &item.StepID, &item.AttemptID, &item.Provider, &item.RequestID,
			&qRaw, &aRaw, &item.State, &item.CreatedMS, &item.ExpiresMS, &item.DecidedMS, &livePending); err != nil {
			return nil, nil, err
		}
		_ = json.Unmarshal([]byte(qRaw), &item.Questions)
		if aRaw != "" {
			_ = json.Unmarshal([]byte(aRaw), &item.Answers)
		}
		k := executor.AttemptKey{RunID: runID, StepID: item.StepID, AttemptID: item.AttemptID}
		byAttempt[k] = append(byAttempt[k], item)
		if livePending {
			pending = append(pending, item)
		}
	}
	return byAttempt, pending, rows.Err()
}
