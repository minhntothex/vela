package adapters

import (
	"fmt"
	"strings"
	"unicode"
)

// Visible spells out whatever a question could hide or reorder, as ⟨U+202E⟩:
// controls but the line feed, direction marks, odd spaces, characters without a
// shape and right-to-left letters. The bracket is spelled out too, so a command
// cannot write the notation itself.
func Visible(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r != '⟨' && r != 0x2800 && unicode.IsPrint(r) && !rightToLeft(r) &&
			!unicode.In(r, unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector) {
			b.WriteRune(r)
			continue
		}
		fmt.Fprintf(&b, "⟨U+%04X⟩", r)
	}
	return b.String()
}

// rightToLeft covers the blocks Unicode reserves for right-to-left scripts.
func rightToLeft(r rune) bool {
	return r >= 0x0590 && r <= 0x08FF || r >= 0xFB1D && r <= 0xFDFF || r >= 0xFE70 && r <= 0xFEFF ||
		r >= 0x10800 && r <= 0x10FFF || r >= 0x1E800 && r <= 0x1EFFF
}
