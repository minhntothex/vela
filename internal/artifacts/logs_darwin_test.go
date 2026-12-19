package artifacts

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/minhntothex/vela/internal/executor"
)

func TestLogWriterRedactionAndBoundedReads(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	key := executor.AttemptKey{RunID: "run-1", StepID: "step-1", AttemptID: "att-1"}
	secret := "SUPER_SECRET_TOKEN_987654321"

	// Missing log returns an empty page cleanly.
	empty, err := store.ReadLogs(key, LogReadOptions{})
	if err != nil || len(empty.Entries) != 0 || empty.HasMore || empty.HasOlder {
		t.Fatalf("empty read: page=%+v err=%v", empty, err)
	}

	var live []LogEntry
	w, err := store.OpenLogWriter(key, LogWriterOptions{
		Secrets: []string{secret},
		OnEntry: func(e LogEntry) { live = append(live, e) },
	})
	if err != nil {
		t.Fatal(err)
	}

	// Secret split across two streaming chunks must still be redacted.
	if err := w.WriteChunk("stdout", []byte("line 1 auth=SUPER_SECRET_")); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteChunk("stdout", []byte("TOKEN_987654321 ok\nline 2\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteChunk("stderr", []byte("warn: stderr entry\n")); err != nil {
		t.Fatal(err)
	}
	for i := 4; i <= 25; i++ {
		if err := w.WriteEntry("stdout", fmt.Sprintf("stdout item %02d", i)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	// Verify secret never touched disk.
	rawDisk, err := os.ReadFile(filepath.Join(dir, attemptLogFile(key)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawDisk), secret) {
		t.Fatal("secret persisted to log file on disk")
	}

	// Forward pagination across all 25 entries, 7 at a time.
	var forward []LogEntry
	cursor := int64(0)
	for {
		page, err := store.ReadLogs(key, LogReadOptions{Cursor: cursor, Limit: 7})
		if err != nil {
			t.Fatal(err)
		}
		forward = append(forward, page.Entries...)
		if !page.HasMore {
			break
		}
		cursor = page.NextCursor
	}
	if len(forward) != 25 || len(live) != 25 {
		t.Fatalf("forward=%d live=%d want 25", len(forward), len(live))
	}
	if !strings.Contains(forward[0].Text, "[REDACTED]") || strings.Contains(forward[0].Text, secret) {
		t.Fatalf("secret not redacted in entry 0: %q", forward[0].Text)
	}
	// Live callback offsets and sequences must match disk reads identically.
	for i := range forward {
		if forward[i].Seq != live[i].Seq || forward[i].Offset != live[i].Offset || forward[i].EndOffset != live[i].EndOffset || forward[i].Text != live[i].Text {
			t.Fatalf("mismatch at %d: disk=%+v live=%+v", i, forward[i], live[i])
		}
	}

	// Backward / tail pagination: load last 6, then page older until start.
	var backward []LogEntry
	backCursor := int64(-1)
	for {
		page, err := store.ReadLogs(key, LogReadOptions{Cursor: backCursor, Limit: 6, Backward: true})
		if err != nil {
			t.Fatal(err)
		}
		backward = append(page.Entries, backward...)
		if !page.HasOlder {
			break
		}
		backCursor = page.NextCursor
	}
	if len(backward) != len(forward) {
		t.Fatalf("backward len=%d want %d", len(backward), len(forward))
	}
	for i := range forward {
		if backward[i] != forward[i] {
			t.Fatalf("backward mismatch at %d: got=%+v want=%+v", i, backward[i], forward[i])
		}
	}

	// Stream and query filtering.
	stderrPage, err := store.ReadLogs(key, LogReadOptions{Stream: "stderr", Query: "WARN"})
	if err != nil {
		t.Fatal(err)
	}
	if len(stderrPage.Entries) != 1 || stderrPage.Entries[0].Stream != "stderr" {
		t.Fatalf("unexpected stderr filtered page: %+v", stderrPage)
	}
}

func TestReadLogsIgnoresPartialWriteAndResumesCleanly(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	key := executor.AttemptKey{RunID: "run-partial", StepID: "step-1", AttemptID: "att-1"}
	w, err := store.OpenLogWriter(key, LogWriterOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.WriteEntry("stdout", "first complete line"); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	// Simulate an in-flight partial JSONL write without trailing newline.
	logPath := filepath.Join(dir, attemptLogFile(key))
	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	partial := `{"seq":2,"timestamp":"2026-01-01T00:00:00Z","stream":"stdout","text":"second`
	if _, err := f.WriteString(partial); err != nil {
		t.Fatal(err)
	}

	// Both forward and tail reads must skip the incomplete fragment without error.
	fwd, err := store.ReadLogs(key, LogReadOptions{Cursor: 0, Limit: 10})
	if err != nil {
		t.Fatalf("forward read during partial write: %v", err)
	}
	if len(fwd.Entries) != 1 || fwd.HasMore {
		t.Fatalf("unexpected forward page during partial write: %+v", fwd)
	}
	tail, err := store.ReadLogs(key, LogReadOptions{Cursor: -1, Limit: 10, Backward: true})
	if err != nil {
		t.Fatalf("tail read during partial write: %v", err)
	}
	if len(tail.Entries) != 1 || tail.EndOffset != fwd.EndOffset {
		t.Fatalf("unexpected tail page during partial write: %+v", tail)
	}

	// Finish the line and verify resuming from fwd.EndOffset reads line 2 cleanly.
	if _, err := f.WriteString(` complete line"}` + "\n"); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	next, err := store.ReadLogs(key, LogReadOptions{Cursor: fwd.EndOffset, Limit: 10})
	if err != nil {
		t.Fatalf("resume after write finished: %v", err)
	}
	if len(next.Entries) != 1 || next.Entries[0].Seq != 2 || next.Entries[0].Text != "second complete line" {
		t.Fatalf("unexpected resumed entry: %+v", next)
	}
}

func TestLogWriterCapsDiskSizeAndRejectsBadCursor(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	key := executor.AttemptKey{RunID: "run-cap", StepID: "step-1", AttemptID: "att-1"}
	w, err := store.OpenLogWriter(key, LogWriterOptions{MaxFileBytes: 512, MaxLineBytes: 128})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 50 {
		if err := w.WriteEntry("stdout", fmt.Sprintf("flood line %03d %s", i, strings.Repeat("x", 40))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	page, err := store.ReadLogs(key, LogReadOptions{Cursor: 0, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) == 0 || !page.Entries[len(page.Entries)-1].Truncated {
		t.Fatalf("expected truncation marker in capped log: %+v", page)
	}

	// Mid-line cursor must be rejected.
	if _, err := store.ReadLogs(key, LogReadOptions{Cursor: 3, Limit: 10}); err == nil {
		t.Fatal("expected mid-line cursor to fail")
	}
}

func TestLogWriterLongLineSecretAtEveryOffset(t *testing.T) {
	const (
		maxLine = 40
		secret1 = "SECRET_0123456789"
		secret2 = "56789_OVERLAP_XYZ"
		total   = 110
	)
	for _, chunkSize := range []int{total, 13, 7, 1} {
		t.Run(fmt.Sprintf("chunk_%d", chunkSize), func(t *testing.T) {
			dir := t.TempDir()
			store, err := Open(dir, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()

			for offset := 0; offset <= total-len(secret1); offset++ {
				key := executor.AttemptKey{
					RunID:     fmt.Sprintf("run-c%d", chunkSize),
					StepID:    "step",
					AttemptID: fmt.Sprintf("att-off-%d", offset),
				}
				w, err := store.OpenLogWriter(key, LogWriterOptions{
					Secrets:      []string{secret1, secret2},
					MaxLineBytes: maxLine,
				})
				if err != nil {
					t.Fatal(err)
				}
				payload := strings.Repeat("a", offset) + secret1 + strings.Repeat("b", total-offset-len(secret1))
				for pos := 0; pos < len(payload); pos += chunkSize {
					end := min(pos+chunkSize, len(payload))
					if err := w.WriteChunk("stdout", []byte(payload[pos:end])); err != nil {
						t.Fatal(err)
					}
				}
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
				rawDisk, err := os.ReadFile(filepath.Join(dir, attemptLogFile(key)))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(rawDisk), secret1) {
					t.Fatalf("chunk=%d offset=%d: secret leaked to disk: %s", chunkSize, offset, rawDisk)
				}
				page, err := store.ReadLogs(key, LogReadOptions{Cursor: 0, Limit: 100})
				if err != nil {
					t.Fatal(err)
				}
				var combined strings.Builder
				for _, e := range page.Entries {
					combined.WriteString(e.Text)
				}
				got := combined.String()
				if strings.Contains(got, secret1) || !strings.Contains(got, "[REDACTED]") {
					t.Fatalf("chunk=%d offset=%d: unexpected redacted text: %q", chunkSize, offset, got)
				}
			}

			// Also verify overlapping secrets straddling every offset around maxLine.
			overlap := "SECRET_0123456789_OVERLAP_XYZ"
			for offset := maxLine - len(overlap); offset <= maxLine+4; offset++ {
				if offset < 0 {
					continue
				}
				key := executor.AttemptKey{
					RunID:     fmt.Sprintf("run-ov-c%d", chunkSize),
					StepID:    "step",
					AttemptID: fmt.Sprintf("att-ov-%d", offset),
				}
				w, err := store.OpenLogWriter(key, LogWriterOptions{
					Secrets:      []string{secret1, secret2},
					MaxLineBytes: maxLine,
				})
				if err != nil {
					t.Fatal(err)
				}
				payload := strings.Repeat("a", offset) + overlap + strings.Repeat("b", 30)
				for pos := 0; pos < len(payload); pos += chunkSize {
					end := min(pos+chunkSize, len(payload))
					if err := w.WriteChunk("stdout", []byte(payload[pos:end])); err != nil {
						t.Fatal(err)
					}
				}
				if err := w.Close(); err != nil {
					t.Fatal(err)
				}
				rawDisk, err := os.ReadFile(filepath.Join(dir, attemptLogFile(key)))
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(rawDisk), secret1) || strings.Contains(string(rawDisk), secret2) ||
					strings.Contains(string(rawDisk), "_OVERLAP_XYZ") {
					t.Fatalf("overlap chunk=%d offset=%d leaked: %s", chunkSize, offset, rawDisk)
				}
			}
		})
	}
}
