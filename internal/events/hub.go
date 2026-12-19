// Package events provides ordered, batched execution event delivery and replay reconciliation.
package events

import (
	"slices"
	"sync"
	"time"
)

// RunEvent is a durable run, step, or attempt lifecycle transition.
type RunEvent struct {
	RunID      string `json:"runId"`
	Sequence   int64  `json:"sequence"`
	StepID     string `json:"stepId,omitempty"`
	AttemptID  string `json:"attemptId,omitempty"`
	Status     string `json:"status"`
	Reason     string `json:"reason,omitempty"`
	RecordedAt string `json:"recordedAt"`
	Terminal   bool   `json:"terminal,omitempty"`
}

// LogChunk is an incremental redacted log line notification for an active attempt.
type LogChunk struct {
	RunID     string `json:"runId"`
	StepID    string `json:"stepId"`
	AttemptID string `json:"attemptId"`
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp"`
	Stream    string `json:"stream"`
	Text      string `json:"text"`
	Offset    int64  `json:"offset"`
	EndOffset int64  `json:"endOffset"`
	Truncated bool   `json:"truncated,omitempty"`
}

// Batch groups ordered durable events and log chunks for one run.
// When Gap is true, durable events were dropped for a slow subscriber and
// must be recovered from storage via ordered replay.
type Batch struct {
	RunID        string     `json:"runId"`
	Events       []RunEvent `json:"events,omitempty"`
	Logs         []LogChunk `json:"logs,omitempty"`
	Gap          bool       `json:"gap,omitempty"`
	LogsDropped  int        `json:"logsDropped,omitempty"`
	LastSequence int64      `json:"lastSequence,omitempty"`
}

// IsTerminalRunEvent reports whether a lifecycle event ends a run.
// Terminal run events are flushed immediately and never silently evicted.
func IsTerminalRunEvent(stepID, status string) bool {
	if stepID != "" {
		return false
	}
	switch status {
	case "completed", "failed", "cancelled", "interrupted":
		return true
	default:
		return false
	}
}

// HubConfig bounds batching latency and per-subscriber memory.
type HubConfig struct {
	FlushInterval    time.Duration
	MaxBatchItems    int
	MaxPendingEvents int
	MaxPendingLogs   int
	ChannelSize      int
}

func (c HubConfig) normalized() HubConfig {
	if c.FlushInterval <= 0 {
		c.FlushInterval = 25 * time.Millisecond
	}
	if c.MaxBatchItems <= 0 {
		c.MaxBatchItems = 64
	}
	if c.MaxPendingEvents <= 0 {
		c.MaxPendingEvents = 256
	}
	if c.MaxPendingLogs <= 0 {
		c.MaxPendingLogs = 512
	}
	if c.ChannelSize <= 0 {
		c.ChannelSize = 8
	}
	return c
}

// Hub fans out durable run events and live log chunks without letting a slow
// subscriber stall producers or silently lose terminal run outcomes.
type Hub struct {
	cfg    HubConfig
	mu     sync.RWMutex
	closed bool
	subs   map[*Subscription]struct{}
	wg     sync.WaitGroup
}

func NewHub(cfg HubConfig) *Hub {
	return &Hub{
		cfg:  cfg.normalized(),
		subs: make(map[*Subscription]struct{}),
	}
}

// Subscribe registers a subscriber for one runID, or all runs when runID is empty.
func (h *Hub) Subscribe(runID string) *Subscription {
	sub := &Subscription{
		hub:   h,
		runID: runID,
		cfg:   h.cfg,
		runs:  make(map[string]*pendingRun),
		wake:  make(chan struct{}, 1),
		done:  make(chan struct{}),
		out:   make(chan Batch, h.cfg.ChannelSize),
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		close(sub.done)
		close(sub.out)
		return sub
	}
	h.subs[sub] = struct{}{}
	h.wg.Add(1)
	h.mu.Unlock()

	go func() {
		defer h.wg.Done()
		sub.loop()
	}()
	return sub
}

// PublishEvent delivers a committed lifecycle event non-blockingly.
func (h *Hub) PublishEvent(ev RunEvent) {
	if ev.RunID == "" || ev.Sequence <= 0 {
		return
	}
	if !ev.Terminal && IsTerminalRunEvent(ev.StepID, ev.Status) {
		ev.Terminal = true
	}
	h.mu.RLock()
	if h.closed {
		h.mu.RUnlock()
		return
	}
	for sub := range h.subs {
		if sub.runID == "" || sub.runID == ev.RunID {
			sub.enqueueEvent(ev)
		}
	}
	h.mu.RUnlock()
}

// PublishLog delivers an incremental log chunk non-blockingly.
func (h *Hub) PublishLog(chunk LogChunk) {
	if chunk.RunID == "" || chunk.StepID == "" || chunk.AttemptID == "" {
		return
	}
	h.mu.RLock()
	if h.closed {
		h.mu.RUnlock()
		return
	}
	for sub := range h.subs {
		if sub.runID == "" || sub.runID == chunk.RunID {
			sub.enqueueLog(chunk)
		}
	}
	h.mu.RUnlock()
}

