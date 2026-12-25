package codex

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/minhntothex/vela/internal/executor"
)

// The clock of these tests, and two resets ahead of it.
const (
	limitNow   = 1798100000
	sooner     = 1798180715
	later      = 1798546401
	readMethod = "account/rateLimits/read"
)

func failedWith(info string) string {
	return `{"method":"turn/completed","params":{"threadId":"T","turn":{"id":"U","status":"failed","error":{"message":"secret","codexErrorInfo":` + info + `}}}}`
}

func errorNotice(info string, willRetry bool) string {
	return fmt.Sprintf(`{"method":"error","params":{"threadId":"T","turnId":"U","willRetry":%t,"error":{"message":"secret","codexErrorInfo":%s}}}`, willRetry, info)
}

func window(used int, resetsAt any) string {
	return fmt.Sprintf(`{"usedPercent":%d,"windowDurationMins":300,"resetsAt":%v}`, used, resetsAt)
}

func limitsReply(primary, secondary, reached string) string {
	return fmt.Sprintf(`{"id":%d,"result":{"rateLimits":{"limitId":"codex","primary":%s,"secondary":%s,"rateLimitReachedType":%s}}}`,
		limitRequest, primary, secondary, reached)
}

// limited runs one turn and returns its result, the provider's message and
// whether the rate limits were read.
func limited(ctx context.Context, t *testing.T, s *script, frames ...string) (executor.Result, string, bool) {
	t.Helper()
	s.frames = append([]string{initialized, thread, started}, frames...)
	a := attempt(t)
	var message string
	a.ProviderError = func(text string) { message = text }
	events, err := run(ctx, a, s)
	if err != nil || len(events) == 0 || events[len(events)-1].Kind != executor.Terminal {
		t.Fatalf("events = %+v, err = %v", events, err)
	}
	read := slices.ContainsFunc(s.sent, func(f frame) bool { return f.Method != nil && *f.Method == readMethod })
	return events[len(events)-1].Result, message, read
}

func TestUsageLimit(t *testing.T) {
	usage := executor.UsageLimit{Kind: executor.LimitUsage}
	credits := executor.UsageLimit{Kind: executor.LimitCredits}
	until := func(unix int64) executor.UsageLimit {
		return executor.UsageLimit{Kind: executor.LimitUsage, ResetsAt: time.Unix(unix, 0)}
	}
	exhausted := failedWith(`"usageLimitExceeded"`)
	plain := failed // A turn error without codexErrorInfo.
	for _, tc := range []struct {
		name   string
		frames []string
		want   executor.UsageLimit
		read   bool
	}{
		{"primary", []string{exhausted, limitsReply(window(100, sooner), window(59, later), "null")}, until(sooner), true},
		{"secondary", []string{exhausted, limitsReply(window(11, sooner), window(100, later), "null")}, until(later), true},
		{"both", []string{exhausted, limitsReply(window(100, later), window(120, sooner), "null")}, until(later), true},
		{"neither", []string{exhausted, limitsReply(window(11, sooner), window(59, later), "null")}, usage, true},
		{"no windows", []string{exhausted, limitsReply("null", "null", "null")}, usage, true},
		{"missing time", []string{exhausted, limitsReply(window(100, sooner), window(100, "null"), "null")}, usage, true},
		{"malformed time", []string{exhausted, limitsReply(window(100, `"soon"`), "null", "null")}, usage, true},
		{"time in the past", []string{exhausted, limitsReply(window(100, limitNow-1), "null", "null")}, usage, true},
		{"time too far ahead", []string{exhausted, limitsReply(window(100, limitNow+32*24*3600), "null", "null")}, usage, true},
		{"depleted credits", []string{exhausted, limitsReply(window(11, sooner), "null", `"workspace_member_credits_depleted"`)}, credits, true},
		{"read refused", []string{exhausted, fmt.Sprintf(`{"id":%d,"error":{"code":-32603,"message":"other"}}`, limitRequest)}, usage, true},
		{"disconnected", []string{exhausted}, usage, true},
		{"odd reply", []string{exhausted, fmt.Sprintf(`{"id":%d,"result":[]}`, limitRequest)}, usage, true},
		{"other frames before the reply", []string{exhausted, approval,
			`{"method":"account/rateLimits/updated","params":{"rateLimits":{}}}`, errorNotice(`"other"`, false),
			limitsReply(window(100, sooner), "null", "null")}, until(sooner), true},
		// Unlike a denial in Claude Code, a declined approval does not decide the turn.
		{"declined approval, then a limit", []string{approval, exhausted, limitsReply(window(100, sooner), "null", "null")}, until(sooner), true},

		{"spend limit", []string{failedWith(`"projectSpendLimitExceeded"`)}, credits, false},
		{"temporary rate limit", []string{failedWith(`"rateLimitExceeded"`)}, executor.UsageLimit{}, false},
		{"overload", []string{failedWith(`"serverOverloaded"`)}, executor.UsageLimit{}, false},
		{"object code", []string{errorNotice(`"usageLimitExceeded"`, false), failedWith(`{"httpConnectionFailed":{"httpStatusCode":429}}`)}, executor.UsageLimit{}, false},
		{"code from the error notice", []string{errorNotice(`"usageLimitExceeded"`, false), plain, limitsReply(window(100, sooner), "null", "null")}, until(sooner), true},
		{"code from the error notice, null on the turn", []string{errorNotice(`"usageLimitExceeded"`, false), failedWith("null")}, usage, true},
		{"notice that is retried", []string{errorNotice(`"usageLimitExceeded"`, true), plain}, executor.UsageLimit{}, false},
		{"last notice without a retry wins", []string{errorNotice(`"usageLimitExceeded"`, false), errorNotice(`"other"`, false), plain}, executor.UsageLimit{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				time.Sleep(time.Until(time.Unix(limitNow, 0)))
				got, message, read := limited(t.Context(), t, &script{}, tc.frames...)
				want := executor.Result{Status: executor.Failed, Reason: "Codex turn failed", UsageLimit: tc.want}
				if got != want || read != tc.read || message != "secret" {
					t.Fatalf("result = %+v, read = %t, message = %q, want %+v", got, read, message, tc.want)
				}
			})
		})
	}
}

