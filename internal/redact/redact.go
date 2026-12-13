// Package redact masks known secret values before display, persistence or export.
package redact

import "strings"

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
