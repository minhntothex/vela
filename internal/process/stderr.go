package process

import (
	"fmt"
	"strings"
	"sync"
)

const stderrCountLimit = 64 << 10

// StderrSummary keeps counts and at most one short, complete CLI error.
type StderrSummary struct {
	errorLine string
	Bytes     uint64
	Truncated bool // More bytes arrived than the reporting limit.
}

func (s StderrSummary) Text() string {
	if s.Bytes == 0 {
		return ""
	}
	if s.Truncated {
		return fmt.Sprintf("Provider stderr: at least %d bytes discarded (count capped)", s.Bytes)
	}
	return fmt.Sprintf("Provider stderr: %d bytes discarded", s.Bytes)
}

// ReportError never forwards arbitrary logs or a truncated credential.
func (s StderrSummary) ReportError(report func(string)) {
	if report != nil && s.errorLine != "" {
		report(s.errorLine)
	}
}

type stderrCounter struct {
	mu    sync.Mutex
	bytes uint64
	line  []byte
}

// os/exec gives stderr one writer. The owner may read a snapshot even when
// cleanup could not be confirmed and the copier is still draining.
func (c *stderrCounter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.bytes = min(stderrCountLimit+1, c.bytes+uint64(len(p)))
	if c.bytes <= 1024 {
		c.line = append(c.line, p...)
	} else {
		c.line = nil
	}
	return len(p), nil
}

func (c *stderrCounter) summary() StderrSummary {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.bytes
	s := StderrSummary{Bytes: min(n, stderrCountLimit), Truncated: n > stderrCountLimit}
	line := strings.TrimSpace(string(c.line))
	if strings.HasPrefix(strings.ToLower(line), "error:") && !strings.ContainsAny(line, "\r\n") {
		s.errorLine = line
	}
	return s
}
