package storage

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"strings"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

// QuestionRecord identifies one inbound agent question batch.
type QuestionRecord struct {
	ID        string
	Key       executor.AttemptKey
	Provider  string
	RequestID string
	ExpiresMS int64
}

func (s *Store) OpenQuestion(ctx context.Context, key executor.AttemptKey, provider, requestID string, questions []executor.Question, expires time.Time) (QuestionRecord, error) {
	if strings.TrimSpace(requestID) == "" || strings.TrimSpace(key.AttemptID) == "" || len(questions) == 0 {
		return QuestionRecord{}, ErrStale
	}
	snap, err := s.LoadRunSnapshot(ctx, key.RunID)
	if err != nil {
		return QuestionRecord{}, err
	}
	matched := false
	for _, step := range snap.Version.Definition.Steps {
		if step.ID == key.StepID && step.Agent != "" && step.Agent == provider && step.Questions {
			matched = true
			break
		}
	}
	if !matched {
		return QuestionRecord{}, ErrStale
	}
	rawQuestions, err := json.Marshal(questions)
	if err != nil {
		return QuestionRecord{}, err
	}
	q := QuestionRecord{
		ID:        rand.Text(),
		Key:       key,
		Provider:  provider,
		RequestID: requestID,
		ExpiresMS: expires.UnixMilli(),
	}
	err = oneRequest(s.db.ExecContext(ctx, `INSERT INTO agent_questions
 (id,run_id,step_id,attempt_id,provider,request_id,questions_json,created_ms,expires_ms)
 SELECT ?,?,?,?,?,?,?,CAST(unixepoch('subsec')*1000 AS INTEGER),?
 WHERE ?>CAST(unixepoch('subsec')*1000 AS INTEGER) AND `+activeAgent+` ON CONFLICT DO NOTHING`,
		q.ID, key.RunID, key.StepID, key.AttemptID, provider, requestID, string(rawQuestions),
		q.ExpiresMS, q.ExpiresMS, key.RunID, key.StepID, key.AttemptID))
	if err != nil {
		return QuestionRecord{}, err
	}
	return q, nil
}

const pendingQuestion = ` WHERE id=? AND run_id=? AND step_id=? AND attempt_id=? AND provider=? AND request_id=? AND state='pending'
 AND expires_ms=? AND expires_ms>CAST(unixepoch('subsec')*1000 AS INTEGER) AND ` + activeAgent

// AnswerQuestion records answers for one live pending question batch.
func (s *Store) AnswerQuestion(ctx context.Context, q QuestionRecord, answers []string) error {
	rawAnswers, err := json.Marshal(answers)
	if err != nil {
		return err
	}
	k := q.Key
	return oneRequest(s.db.ExecContext(ctx, `UPDATE agent_questions SET state='answered',answers_json=?,decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)`+pendingQuestion,
		string(rawAnswers), q.ID, k.RunID, k.StepID, k.AttemptID, q.Provider, q.RequestID, q.ExpiresMS, k.RunID, k.StepID, k.AttemptID))
}

// ExpireQuestion marks a still-pending question batch as expired.
func (s *Store) ExpireQuestion(ctx context.Context, q QuestionRecord) error {
	k := q.Key
	return oneRequest(s.db.ExecContext(ctx, `UPDATE agent_questions SET state='expired',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
 WHERE id=? AND run_id=? AND step_id=? AND attempt_id=? AND provider=? AND request_id=? AND state='pending'`,
		q.ID, k.RunID, k.StepID, k.AttemptID, q.Provider, q.RequestID))
}

// CloseQuestion cancels a still-pending question batch.
func (s *Store) CloseQuestion(ctx context.Context, q QuestionRecord) error {
	k := q.Key
	return oneRequest(s.db.ExecContext(ctx, `UPDATE agent_questions SET state='cancelled',decided_ms=CAST(unixepoch('subsec')*1000 AS INTEGER)
 WHERE id=? AND run_id=? AND step_id=? AND attempt_id=? AND provider=? AND request_id=? AND state='pending'`,
		q.ID, k.RunID, k.StepID, k.AttemptID, q.Provider, q.RequestID))
}