// Close shuts down all active subscriptions and waits for delivery goroutines to stop.
func (h *Hub) Close() {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed = true
	subs := make([]*Subscription, 0, len(h.subs))
	for sub := range h.subs {
		subs = append(subs, sub)
	}
	clear(h.subs)
	h.mu.Unlock()

	for _, sub := range subs {
		sub.stop()
	}
	h.wg.Wait()
}

type pendingRun struct {
	events       []RunEvent
	logs         []LogChunk
	terminal     *RunEvent
	gap          bool
	logsDropped  int
	lastSequence int64
}

// Subscription receives ordered, batched notifications for a run or all runs.
type Subscription struct {
	hub   *Hub
	runID string
	cfg   HubConfig

	mu      sync.Mutex
	runs    map[string]*pendingRun
	order   []string
	pending int
	urgent  bool
	stopped bool

	wake chan struct{}
	done chan struct{}
	out  chan Batch
}

// C returns the bounded channel of flushed event batches.
func (s *Subscription) C() <-chan Batch {
	return s.out
}

// Close unsubscribes and stops background delivery.
func (s *Subscription) Close() {
	s.hub.mu.Lock()
	delete(s.hub.subs, s)
	s.hub.mu.Unlock()
	s.stop()
}

func (s *Subscription) stop() {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	s.stopped = true
	close(s.done)
	s.mu.Unlock()
}

func (s *Subscription) runStateLocked(runID string) *pendingRun {
	st, ok := s.runs[runID]
	if !ok {
		st = &pendingRun{}
		s.runs[runID] = st
		s.order = append(s.order, runID)
	}
	return st
}

func (s *Subscription) enqueueEvent(ev RunEvent) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	st := s.runStateLocked(ev.RunID)
	if ev.Sequence > st.lastSequence {
		st.lastSequence = ev.Sequence
	}
	if ev.Terminal {
		copyEv := ev
		st.terminal = &copyEv
		s.urgent = true
	}
	duplicate := false
	for _, existing := range st.events {
		if existing.Sequence == ev.Sequence {
			duplicate = true
			break
		}
	}
	if !duplicate {
		if len(st.events) < s.cfg.MaxPendingEvents {
			st.events = append(st.events, ev)
			s.pending++
		} else {
			st.gap = true
		}
	}
	if s.pending >= s.cfg.MaxBatchItems {
		s.urgent = true
	}
	s.mu.Unlock()
	s.signal()
}

func (s *Subscription) enqueueLog(chunk LogChunk) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	st := s.runStateLocked(chunk.RunID)
	if len(st.logs) < s.cfg.MaxPendingLogs {
		st.logs = append(st.logs, chunk)
		s.pending++
	} else {
		st.logsDropped++
	}
	if s.pending >= s.cfg.MaxBatchItems {
		s.urgent = true
	}
	s.mu.Unlock()
	s.signal()
}

func (s *Subscription) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *Subscription) takeBatches() []Batch {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.order) == 0 {
		return nil
	}
	batches := make([]Batch, 0, len(s.order))
	for _, runID := range s.order {
		st := s.runs[runID]
		if st == nil {
			continue
		}
		if len(st.events) > 1 {
			slices.SortFunc(st.events, func(a, b RunEvent) int {
				if a.Sequence < b.Sequence {
					return -1
				}
				if a.Sequence > b.Sequence {
					return 1
				}
				return 0
			})
		}
		if st.terminal != nil {
			found := false
			for _, ev := range st.events {
				if ev.Sequence == st.terminal.Sequence {
					found = true
					break
				}
			}
			if !found {
				st.events = append(st.events, *st.terminal)
				if len(st.events) > 1 {
					slices.SortFunc(st.events, func(a, b RunEvent) int {
						if a.Sequence < b.Sequence {
							return -1
						}
						if a.Sequence > b.Sequence {
							return 1
						}
						return 0
					})
				}
			}
		}
		if len(st.events) == 0 && len(st.logs) == 0 && !st.gap && st.logsDropped == 0 {
			continue
		}
		batches = append(batches, Batch{
			RunID:        runID,
			Events:       st.events,
			Logs:         st.logs,
			Gap:          st.gap,
			LogsDropped:  st.logsDropped,
			LastSequence: st.lastSequence,
		})
	}
	clear(s.runs)
	s.order = s.order[:0]
	s.pending = 0
	s.urgent = false
	return batches
}

func (s *Subscription) readyState() (hasData bool, urgent bool) {
	s.mu.Lock()
	hasData = len(s.order) > 0
	urgent = s.urgent
	s.mu.Unlock()
	return hasData, urgent
}

func (s *Subscription) loop() {
	defer close(s.out)
	var timer *time.Timer
	var timerCh <-chan time.Time
	stopTimer := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
			timerCh = nil
		}
	}
	defer stopTimer()

	flush := func() bool {
		stopTimer()
		batches := s.takeBatches()
		for _, batch := range batches {
			select {
			case s.out <- batch:
			case <-s.done:
				return false
			}
		}
		return true
	}

	for {
		hasData, urgent := s.readyState()
		if hasData && urgent {
			if !flush() {
				return
			}
			continue
		}
		if hasData && timer == nil {
			timer = time.NewTimer(s.cfg.FlushInterval)
			timerCh = timer.C
		}
		select {
		case <-s.done:
			return
		case <-s.wake:
		case <-timerCh:
			if !flush() {
				return
			}
		}
	}
}