func TestRetriedLimitThenSuccess(t *testing.T) {
	got, _, read := limited(t.Context(), t, &script{}, errorNotice(`"usageLimitExceeded"`, true), final, completed)
	if got.Status != executor.Completed || got.UsageLimit != (executor.UsageLimit{}) || read {
		t.Fatalf("result = %+v, read = %t", got, read)
	}
}

func TestLimitReadWriteFails(t *testing.T) {
	got, message, _ := limited(t.Context(), t, &script{sendErr: readMethod}, failedWith(`"usageLimitExceeded"`))
	if got.UsageLimit != (executor.UsageLimit{Kind: executor.LimitUsage}) || message != "secret" {
		t.Fatalf("result = %+v, message = %q", got, message)
	}
}

func TestLimitReadHangs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		s := &script{beforeRead: func(s *script, ctx context.Context) {
			if len(s.frames) == 0 {
				<-ctx.Done()
			}
		}}
		got, _, read := limited(t.Context(), t, s, failedWith(`"usageLimitExceeded"`))
		if got.Status != executor.Failed || got.UsageLimit != (executor.UsageLimit{Kind: executor.LimitUsage}) ||
			!read || time.Since(start) != limitTimeout || !s.closed {
			t.Fatalf("result = %+v, read = %t, after %v", got, read, time.Since(start))
		}
	})
}

func TestCancelAroundLimitRead(t *testing.T) {
	for _, tc := range []struct {
		name string
		at   int // The frames left when the attempt is canceled.
		read bool
	}{
		{"before the turn ends", 1, false},
		{"during the read", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := false
			s := &script{beforeRead: func(s *script, _ context.Context) {
				if !done && len(s.frames) == tc.at {
					done = true
					cancel()
				}
			}}
			// The reply to the interrupt is left out: the turn has already failed.
			got, _, read := limited(ctx, t, s, failedWith(`"usageLimitExceeded"`))
			if got.Status != executor.Failed || got.UsageLimit != (executor.UsageLimit{Kind: executor.LimitUsage}) || read != tc.read {
				t.Fatalf("result = %+v, read = %t", got, read)
			}
		})
	}
}
