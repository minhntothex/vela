package gitrepo

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"strings"
)

// LineOp says which side a block of lines belongs to.
type LineOp string

const (
	LineSame    LineOp = "same"
	LineRemoved LineOp = "removed"
	LineAdded   LineOp = "added"
)

// Block is a run of lines. Each line keeps its terminator, so that a CRLF or a
// missing final newline is a visible difference.
type Block struct {
	Op    LineOp   `json:"op"`
	Lines []string `json:"lines"`
}

// Hunk is a changed part with the lines around it. A start is the number of the
// first line on that side, or 0 when the side has none.
type Hunk struct {
	OldStart int     `json:"oldStart"`
	NewStart int     `json:"newStart"`
	Blocks   []Block `json:"blocks"`
}

// FileDiff is how one file changed. A binary file has no text.
type FileDiff struct {
	Binary bool   `json:"binary"`
	Hunks  []Hunk `json:"hunks"`
	Hidden int    `json:"hidden"` // Lines of the difference that are left out.
}

const diffLimit = 256 << 10

// Diff is the difference of the file at path between base and tree. A rename is
// named by its new path.
func Diff(ctx context.Context, wt Worktree, base, tree, path string) (FileDiff, error) {
	if !objectID(base) || !objectID(tree) {
		return FileDiff{}, &Error{Kind: ErrArgument}
	}
	if _, err := Check(ctx, wt); err != nil {
		return FileDiff{}, err
	}
	c := call{dir: wt.Root}
	files, err := c.files(ctx, base, tree)
	if err != nil {
		return FileDiff{}, err
	}
	i := slices.IndexFunc(files, func(f File) bool { return f.Path == path })
	if i < 0 {
		return FileDiff{}, &Error{Kind: ErrNoFile}
	}
	file := files[i]
	out := &collector{diff: FileDiff{Binary: file.Binary, Hunks: []Hunk{}}}
	switch {
	case file.Binary || file.oldBlob == file.newBlob:
	case strings.Trim(file.oldBlob, "0") == "":
		err = c.whole(ctx, out, file.newBlob, LineAdded)
	case strings.Trim(file.newBlob, "0") == "":
		err = c.whole(ctx, out, file.oldBlob, LineRemoved)
	default:
		// The flags override the user's diff settings that would change the text.
		split := &splitter{line: func(line []byte, cut bool) { out.patch(line, cut) }}
		c.stdout = split
		_, err = c.git(ctx, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--text", "--unified=3",
			"--inter-hunk-context=0", "--diff-algorithm=myers", file.oldBlob, file.newBlob)
		split.end()
	}
	if err != nil {
		return FileDiff{}, err
	}
	// A hunk whose first line did not fit has nothing to show.
	out.diff.Hunks = slices.DeleteFunc(out.diff.Hunks, func(h Hunk) bool { return len(h.Blocks) == 0 })
	return out.diff, nil
}

// whole shows a file that one side does not have.
func (c call) whole(ctx context.Context, out *collector, blob string, op LineOp) error {
	split := &splitter{line: func(line []byte, cut bool) {
		if len(out.diff.Hunks) == 0 && !out.full {
			start := Hunk{NewStart: 1}
			if op == LineRemoved {
				start = Hunk{OldStart: 1}
			}
			out.diff.Hunks = append(out.diff.Hunks, start)
		}
		out.add(op, line, cut)
	}}
	c.stdout = split
	_, err := c.git(ctx, "cat-file", "blob", blob)
	split.end()
	return err
}

// splitter cuts output into lines, each with its newline, and holds at most one
// line of the limit's length.
type splitter struct {
	line    func(line []byte, cut bool)
	partial []byte
	cut     bool
}

func (s *splitter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n') + 1
		piece := p
		if i > 0 {
			piece = p[:i]
		}
		if len(s.partial)+len(piece) > diffLimit+2 {
			// Keep the first byte: it tells what kind of line this is.
			s.partial, s.cut = append(s.partial, piece...)[:1], true
		} else if !s.cut {
			s.partial = append(s.partial, piece...)
		}
		p = p[len(piece):]
		if i > 0 {
			s.end()
		}
	}
	return n, nil
}

func (s *splitter) end() {
	if len(s.partial) > 0 {
		s.line(s.partial, s.cut)
	}
	s.partial, s.cut = s.partial[:0], false
}

type collector struct {
	diff   FileDiff
	size   int
	full   bool // A line did not fit, so no later line shows either.
	stored bool // Whether the last line was kept.
	inHunk bool
}

// patch reads one line of Git's unified diff.
func (c *collector) patch(line []byte, cut bool) {
	if bytes.HasPrefix(line, []byte("@@ ")) {
		// "@@ -old,count +new,count @@"
		f := strings.Fields(string(line))
		if c.inHunk = len(f) > 2; c.inHunk && !c.full {
			c.diff.Hunks = append(c.diff.Hunks, Hunk{OldStart: startOf(f[1]), NewStart: startOf(f[2])})
		}
		return
	}
	if !c.inHunk {
		return
	}
	switch line[0] {
	case ' ':
		c.add(LineSame, line[1:], cut)
	case '-':
		c.add(LineRemoved, line[1:], cut)
	case '+':
		c.add(LineAdded, line[1:], cut)
	case '\\': // "\ No newline at end of file" is about the line before.
		if !c.stored {
			return
		}
		blocks := c.diff.Hunks[len(c.diff.Hunks)-1].Blocks
		lines := blocks[len(blocks)-1].Lines
		lines[len(lines)-1] = strings.TrimSuffix(lines[len(lines)-1], "\n")
	default:
		c.inHunk = false
	}
}

func startOf(part string) int {
	start, _, _ := strings.Cut(part[1:], ",")
	n, _ := strconv.Atoi(start)
	return n
}

func (c *collector) add(op LineOp, line []byte, cut bool) {
	c.stored = false
	if c.full || cut || c.size+len(line) > diffLimit {
		c.full = true
		c.diff.Hidden++
		return
	}
	c.size, c.stored = c.size+len(line), true
	hunk := &c.diff.Hunks[len(c.diff.Hunks)-1]
	if n := len(hunk.Blocks); n == 0 || hunk.Blocks[n-1].Op != op {
		hunk.Blocks = append(hunk.Blocks, Block{Op: op})
	}
	block := &hunk.Blocks[len(hunk.Blocks)-1]
	block.Lines = append(block.Lines, string(line))
}
