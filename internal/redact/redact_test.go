package redact

import "testing"

func TestText(t *testing.T) {
	for _, tc := range []struct {
		name    string
		message string
		secrets []string
		want    string
	}{
		{"no secrets", "public text", nil, "public text"},
		{"empty and absent", "keep this", []string{"", "other"}, "keep this"},
		{"overlap", "before abcdef after", []string{"abc", "bcdef"}, "before [REDACTED] after"},
		{"prefix", "token-long", []string{"token", "token-long"}, "[REDACTED]"},
		{"adjacent", "xyzxyz", []string{"xyz", "xyz"}, "[REDACTED][REDACTED]"},
		{"literal", "Δ a.*$\nβ", []string{"a.*$"}, "Δ [REDACTED]\nβ"},
		{
			"synthetic values",
			"output demo-A\nprompt demo-B\ndiagnostic demo-A\nENV=demo-B",
			[]string{"demo-A", "demo-B"},
			"output [REDACTED]\nprompt [REDACTED]\ndiagnostic [REDACTED]\nENV=[REDACTED]",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Text(tc.message, tc.secrets...); got != tc.want {
				t.Errorf("Text = %q, want %q", got, tc.want)
			}
		})
	}
}
