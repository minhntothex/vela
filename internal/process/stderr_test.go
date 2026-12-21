package process

import (
	"strings"
	"testing"
)

func TestStderrErrorLine(t *testing.T) {
	for _, tc := range []struct{ line, want string }{
		{"Error: unsupported model\n", "Error: unsupported model"},
		{"error: first\nprivate", ""},
		{"Error: " + strings.Repeat("x", 1025), ""},
		{"debug: private", ""},
	} {
		var counter stderrCounter
		counter.Write([]byte(tc.line[:3]))
		counter.Write([]byte(tc.line[3:]))
		summary := counter.summary()
		var got string
		summary.ReportError(func(s string) { got = s })
		if got != tc.want || summary.Bytes != uint64(len(tc.line)) || strings.Contains(summary.Text(), tc.line) {
			t.Fatal(got, summary.Text())
		}
	}
}
