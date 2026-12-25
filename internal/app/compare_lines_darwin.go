package app

import "strings"

// LineOp says which side a block of lines belongs to.
type LineOp string

const (
	LineSame    LineOp = "same"
	LineRemoved LineOp = "removed" // Only in the earlier text.
	LineAdded   LineOp = "added"   // Only in the later text.
)

// LineBlock is a run of lines. Each line keeps its terminator, so that a CRLF or
// a missing final newline is a visible difference.
type LineBlock struct {
	Op    LineOp   `json:"op"`
	Lines []string `json:"lines"`
}

// maxLinePairs bounds the table of the longest common subsequence.
const maxLinePairs = 4_000_000

// diffLines compares two texts line by line. coarse reports that the part
// between the common start and end was too large to compare.
func diffLines(earlier, later string) (blocks []LineBlock, coarse bool) {
	a, b := splitLines(earlier), splitLines(later)
	start := 0
	for start < len(a) && start < len(b) && a[start] == b[start] {
		start++
	}
	end := 0
	for end < len(a)-start && end < len(b)-start && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	blocks = []LineBlock{}
	add := func(op LineOp, lines ...string) {
		if len(lines) == 0 {
			return
		}
		if n := len(blocks); n > 0 && blocks[n-1].Op == op {
			blocks[n-1].Lines = append(blocks[n-1].Lines, lines...)
			return
		}
		blocks = append(blocks, LineBlock{Op: op, Lines: append([]string(nil), lines...)})
	}
	add(LineSame, a[:start]...)
	x, y := a[start:len(a)-end], b[start:len(b)-end]
	switch {
	case len(x) == 0 || len(y) == 0:
		add(LineRemoved, x...)
		add(LineAdded, y...)
	case len(x) > maxLinePairs/len(y):
		coarse = true
		add(LineRemoved, x...)
		add(LineAdded, y...)
	default:
		// common[i*width+j] is the longest common subsequence of x[i:] and y[j:].
		width := len(y) + 1
		common := make([]int32, (len(x)+1)*width)
		for i := len(x) - 1; i >= 0; i-- {
			for j := len(y) - 1; j >= 0; j-- {
				if x[i] == y[j] {
					common[i*width+j] = common[(i+1)*width+j+1] + 1
				} else {
					common[i*width+j] = max(common[(i+1)*width+j], common[i*width+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(x) && j < len(y) {
			switch {
			case x[i] == y[j]:
				add(LineSame, x[i])
				i, j = i+1, j+1
			case common[(i+1)*width+j] >= common[i*width+j+1]:
				add(LineRemoved, x[i])
				i++
			default:
				add(LineAdded, y[j])
				j++
			}
		}
		add(LineRemoved, x[i:]...)
		add(LineAdded, y[j:]...)
	}
	add(LineSame, a[len(a)-end:]...)
	return blocks, coarse
}

func splitLines(text string) []string {
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}
