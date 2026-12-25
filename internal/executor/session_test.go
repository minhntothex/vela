package executor

import (
	"strings"
	"testing"
)

func TestValidSessionID(t *testing.T) {
	for _, id := range []string{
		"a",
		"0",
		"sess-123_ABC",
		"550e8400-e29b-41d4-a716-446655440000",
		strings.Repeat("a", 128),
	} {
		if !ValidSessionID(id) {
			t.Errorf("ValidSessionID(%q) = false, want true", id)
		}
	}
	for _, id := range []string{
		"",
		"-leading-hyphen",
		"_leading-underscore",
		"has space",
		"has\nnewline",
		"has/slash",
		"has.dot",
		"non-ascii-é",
		strings.Repeat("a", 129),
	} {
		if ValidSessionID(id) {
			t.Errorf("ValidSessionID(%q) = true, want false", id)
		}
	}
}
