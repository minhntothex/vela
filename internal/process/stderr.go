package process

import (
	"fmt"
	"sync/atomic"
)

const stderrCountLimit = 64 << 10

// StderrSummary describes discarded stderr without retaining provider text.
type StderrSummary struct {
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

type stderrCounter struct{ bytes atomic.Uint64 }

// os/exec gives stderr one writer. The owner may read a snapshot even when
// cleanup could not be confirmed and the copier is still draining.
func (c *stderrCounter) Write(p []byte) (int, error) {
	c.bytes.Store(min(stderrCountLimit+1, c.bytes.Load()+uint64(len(p))))
	return len(p), nil
}

func (c *stderrCounter) summary() StderrSummary {
	n := c.bytes.Load()
	return StderrSummary{Bytes: min(n, stderrCountLimit), Truncated: n > stderrCountLimit}
}
