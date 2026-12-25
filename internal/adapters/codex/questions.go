package codex

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/minhntothex/vela/internal/executor"
)

type askDone struct {
	inq     executor.Inquiry
	answers []string
	err     error
}

type steerState struct {
	reqID  string
	text   string
	turnID string
}

type questionState struct {
	ask               func(context.Context, executor.Inquiry) ([]string, error)
	turnParams        func(text string) map[string]any
	nextID            int
	pendingTurnID     string
	pendingInterrupt  string
	pendingSteer      *steerState
	queuedAnswers     []string
	sawQuestionInTurn bool
	noSteer           bool // The active turn refused an answer.
	turnUserTexts     []string

	inquiries int
	openAsks  int
	askCtx    context.Context
	askCancel context.CancelFunc
	answered  chan askDone

	readMu     sync.Mutex
	readCancel context.CancelFunc
}

func (s *state) nextReqID() int {
	id := s.nextID
	s.nextID++
	return id
}

func (s *state) initQuestions(ctx context.Context) {
	s.askCtx, s.askCancel = context.WithCancel(ctx)
	s.answered = make(chan askDone, executor.MaxInquiriesPerAttempt)
}

func (s *state) stopQuestions() {
	if s.askCancel != nil {
		s.askCancel()
	}
}

func (s *state) wakeRead() {
	s.readMu.Lock()
	cancel := s.readCancel
	s.readMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *state) receiveWakeable(waitCtx context.Context) (frame, int, bool, error) {
	if s.openAsks == 0 {
		f, size, err := s.receive(waitCtx)
		return f, size, false, err
	}
	readCtx, cancel := context.WithCancel(waitCtx)
	s.readMu.Lock()
	s.readCancel = cancel
	ready := len(s.answered) > 0
	s.readMu.Unlock()
	if ready {
		cancel()
		s.readMu.Lock()
		s.readCancel = nil
		s.readMu.Unlock()
		return frame{}, 0, true, nil
	}
	f, size, err := s.receive(readCtx)
	wasWoken := err != nil && readCtx.Err() != nil && waitCtx.Err() == nil
	s.readMu.Lock()
	s.readCancel = nil
	s.readMu.Unlock()
	cancel()
	if wasWoken {
		return frame{}, 0, true, nil
	}
	return f, size, false, err
}

func (s *state) startInquiry(inq executor.Inquiry) error {
	s.inquiries++
	if s.inquiries > executor.MaxInquiriesPerAttempt {
		return executor.ErrUnshowableAsk
	}
	if err := executor.ValidateInquiry(inq); err != nil {
		return err
	}
	s.openAsks++
	askCtx := s.askCtx
	askFn := s.ask
	ch := s.answered
	go func() {
		answers, err := askFn(askCtx, inq)
		ch <- askDone{inq: inq, answers: answers, err: err}
		s.wakeRead()
	}()
	return nil
}

func formatAnswers(inq executor.Inquiry, answers []string) string {
	var b strings.Builder
	for i, q := range inq.Questions {
		if i > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString("Question: ")
		b.WriteString(q.Question)
		b.WriteString("\nAnswer: ")
		b.WriteString(answers[i])
	}
	return b.String()
}

func (s *state) handleAskDone(done askDone) (abortReason string) {
	s.openAsks--
	if done.err != nil {
		switch {
		case errors.Is(done.err, executor.ErrUnanswered):
			return executor.Unanswered
		case errors.Is(done.err, executor.ErrUnshowableAsk):
			return executor.UnshowableAsk
		case s.askCtx.Err() != nil:
			return ""
		default:
			return executor.Unanswered
		}
	}
	if len(done.answers) != len(done.inq.Questions) {
		return executor.Unanswered
	}
	s.queuedAnswers = append(s.queuedAnswers, formatAnswers(done.inq, done.answers))
	return ""
}

func (s *state) sendSteerIfReady(ctx context.Context) error {
	if s.turn == "" || s.noSteer || s.pendingSteer != nil || len(s.queuedAnswers) == 0 {
		return nil
	}
	text := s.queuedAnswers[0]
	s.queuedAnswers = s.queuedAnswers[1:]
	id := s.nextReqID()
	params := map[string]any{
		"threadId":       s.thread,
		"expectedTurnId": s.turn,
		"input":          []any{map[string]any{"type": "text", "text": text, "text_elements": []any{}}},
	}
	if err := s.send(ctx, request(id, "turn/steer", params)); err != nil {
		return err
	}
	s.pendingSteer = &steerState{
		reqID:  "n:" + strconv.Itoa(id),
		text:   text,
		turnID: s.turn,
	}
	return nil
}

func (s *state) startNextTurn(ctx context.Context) error {
	text := s.queuedAnswers[0]
	s.queuedAnswers = s.queuedAnswers[1:]
	id := s.nextReqID()
	s.finalID = ""
	s.finalText = ""
	s.sawQuestionInTurn = false
	s.noSteer = false
	s.turnUserTexts = nil
	if err := s.send(ctx, request(id, "turn/start", s.turnParams(text))); err != nil {
		return err
	}
	s.pendingTurnID = "n:" + strconv.Itoa(id)
	return nil
}

func (s *state) reconcileSteerOnTurnEnd() {
	if s.pendingSteer == nil {
		return
	}
	st := s.pendingSteer
	s.pendingSteer = nil
	if !slices.Contains(s.turnUserTexts, st.text) {
		// Cannot confirm the turn took the steer, so send it as a new turn.
		s.queuedAnswers = append([]string{st.text}, s.queuedAnswers...)
	}
}
