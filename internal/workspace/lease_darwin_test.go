package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/minhntothex/vela/internal/workflow"
)

func TestLeaseAliasesAndCleanup(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspace")
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "alias")
	if err := os.Symlink(sub, link); err != nil {
		t.Fatal(err)
	}
	alias := link + "/.."
	agent := []workflow.Step{{ID: "a", Type: workflow.Agent}}
	safe := map[string]bool{"a": true}
	take := func(path, id string, steps []workflow.Step, access map[string]bool) *Lease {
		t.Helper()
		l, err := Acquire(path, id, steps, access)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { l.Release(true) })
		return l
	}
	busy := func(path string, steps []workflow.Step, access map[string]bool) {
		t.Helper()
		if l, err := Acquire(path, "other", steps, access); !errors.Is(err, ErrBusy) {
			if l != nil {
				l.Release(true)
			}
			t.Fatalf("expected busy, got %v", err)
		}
	}
	first := take(alias, "first", agent, nil)
	want, _ := filepath.EvalSymlinks(root)
	if first.Path() != want {
		t.Fatal("wrong canonical workspace")
	}
	stale := *first
	busy(root, agent, safe)
	busy(root, agent, nil)
	if first.Release(false) != ErrCleanup {
		t.Fatal("accepted uncertain cleanup")
	}
	busy(root, agent, nil)
	take(t.TempDir(), "independent", nil, nil)
	if err := first.Release(true); err != nil {
		t.Fatal(err)
	}
	a := take(root, "first", agent, safe)
	b := take(alias, "second", agent, safe)
	busy(root, agent, map[string]bool{"a": false})
	if stale.Release(true) != ErrReleased {
		t.Fatal("stale release succeeded")
	}
	command := []workflow.Step{{ID: "a", Type: workflow.Command}}
	busy(root, command, safe)
	busy(alias, append(agent, workflow.Step{ID: "unknown", Type: workflow.Agent}), safe)
	if err := b.Release(true); err != nil {
		t.Fatal(err)
	}
	busy(root, agent, nil)
	if err := a.Release(true); err != nil {
		t.Fatal(err)
	}
	take(root, "writer", command, safe)
	busy(alias, agent, safe)
}

func TestReplacedDirectory(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "workspace")
	moved := filepath.Join(base, "moved")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	first := snapshot(t, path)
	lease, err := Acquire(path, "writer", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release(true)
	if err := lease.Check(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if lease.Check() != ErrUnverified {
		t.Fatal("replacement accepted by lease")
	}
	if err := Verify(t.Context(), path, first); err != ErrChanged {
		t.Fatalf("replacement: %v", err)
	}
	for _, dir := range []string{path, moved} {
		if l, err := Acquire(dir, "other", nil, nil); err != ErrBusy {
			if l != nil {
				l.Release(true)
			}
			t.Fatalf("lost reservation: %v", err)
		}
	}
	if err := lease.Release(true); err != nil {
		t.Fatal(err)
	}
	if lease.Check() != ErrReleased {
		t.Fatal("released lease still valid")
	}
}

func TestConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	start := make(chan struct{})
	results := make(chan *Lease, 16)
	for i := range cap(results) {
		go func() {
			<-start
			l, err := Acquire(dir, string(rune('a'+i)), nil, nil)
			if err != nil && err != ErrBusy {
				t.Errorf("acquire: %v", err)
			}
			results <- l
		}()
	}
	close(start)
	winners := 0
	for range cap(results) {
		if l := <-results; l != nil {
			defer l.Release(true)
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("got %d winners", winners)
	}
}
