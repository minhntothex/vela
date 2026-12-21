// Package redact masks known secret values before display, persistence or export.
package redact

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ProviderError is safe to persist as an attempt reason. The prefix keeps
// provider text distinct from scheduler categories such as "cleanup failed".
type ProviderError struct{ message string }

func (e ProviderError) Error() string { return e.message }

var credential = regexp.MustCompile(`(?i)-----BEGIN .*PRIVATE KEY|\b(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-)[a-z0-9_-]+|\bbearer\s+\S+|(?:api[_-]?key|password|passwd|secret|token|authorization)["']?\s*[:=]|://[^/\s]+:[^/\s]+@`)

func Provider(message string, secrets ...string) ProviderError {
	message = Text(message, secrets...)
	if credential.MatchString(message) {
		return ProviderError{}
	}
	message = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return ' '
		}
		return r
	}, message)
	message = strings.TrimSpace(message)
	if message == "" {
		return ProviderError{}
	}
	message = "Agent: " + message
	if len(message) > 300 {
		end := 297
		for !utf8.RuneStart(message[end]) {
			end--
		}
		message = message[:end] + "..."
	}
	return ProviderError{message}
}

// Text replaces nonempty literal secrets in a complete, unencoded message.
// Redact before splitting a message into chunks or escaping it for output.
func Text(message string, secrets ...string) string {
	var out strings.Builder
	end := 0
	for i := 0; i < len(message); i++ {
		for _, secret := range secrets {
			if len(secret) == 0 || !strings.HasPrefix(message[i:], secret) {
				continue
			}
			// Inspect the original bytes even inside a match so overlapping
			// secrets cannot leave a visible suffix.
			if i >= end {
				out.WriteString(message[end:i])
				out.WriteString("[REDACTED]")
			}
			end = max(end, i+len(secret))
		}
	}
	if end == 0 {
		return message
	}
	out.WriteString(message[end:])
	return out.String()
}
