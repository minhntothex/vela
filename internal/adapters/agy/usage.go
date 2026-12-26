package agy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

const (
	defaultUsageTimeout = 90 * time.Second
	maxUsageOutputBytes = 256 << 10
)

type agyUsageResponse struct {
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				Buckets []struct {
					ID                string   `json:"id"`
					Window            string   `json:"window"`
					RemainingFraction *float64 `json:"remaining_fraction"`
					ResetTime         string   `json:"reset_time"`
					Disabled          bool     `json:"disabled"`
				} `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

func (a Adapter) checkUsageLimit(ctx context.Context, cwd string) (executor.UsageLimit, error) {
	timeout := defaultUsageTimeout
	if a.usageTimeout > 0 {
		timeout = a.usageTimeout
	}
	usageCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	out, err := a.Transport.Usage(usageCtx, cwd)
	if errors.Is(err, executor.ErrCleanup) {
		return executor.UsageLimit{}, executor.ErrCleanup
	}
	if ctx.Err() != nil {
		return executor.UsageLimit{}, ctx.Err()
	}
	if err != nil {
		return executor.UsageLimit{}, nil
	}
	return parseUsageLimit(out, a.Model, time.Now()), nil
}

func parseUsageLimit(raw []byte, model string, now time.Time) executor.UsageLimit {
	var resp agyUsageResponse
	if json.Unmarshal(raw, &resp) != nil {
		return executor.UsageLimit{}
	}
	prefix := "3p-"
	if strings.HasPrefix(strings.ToLower(model), "gemini") {
		prefix = "gemini-"
	}

	emptyCount := 0
	unknownReset := false
	var latest time.Time
	for _, g := range resp.Command.Data.Groups {
		for _, b := range g.Buckets {
			if b.Disabled || b.RemainingFraction == nil || !strings.HasPrefix(b.ID, prefix) {
				continue
			}
			if *b.RemainingFraction > 0 {
				continue
			}
			emptyCount++
			if strings.TrimSpace(b.ResetTime) == "" {
				unknownReset = true
				continue
			}
			parsed, err := time.Parse(time.RFC3339Nano, b.ResetTime)
			if err != nil {
				unknownReset = true
				continue
			}
			rt := executor.ResetTime(parsed.Unix(), now)
			if rt.IsZero() {
				unknownReset = true
				continue
			}
			if rt.After(latest) {
				latest = rt
			}
		}
	}
	if emptyCount == 0 {
		return executor.UsageLimit{}
	}
	if unknownReset {
		latest = time.Time{}
	}
	return executor.UsageLimit{
		Kind:     executor.LimitUsage,
		ResetsAt: latest,
	}
}
