package app

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/events"
	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/redact"
	"github.com/minhntothex/vela/internal/storage"
)

const maxQuestionAnswerBytes = 4 << 10

// questionExpiry is how long an agent question waits for an answer. Tests shorten it.
var questionExpiry = 30 * time.Minute

type QuestionInteraction struct {
	ID          string              `json:"id"`
	StepID      string              `json:"stepId"`
	AttemptID   string              `json:"attemptId"`
	Provider    string              `json:"provider"`
	RequestID   string              `json:"requestId"`
	Questions   []executor.Question `json:"questions"`
	ExpiresMS   int64               `json:"expiresMs"`
	Interactive bool                `json:"interactive"`
}

type AnswerQuestionRequest struct {
	RunID      string   `json:"runId"`
	QuestionID string   `json:"questionId"`
	Answers    []string `json:"answers"`
}

type liveQuestionEntry struct {
	runID     string
	rec       storage.QuestionRecord
	questions []executor.Question
	deliver   func([]string)
}

func redactQuestions(qs []executor.Question, secrets []string) []executor.Question {
	out := make([]executor.Question, len(qs))
	for i, q := range qs {
		item := executor.Question{
			Question:    redact.Text(q.Question, secrets...),
			Header:      redact.Text(q.Header, secrets...),
			MultiSelect: q.MultiSelect,
		}
		if len(q.Options) > 0 {
			item.Options = make([]executor.QuestionOption, len(q.Options))
			for j, opt := range q.Options {
				item.Options[j] = executor.QuestionOption{
					Label:       redact.Text(opt.Label, secrets...),
					Description: redact.Text(opt.Description, secrets...),
				}
			}
		}
		out[i] = item
	}
	return out
}

func (r *Runs) publishQuestionEvent(ctx context.Context, runID string) {
	if r.hub == nil {
		return
	}
	cp, err := r.m.db.LoadCheckpoint(ctx, runID)
	if err != nil {
		return
	}
	r.hub.PublishEvent(events.RunEvent{
		RunID:    runID,
		Sequence: cp.LastSequence,
		Status:   string(cp.Status),
	})
}

func (r *Runs) askQuestion(ctx context.Context, key executor.AttemptKey, provider string, inquiry executor.Inquiry) ([]string, error) {
	redacted := redactQuestions(inquiry.Questions, r.m.secrets)
	until := time.Now().Add(questionExpiry)
	rec, err := r.m.db.OpenQuestion(ctx, key, provider, inquiry.RequestID, redacted, until)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, executor.ErrUnanswered
	}
	answerCh := make(chan []string, 1)
	r.mu.Lock()
	if r.liveQuestions == nil {
		r.liveQuestions = make(map[string]*liveQuestionEntry)
	}
	r.liveQuestions[rec.ID] = &liveQuestionEntry{
		runID:     key.RunID,
		rec:       rec,
		questions: redacted,
		deliver: func(answers []string) {
			answerCh <- answers
		},
	}
	r.mu.Unlock()
	unregister := func() {
		r.mu.Lock()
		delete(r.liveQuestions, rec.ID)
		r.mu.Unlock()
	}
	defer unregister()

	r.publishQuestionEvent(ctx, key.RunID)

	timer := time.NewTimer(time.Until(until))
	defer timer.Stop()
	select {
	case answers := <-answerCh:
		return answers, nil
	case <-ctx.Done():
		unregister()
		bgCtx := context.WithoutCancel(ctx)
		_ = r.m.db.CloseQuestion(bgCtx, rec)
		r.publishQuestionEvent(bgCtx, key.RunID)
		return nil, ctx.Err()
	case <-timer.C:
		unregister()
		bgCtx := context.WithoutCancel(ctx)
		if err := r.m.db.ExpireQuestion(bgCtx, rec); errors.Is(err, storage.ErrStale) {
			// An answer or a cancel was stored just before.
			select {
			case answers := <-answerCh:
				return answers, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		r.publishQuestionEvent(bgCtx, key.RunID)
		return nil, executor.ErrUnanswered
	}
}

// QuestionInteractions reports pending agent questions for a run and whether
// this process can still deliver an answer.
func (r *Runs) QuestionInteractions(ctx context.Context, runID string) ([]QuestionInteraction, error) {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return nil, errInvalid
	}
	detail, err := r.m.db.LoadRunDetail(ctx, runID)
	if err != nil {
		return nil, mapSafeError(err, errStore)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]QuestionInteraction, 0, len(detail.PendingQuestions))
	for _, q := range detail.PendingQuestions {
		entry := r.liveQuestions[q.ID]
		out = append(out, QuestionInteraction{
			ID:          q.ID,
			StepID:      q.StepID,
			AttemptID:   q.AttemptID,
			Provider:    q.Provider,
			RequestID:   q.RequestID,
			Questions:   redactQuestions(q.Questions, r.m.secrets),
			ExpiresMS:   q.ExpiresMS,
			Interactive: entry != nil && entry.runID == runID,
		})
	}
	return out, nil
}

// AnswerQuestion validates, persists, and delivers answers for a pending agent question.
func (r *Runs) AnswerQuestion(ctx context.Context, req AnswerQuestionRequest) error {
	runID := strings.TrimSpace(req.RunID)
	questionID := strings.TrimSpace(req.QuestionID)
	if runID == "" || questionID == "" {
		return errInvalid
	}
	r.mu.Lock()
	entry := r.liveQuestions[questionID]
	r.mu.Unlock()
	if entry == nil || entry.runID != runID {
		return errUnsupportedInteraction
	}
	if len(req.Answers) != len(entry.questions) {
		return errInvalid
	}
	for _, ans := range req.Answers {
		if strings.TrimSpace(ans) == "" || len(ans) > maxQuestionAnswerBytes || !utf8.ValidString(ans) || strings.IndexByte(ans, 0) >= 0 {
			return errInvalid
		}
		if !r.m.public(ans) {
			return errors.New("Remove credentials from the answer.")
		}
	}

	// The conditional update lets only one answer through, and it must reach the
	// agent even if the window that sent it goes away.
	if err := r.m.db.AnswerQuestion(context.WithoutCancel(ctx), entry.rec, req.Answers); err != nil {
		return errControlStale
	}
	r.publishQuestionEvent(context.WithoutCancel(ctx), runID)
	if entry.deliver != nil {
		entry.deliver(req.Answers)
	}
	return nil
}
