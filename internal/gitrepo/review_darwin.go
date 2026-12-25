package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	lfsPointerPrefix = "version https://git-lfs.github.com/spec/v1"
	lfsMaxSize       = 1024
	unpushedLimit    = 20
)

// hasLFS reports whether the change (including commits since base and the
// approved tree) holds any file with filter=lfs in the worktree or any new
// blob whose content starts with the Git LFS pointer header.
func (c call) hasLFS(ctx context.Context, base, parent, tree string) (bool, error) {
	out, err := c.line(ctx, "rev-list", "--objects", parent, tree, "--not", base, base+"^{tree}", "--")
	if err != nil || out == "" {
		return false, err
	}
	seenPath := map[string]bool{}
	var paths []string
	var ids []string
	for _, line := range strings.Split(out, "\n") {
		id, path, _ := strings.Cut(line, " ")
		if id != "" {
			ids = append(ids, id)
		}
		if path != "" && !seenPath[path] {
			seenPath[path] = true
			paths = append(paths, path)
		}
	}
	if len(paths) > 0 {
		var in strings.Builder
		for _, p := range paths {
			in.WriteString(p)
			in.WriteByte(0)
		}
		attrCall := c
		attrCall.stdin = strings.NewReader(in.String())
		var fields []string
		if err := attrCall.each(ctx, func(f string) { fields = append(fields, f) }, "check-attr", "-z", "--stdin", "filter"); err != nil {
			return false, err
		}
		for i := 0; i+2 < len(fields); i += 3 {
			if fields[i+2] == "lfs" {
				return true, nil
			}
		}
	}
	if len(ids) == 0 {
		return false, nil
	}
	checkCall := c
	checkCall.stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
	meta, err := checkCall.line(ctx, "cat-file", "--batch-check")
	if err != nil {
		return false, err
	}
	var small []string
	for _, line := range strings.Split(meta, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[1] != "blob" {
			continue
		}
		size, convErr := strconv.ParseInt(f[2], 10, 64)
		if convErr == nil && size >= int64(len(lfsPointerPrefix)) && size <= lfsMaxSize {
			small = append(small, f[0])
		}
	}
	// In parts, because the output of one command is bounded.
	for ids := range slices.Chunk(small, 8000) {
		blobs := c
		blobs.stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
		out, err := blobs.git(ctx, "cat-file", "--batch")
		if err != nil {
			return false, err
		}
		if lfsPointer.Match(out) {
			return true, nil
		}
	}
	return false, nil
}

// UnpushedBeforeBase returns how many commits reachable from wt.Base are not on
// any remote-tracking branch of remote, along with the newest 20 as CommitInfo.
// No network access is performed.
func UnpushedBeforeBase(ctx context.Context, wt Worktree, remote string) ([]CommitInfo, int, error) {
	if strings.HasPrefix(remote, "-") || strings.TrimSpace(remote) == "" {
		return nil, 0, &Error{Kind: ErrArgument}
	}
	if _, err := Check(ctx, wt); err != nil {
		return nil, 0, err
	}
	c := call{dir: wt.Root}
	args := []string{wt.Base, "--not", "--remotes=" + remote, "--"}
	countStr, err := c.line(ctx, append([]string{"rev-list", "--count"}, args...)...)
	if err != nil {
		return nil, 0, err
	}
	total, err := strconv.Atoi(countStr)
	if err != nil {
		return nil, 0, &Error{Kind: ErrGit}
	}
	if total == 0 {
		return nil, 0, nil
	}
	var fields []string
	logArgs := append([]string{
		"-c", "i18n.logOutputEncoding=utf-8", "log", "-z",
		"--no-show-signature", "--no-decorate", "--no-color",
		"--max-count=" + strconv.Itoa(unpushedLimit),
		"--format=%H%x00%an%x00%ae%x00%s",
	}, args...)
	if err := c.each(ctx, func(f string) { fields = append(fields, f) }, logArgs...); err != nil {
		return nil, 0, err
	}
	var commits []CommitInfo
	for i := 0; i+3 < len(fields); i += 4 {
		commits = append(commits, CommitInfo{
			Hash:    fields[i],
			Name:    scrub(fields[i+1]),
			Email:   scrub(fields[i+2]),
			Subject: scrub(fields[i+3]),
		})
	}
	return commits, total, nil
}

// ActiveHooks returns the subset of pre-commit, commit-msg, and pre-push that
// exist as executable files in the repository's configured hooks directory.
// Never runs any hook.
func ActiveHooks(ctx context.Context, wt Worktree) ([]string, error) {
	if _, err := Check(ctx, wt); err != nil {
		return nil, err
	}
	c := call{dir: wt.Root}
	// Because call.git passes -c core.hooksPath=/dev/null, read all scopes and
	// take the last non-command value to find the user's configured hooksPath.
	var entries []string
	err := c.each(ctx, func(entry string) { entries = append(entries, entry) },
		"config", "--show-scope", "--get-all", "-z", "core.hooksPath")
	if err != nil && !exited(err, 1) {
		return nil, err
	}
	hooksDir := ""
	for i := 0; i+1 < len(entries); i += 2 {
		scope, val := entries[i], entries[i+1]
		if scope != "command" && val != "" {
			hooksDir = val
		}
	}
	if hooksDir == "" {
		hooksDir = filepath.Join(wt.Repository, "hooks")
	} else {
		if strings.HasPrefix(hooksDir, "~/") {
			if home, homeErr := os.UserHomeDir(); homeErr == nil {
				hooksDir = filepath.Join(home, hooksDir[2:])
			}
		}
		if !filepath.IsAbs(hooksDir) {
			hooksDir = filepath.Join(wt.Root, hooksDir)
		}
	}
	var active []string
	for _, name := range []string{"pre-commit", "commit-msg", "pre-push"} {
		info, statErr := os.Stat(filepath.Join(hooksDir, name))
		if statErr == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			active = append(active, name)
		}
	}
	return active, nil
}

// lfsPointer finds a pointer in the output of cat-file --batch, where each blob
// follows a line with its name, type and size.
var lfsPointer = regexp.MustCompile(`(?m)^[0-9a-f]{40,64} blob [0-9]+\n` + regexp.QuoteMeta(lfsPointerPrefix) + `\r?\n`)
