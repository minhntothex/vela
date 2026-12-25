package app

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestDiffLines(t *testing.T) {
	same := func(lines ...string) LineBlock { return LineBlock{LineSame, lines} }
	removed := func(lines ...string) LineBlock { return LineBlock{LineRemoved, lines} }
	added := func(lines ...string) LineBlock { return LineBlock{LineAdded, lines} }
	for _, test := range []struct {
		earlier, later string
		want           []LineBlock
	}{
		{"", "", []LineBlock{}},
		{"", "a\nb\n", []LineBlock{added("a\n", "b\n")}},
		{"a", "", []LineBlock{removed("a")}},
		{"a\n", "a\n", []LineBlock{same("a\n")}},
		{"a\n", "a", []LineBlock{removed("a\n"), added("a")}},
		{"a\r\nb\n", "a\nb\n", []LineBlock{removed("a\r\n"), added("a\n"), same("b\n")}},
		{"\n\n", "\n", []LineBlock{same("\n"), removed("\n")}},
		{"a\nb\nc\nd\n", "a\nx\nc\nd\ne\n", []LineBlock{same("a\n"), removed("b\n"), added("x\n"), same("c\n", "d\n"), added("e\n")}},
		{"a\nb\nc\n", "b\nc\na\n", []LineBlock{removed("a\n"), same("b\n", "c\n"), added("a\n")}},
	} {
		got, coarse := diffLines(test.earlier, test.later)
		if coarse || !reflect.DeepEqual(got, test.want) {
			t.Errorf("diffLines(%q, %q) = %+v, coarse %v", test.earlier, test.later, got, coarse)
		}
	}
}

func TestDiffLinesFallsBackToTwoBlocks(t *testing.T) {
	// Both middles hold "shared", which only the full comparison finds.
	text := func(side string, n int) string {
		var out strings.Builder
		out.WriteString("head\n" + side + "\n")
		for i := range n - 2 {
			fmt.Fprintf(&out, "%s%d\n", side, i)
			if i == 10 {
				out.WriteString("shared\n")
				i++
			}
		}
		out.WriteString(side + "\ntail\n")
		return out.String()
	}
	count := func(s string) int { return len(splitLines(s)) - 2 }
	for _, test := range []struct {
		n      int
		coarse bool
	}{{1990, false}, {2010, true}} {
		earlier, later := text("a", test.n), text("b", test.n)
		if pairs := count(earlier) * count(later); (pairs > maxLinePairs) != test.coarse {
			t.Fatalf("%d pairs do not test the bound", pairs)
		}
		blocks, coarse := diffLines(earlier, later)
		if coarse != test.coarse || blocks[0].Op != LineSame || blocks[len(blocks)-1].Op != LineSame {
			t.Fatalf("n=%d coarse %v", test.n, coarse)
		}
		if test.coarse && (len(blocks) != 4 || blocks[1].Op != LineRemoved || blocks[2].Op != LineAdded) {
			t.Fatalf("n=%d: %d blocks", test.n, len(blocks))
		}
		if !test.coarse && len(blocks) < 5 {
			t.Fatalf("n=%d: %d blocks", test.n, len(blocks))
		}
		var a, b strings.Builder
		for _, block := range blocks {
			for _, line := range block.Lines {
				if block.Op != LineAdded {
					a.WriteString(line)
				}
				if block.Op != LineRemoved {
					b.WriteString(line)
				}
			}
		}
		if a.String() != earlier || b.String() != later {
			t.Fatalf("n=%d: blocks do not rebuild the texts", test.n)
		}
	}
	// A side that is empty between the common parts needs no table.
	if _, coarse := diffLines("", strings.Repeat("x\n", maxLinePairs/1000)); coarse {
		t.Fatal("one-sided text reported as coarse")
	}
}
