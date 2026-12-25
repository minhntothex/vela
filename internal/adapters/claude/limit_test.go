package claude

import (
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

const (
	// The clock of these tests, shortly before the captured reset.
	limitNow   = 1798100000
	limitReset = 1798207200

	limitMessage = "You've hit your weekly limit · resets Dec 25 at 9pm (UTC)"
	limitLine    = `{"type":"result","session_id":"s","subtype":"success","is_error":true,"api_error_status":429,"api_error":"usage_limit_reached","api_error_type":"rate_limit_error","api_error_origin":"first_party","terminal_reason":"api_error","stop_reason":"stop_sequence","errors":null,"result":"` + limitMessage + `"}`
	warningLine  = `{"type":"rate_limit_event","session_id":"s","rate_limit_info":{"status":"allowed_warning","resetsAt":1798207200,"rateLimitType":"seven_day","utilization":0.77,"overageStatus":"rejected","isUsingOverage":false,"unifiedWindows":{"five_hour":{"utilization":0.2,"resetsAt":1798180800,"status":"allowed"},"seven_day":{"utilization":0.77,"resetsAt":1798207200,"status":"allowed_warning"}}}}`
)

// Constructed: no rejected event was captured, so only the status is changed.
var rejectedLine = strings.Replace(warningLine, `"allowed_warning"`, `"rejected"`, 1)

func TestUsageLimit(t *testing.T) {
	resetting := func(value string) string {
		return strings.Replace(rejectedLine, `"resetsAt":1798207200`, `"resetsAt":`+value, 1)
	}
	at := func(unix int64) string { return resetting(strconv.FormatInt(unix, 10)) }
	allowed := strings.Replace(warningLine, `"allowed_warning"`, `"allowed"`, 1)
	allowedSooner := strings.Replace(allowed, `"resetsAt":1798207200`, `"resetsAt":1798180800`, 1)
	credits := strings.Replace(strings.Replace(limitLine, "usage_limit_reached", "credits_required", 1), `"api_error_status":429,`, "", 1)
	healthy := `{"type":"result","session_id":"s","subtype":"success","is_error":false,"result":"done"`
	denial := strings.Replace(limitLine, `"errors":null`, `"permission_denials":[{}],"errors":null`, 1)
	usage := executor.UsageLimit{Kind: executor.LimitUsage}
	timed := executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: time.Unix(limitReset, 0)}
	const reported = "Claude Code reported failure"

	for _, tc := range []struct {
		name   string
		lines  []string
		reason string // Empty for a completed turn.
		want   executor.UsageLimit
	}{
		{"with a time", []string{rejectedLine, limitLine}, reported, timed},
		{"the last rejected event, not a later allowed one", []string{at(limitNow + 60), rejectedLine, allowedSooner, limitLine}, reported, timed},
		{"a later rejected event with a malformed time", []string{rejectedLine, resetting(`"soon"`), limitLine}, reported, usage},
		{"without an event", []string{limitLine}, reported, usage},
		{"after a warning only", []string{warningLine, limitLine}, reported, usage},
		{"malformed time", []string{resetting(`"soon"`), limitLine}, reported, usage},
		{"malformed event", []string{`{"type":"rate_limit_event","session_id":"s","rate_limit_info":"rejected"}`, limitLine}, reported, usage},
		{"time in the past", []string{at(limitNow - 1), limitLine}, reported, usage},
		{"time too far ahead", []string{at(limitNow + 32*24*3600), limitLine}, reported, usage},
		{"credits", []string{credits}, reported, executor.UsageLimit{Kind: executor.LimitCredits}},
		{"credits with a time", []string{rejectedLine, credits}, reported,
			executor.UsageLimit{Kind: executor.LimitCredits, ResetsAt: time.Unix(limitReset, 0)}},
		{"allowed, then success", []string{allowed, final}, "", executor.UsageLimit{}},
		{"warning, then success", []string{warningLine, final}, "", executor.UsageLimit{}},
		{"rejected, then success", []string{rejectedLine, final}, "", executor.UsageLimit{}},
		{"allowed, then failure", []string{allowed, failure}, reported, executor.UsageLimit{}},
		{"warning, then failure", []string{warningLine, failure}, reported, executor.UsageLimit{}},
		{"another 429", []string{rejectedLine, strings.Replace(limitLine, "usage_limit_reached", "rate_limit_exceeded", 1)}, reported, executor.UsageLimit{}},
		{"overload", []string{strings.Replace(strings.Replace(limitLine, "429", "529", 1), "usage_limit_reached", "overloaded", 1)}, reported, executor.UsageLimit{}},
		{"limit code with another status", []string{strings.Replace(limitLine, "429", "500", 1)}, reported, executor.UsageLimit{}},
		{"wrong-typed status", []string{rejectedLine, strings.Replace(limitLine, "429", `"429"`, 1)}, reported, executor.UsageLimit{}},
		{"wrong-typed fields on success", []string{healthy + `,"api_error":{},"api_error_status":"none"}`}, "", executor.UsageLimit{}},
		{"denied tool", []string{denied, rejectedLine, limitLine}, permissionDenied, executor.UsageLimit{}},
		{"denial in the result", []string{rejectedLine, denial}, "Claude Code tool permission denied or unanswered", executor.UsageLimit{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Until(time.Unix(limitNow, 0)))
				events, err := record(t, t.Context(), play(new(int), nil, append([]string{initLine}, tc.lines...)...))
				if err != nil {
					t.Fatal(err)
				}
				status := executor.Failed
				if tc.reason == "" {
					status = executor.Completed
				}
				got := terminal(t, events, 0, status)
				if got.Reason != tc.reason || got.UsageLimit != tc.want {
					t.Fatalf("result = %+v, want %q %+v", got, tc.reason, tc.want)
				}
			})
		})
	}
}

// The limit passes the executor, and the provider's text is still reported.
func TestUsageLimitThroughRunAdapter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Unix(limitNow, 0)))
		a := attempt
		a.Workspace = t.TempDir()
		var message string
		a.ProviderError = func(text string) { message = text }
		var got executor.Result
		code := 1
		err := executor.RunAdapter(t.Context(), Adapter{Transport: play(&code, nil, initLine, rejectedLine, limitLine)}, a, func(e executor.Event) {
			if e.Kind == executor.Terminal {
				got = e.Result
			}
		})
		want := executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: time.Unix(limitReset, 0)}
		if err != nil || got.Status != executor.Failed || got.UsageLimit != want || message != limitMessage {
			t.Fatalf("result = %+v, message = %q, err = %v", got, message, err)
		}
	})
}
