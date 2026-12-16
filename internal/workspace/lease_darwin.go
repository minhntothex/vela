// Package workspace coordinates runs and verifies local workspace evidence.
package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/minhntothex/vela/internal/workflow"
)

var (
	ErrBusy       = errors.New("workspace already in use")
	ErrUnverified = errors.New("workspace state cannot be verified")
	ErrCleanup    = errors.New("workspace retained until cleanup is confirmed")
	ErrReleased   = errors.New("workspace lease is not active")
)

// Only explicitly verified read-only agents can share a workspace.
// Approval steps do not execute the action they protect.
func exclusive(steps []workflow.Step, readOnly map[string]bool) bool {
	agent := false
	for _, step := range steps {
		if step.Disabled || step.Type == workflow.Approval {
			continue
		}
		if step.Type != workflow.Agent || step.ID == "" || !readOnly[step.ID] {
			return true
		}
		agent = true
	}
	return !agent
}

// Lease is a capability for one acquisition. Keep it through process cleanup.
type Lease struct{ owner *owner }

type owner struct {
	path   string
	dir    *os.File
	writer bool
	runID  string
}

// Keep unresolved leases live even if the caller drops its last reference.
// A path reservation also protects against replacement of a locked directory.
var active = struct {
	sync.Mutex
	owners map[*owner]bool
}{owners: make(map[*owner]bool)}

func canonical(path string) (string, os.FileInfo, error) {
	if !filepath.IsAbs(path) {
		return "", nil, ErrUnverified
	}
	name, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", nil, ErrUnverified
	}
	info, err := os.Stat(name)
	if err != nil || !info.IsDir() || !matches(path, info) {
		return "", nil, ErrUnverified
	}
	return name, info, nil
}

func matches(path string, info os.FileInfo) bool {
	current, err := os.Stat(path)
	return err == nil && os.SameFile(current, info)
}

// Acquire reserves the canonical directory without waiting. Supply the whole
// run and verified read-only permissions keyed by step ID. Missing means unknown.
func Acquire(path, runID string, steps []workflow.Step, readOnly map[string]bool) (*Lease, error) {
	if strings.TrimSpace(runID) == "" {
		return nil, ErrUnverified
	}
	name, info, err := canonical(path)
	if err != nil {
		return nil, err
	}
	writer := exclusive(steps, readOnly)
	active.Lock()
	defer active.Unlock()
	for existing := range active.owners {
		held, err := existing.dir.Stat()
		if err != nil {
			return nil, ErrUnverified
		}
		if (existing.path == name || os.SameFile(held, info) || matches(existing.path, info)) &&
			(writer || existing.writer || existing.runID == runID) {
			return nil, ErrBusy
		}
	}
	dir, err := os.OpenFile(name, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, ErrUnverified
	}
	mode := syscall.LOCK_SH
	if writer {
		mode = syscall.LOCK_EX
	}
	// The kernel also covers case aliases and cooperating desktop processes.
	if err := syscall.Flock(int(dir.Fd()), mode|syscall.LOCK_NB); err != nil {
		dir.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, ErrUnverified
	}
	locked, err := dir.Stat()
	if err != nil || !os.SameFile(info, locked) || !matches(name, info) || !matches(path, info) {
		dir.Close()
		return nil, ErrUnverified
	}
	o := &owner{name, dir, writer, runID}
	active.owners[o] = true
	return &Lease{o}, nil
}

// Path is the resolved directory to freeze for the run.
func (l Lease) Path() string { return l.owner.path }

// Check confirms the reserved path still identifies the locked directory.
// Call before dispatch, including after a pause or a decision.
func (l Lease) Check() error {
	active.Lock()
	defer active.Unlock()
	if !active.owners[l.owner] {
		return ErrReleased
	}
	held, err := l.owner.dir.Stat()
	if err != nil || !matches(l.owner.path, held) {
		return ErrUnverified
	}
	return nil
}

// Release requires explicit confirmation that no owned process may still
// write. A stale or copied handle cannot release a subsequent acquisition.
func (l Lease) Release(cleanupConfirmed bool) error {
	active.Lock()
	defer active.Unlock()
	if !active.owners[l.owner] {
		return ErrReleased
	}
	if !cleanupConfirmed {
		return ErrCleanup
	}
	if err := l.owner.dir.Close(); err != nil {
		return ErrUnverified
	}
	delete(active.owners, l.owner)
	return nil
}
