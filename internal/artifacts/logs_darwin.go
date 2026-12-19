package artifacts

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/minhntothex/vela/internal/executor"
	"github.com/minhntothex/vela/internal/redact"
)

const (
	DefaultMaxLogFileBytes int64 = 64 << 20
	DefaultMaxLogLineBytes int   = 16 << 10

	defaultReadLogLimit = 200
	maxReadLogLimit     = 1000
	defaultReadLogBytes = 256 << 10
	maxReadLogBytes     = 1 << 20
	defaultLogScanBytes = 4 << 20
	maxLogScanBytes     = 8 << 20
	maxDiskLogLineBytes = 64 << 10
	logReadChunkBytes   = 64 << 10
)

// LogEntry is one timestamped, redacted attempt log line.
type LogEntry struct {
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp"`
	Stream    string `json:"stream"`
	Text      string `json:"text"`
	Offset    int64  `json:"offset"`
	EndOffset int64  `json:"endOffset"`
	Truncated bool   `json:"truncated,omitempty"`
}

type diskLogEntry struct {
	Seq       int64  `json:"seq"`
	Timestamp string `json:"timestamp"`
	Stream    string `json:"stream"`
	Text      string `json:"text"`
	Truncated bool   `json:"truncated,omitempty"`
}

// LogWriterOptions configures redaction, size caps, and live notifications.
type LogWriterOptions struct {
	Secrets      []string
	MaxFileBytes int64
	MaxLineBytes int
	OnEntry      func(LogEntry)
}

// LogWriter streams redacted, complete JSONL records to an attempt's log file.
type LogWriter struct {
	mu           sync.Mutex
	file         *os.File
	secrets      []string
	maxSecretLen int
	maxFileBytes int64
	maxLineBytes int
	onEntry      func(LogEntry)

	seq       int64
	written   int64
	truncated bool
	closed    bool
	partials  map[string][]byte
}

// LogReadOptions bounds a single log read page.
type LogReadOptions struct {
	Cursor       int64
	Limit        int
	MaxBytes     int
	MaxScanBytes int64
	Backward     bool
	Stream       string
	Query        string
}

// LogPage is a bounded slice of attempt log entries with byte-offset cursors.
type LogPage struct {
	Entries     []LogEntry `json:"entries"`
	StartOffset int64      `json:"startOffset"`
	EndOffset   int64      `json:"endOffset"`
	NextCursor  int64      `json:"nextCursor"`
	TotalBytes  int64      `json:"totalBytes"`
	HasOlder    bool       `json:"hasOlder"`
	HasMore     bool       `json:"hasMore"`
	Truncated   bool       `json:"truncated,omitempty"`
}

func attemptRoot(key executor.AttemptKey) string {
	id := func(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }
	return path.Join("runs", id(key.RunID), "steps", id(key.StepID), id(key.AttemptID))
}

func attemptLogFile(key executor.AttemptKey) string {
	return path.Join(attemptRoot(key), "events.jsonl")
}

// OpenLogWriter creates or appends to the attempt's bounded JSONL log file.
func (s *Store) OpenLogWriter(key executor.AttemptKey, opts LogWriterOptions) (*LogWriter, error) {
	if !validKey(key) {
		return nil, errors.New("log writer requires a valid attempt key")
	}
	parent := attemptRoot(key)
	if err := makeDirs(s.root, parent); err != nil {
		return nil, err
	}
	name := attemptLogFile(key)
	if _, err := s.root.Lstat(name); err == nil {
		if err := plainPath(s.root, name); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	file, err := s.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_APPEND|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return nil, errors.New("attempt log must be a regular file")
	}

	maxFile := opts.MaxFileBytes
	if maxFile <= 0 {
		maxFile = DefaultMaxLogFileBytes
	}
	maxLine := opts.MaxLineBytes
	if maxLine <= 0 {
		maxLine = DefaultMaxLogLineBytes
	}
	if maxLine > DefaultMaxLogLineBytes {
		maxLine = DefaultMaxLogLineBytes
	}
	secrets := slices.Clone(opts.Secrets)
	maxSecretLen := 0
	for _, secret := range secrets {
		if len(secret) > maxSecretLen {
			maxSecretLen = len(secret)
		}
	}

	return &LogWriter{
		file:         file,
		secrets:      secrets,
		maxSecretLen: maxSecretLen,
		maxFileBytes: maxFile,
		maxLineBytes: maxLine,
		onEntry:      opts.OnEntry,
		written:      info.Size(),
		partials:     make(map[string][]byte),
	}, nil
}

// WriteChunk buffers streaming bytes per stream and persists redacted lines.
func (w *LogWriter) WriteChunk(stream string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if strings.TrimSpace(stream) == "" {
		stream = "stdout"
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return errors.New("log writer is closed")
	}
	if w.truncated {
		w.mu.Unlock()
		return nil
	}

	buf := append(w.partials[stream], data...)
	var emitted []LogEntry
	var writeErr error

	for {
		idx := bytes.IndexByte(buf, '\n')
		if idx >= 0 {
			line := buf[:idx]
			buf = buf[idx+1:]
			line = bytes.TrimSuffix(line, []byte{'\r'})
			entries, err := w.writeSegmentsLocked(stream, line, false)
			emitted = append(emitted, entries...)
			if err != nil {
				writeErr = err
				break
			}
			continue
		}
		flushThreshold := max(w.maxLineBytes, w.maxSecretLen)
		if len(buf) >= flushThreshold {
			cut := w.pendingSplitIndex(buf)
			if cut == 0 {
				entries, err := w.writeSegmentsLocked(stream, buf, true)
				emitted = append(emitted, entries...)
				buf = nil
				if err != nil {
					writeErr = err
				}
				break
			}
			segment := buf[:cut]
			buf = buf[cut:]
			entries, err := w.writeSegmentsLocked(stream, segment, true)
			emitted = append(emitted, entries...)
			if err != nil {
				writeErr = err
				break
			}
			if len(buf) < flushThreshold {
				break
			}
			continue
		}
		break
	}
	if len(buf) == 0 {
		delete(w.partials, stream)
	} else {
		w.partials[stream] = append([]byte(nil), buf...)
	}
	onEntry := w.onEntry
	w.mu.Unlock()

	if onEntry != nil {
		for _, entry := range emitted {
			onEntry(entry)
		}
	}
	return writeErr
}

// WriteEntry persists a discrete log message (split cleanly on newlines).
func (w *LogWriter) WriteEntry(stream, text string) error {
	if text == "" {
		return nil
	}
	if strings.TrimSpace(stream) == "" {
		stream = "system"
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return errors.New("log writer is closed")
	}
	if w.truncated {
		w.mu.Unlock()
		return nil
	}
	var emitted []LogEntry
	var writeErr error
	for part := range strings.SplitSeq(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		entries, err := w.writeSegmentsLocked(stream, []byte(part), false)
		emitted = append(emitted, entries...)
		if err != nil {
			writeErr = err
			break
		}
	}
	onEntry := w.onEntry
	w.mu.Unlock()

	if onEntry != nil {
		for _, entry := range emitted {
			onEntry(entry)
		}
	}
	return writeErr
}

// Flush writes any buffered partial lines to disk.
func (w *LogWriter) Flush() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	emitted, err := w.flushLocked()
	onEntry := w.onEntry
	w.mu.Unlock()

	if onEntry != nil {
		for _, entry := range emitted {
			onEntry(entry)
		}
	}
	return err
}

// Close flushes remaining partial lines and closes the underlying log file.
func (w *LogWriter) Close() error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return nil
	}
	emitted, flushErr := w.flushLocked()
	w.closed = true
	closeErr := w.file.Close()
	onEntry := w.onEntry
	w.mu.Unlock()

	if onEntry != nil {
		for _, entry := range emitted {
			onEntry(entry)
		}
	}
	return errors.Join(flushErr, closeErr)
}

func (w *LogWriter) flushLocked() ([]LogEntry, error) {
	if len(w.partials) == 0 {
		return nil, nil
	}
	streams := make([]string, 0, len(w.partials))
	for stream := range w.partials {
		streams = append(streams, stream)
	}
	slices.Sort(streams)
	var emitted []LogEntry
	var firstErr error
	for _, stream := range streams {
		line := bytes.TrimSuffix(w.partials[stream], []byte{'\r'})
		delete(w.partials, stream)
		if len(line) == 0 {
			continue
		}
		entries, err := w.writeSegmentsLocked(stream, line, false)
		emitted = append(emitted, entries...)
		if err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return emitted, firstErr
}

func (w *LogWriter) pendingSplitIndex(buf []byte) int {
	end := len(buf)
	// Hold back any incomplete trailing UTF-8 rune so multi-byte characters
	// split across chunks are preserved intact.
	for trim := 1; trim <= 3 && trim <= len(buf); trim++ {
		tail := buf[len(buf)-trim:]
		if utf8.RuneStart(tail[0]) {
			if !utf8.FullRune(tail) {
				end = len(buf) - trim
			}
			break
		}
	}
	if end == 0 || w.maxSecretLen <= 1 {
		return end
	}

	s := string(buf[:end])
	start := max(0, len(s)-(w.maxSecretLen-1))
	pending := len(s)
	for i := start; i < len(s); i++ {
		tail := s[i:]
		for _, secret := range w.secrets {
			if len(secret) > len(tail) && strings.HasPrefix(secret, tail) {
				pending = i
				break
			}
		}
		if pending < len(s) {
			break
		}
	}

	// Pull pending back past any complete secret match that overlaps it so
	// chained or overlapping secrets never get split across records.
	for pending > 0 {
		pulled := pending
		scanStart := max(0, pending-(w.maxSecretLen-1))
		for i := scanStart; i < pending; i++ {
			for _, secret := range w.secrets {
				if len(secret) > 0 && i+len(secret) > pending && strings.HasPrefix(s[i:], secret) {
					if i < pulled {
						pulled = i
					}
				}
			}
		}
		if pulled == pending {
			break
		}
		pending = pulled
	}
	return pending
}

func (w *LogWriter) writeSegmentsLocked(stream string, line []byte, forceTruncated bool) ([]LogEntry, error) {
	redacted := redact.Text(strings.ToValidUTF8(string(line), "\uFFFD"), w.secrets...)
	if len(redacted) <= w.maxLineBytes {
		return w.writeRedactedLocked(stream, redacted, forceTruncated)
	}
	raw := []byte(redacted)
	var emitted []LogEntry
	for len(raw) > 0 {
		cut := min(len(raw), w.maxLineBytes)
		for cut > 0 && cut < len(raw) && !utf8.RuneStart(raw[cut]) {
			cut--
		}
		if cut == 0 {
			cut = min(len(raw), w.maxLineBytes)
		}
		part := raw[:cut]
		raw = raw[cut:]
		entries, err := w.writeRedactedLocked(stream, string(part), true)
		emitted = append(emitted, entries...)
		if err != nil {
			return emitted, err
		}
	}
	return emitted, nil
}

func (w *LogWriter) writeRedactedLocked(stream, text string, truncated bool) ([]LogEntry, error) {
	if w.truncated {
		return nil, nil
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	nextSeq := w.seq + 1
	rec := diskLogEntry{
		Seq:       nextSeq,
		Timestamp: ts,
		Stream:    stream,
		Text:      text,
		Truncated: truncated,
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return nil, err
	}
	line = append(line, '\n')
	if w.written+int64(len(line)) > w.maxFileBytes {
		w.truncated = true
		sentinel := diskLogEntry{
			Seq:       nextSeq,
			Timestamp: ts,
			Stream:    "system",
			Text:      "[log truncated: size limit reached]",
			Truncated: true,
		}
		rawSentinel, mErr := json.Marshal(sentinel)
		if mErr == nil {
			rawSentinel = append(rawSentinel, '\n')
			if w.written+int64(len(rawSentinel)) <= w.maxFileBytes+int64(len(rawSentinel)) {
				if n, err := w.file.Write(rawSentinel); err == nil && n == len(rawSentinel) {
					start := w.written
					w.written += int64(n)
					w.seq = nextSeq
					return []LogEntry{{
						Seq:       sentinel.Seq,
						Timestamp: sentinel.Timestamp,
						Stream:    sentinel.Stream,
						Text:      sentinel.Text,
						Offset:    start,
						EndOffset: w.written,
						Truncated: true,
					}}, nil
				}
			}
		}
		return nil, nil
	}
	n, err := w.file.Write(line)
	if err != nil {
		return nil, err
	}
	if n != len(line) {
		return nil, io.ErrShortWrite
	}
	start := w.written
	w.written += int64(n)
	w.seq = nextSeq
	return []LogEntry{{
		Seq:       rec.Seq,
		Timestamp: rec.Timestamp,
		Stream:    rec.Stream,
		Text:      rec.Text,
		Offset:    start,
		EndOffset: w.written,
		Truncated: rec.Truncated,
	}}, nil
}

// ReadLogs returns a bounded page of complete log entries for an attempt.
// Partial trailing writes are ignored so concurrent reads during an active write
// remain consistent and resumable from EndOffset.
func (s *Store) ReadLogs(key executor.AttemptKey, opts LogReadOptions) (LogPage, error) {
	if !validKey(key) {
		return LogPage{}, errors.New("log read requires a valid attempt key")
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultReadLogLimit
	}
	if limit > maxReadLogLimit {
		limit = maxReadLogLimit
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultReadLogBytes
	}
	if maxBytes > maxReadLogBytes {
		maxBytes = maxReadLogBytes
	}
	maxScan := opts.MaxScanBytes
	if maxScan <= 0 {
		maxScan = defaultLogScanBytes
	}
	if maxScan > maxLogScanBytes {
		maxScan = maxLogScanBytes
	}
	queryLower := strings.ToLower(strings.TrimSpace(opts.Query))
	streamFilter := strings.TrimSpace(opts.Stream)

	name := attemptLogFile(key)
	if err := plainPath(s.root, name); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return LogPage{Entries: []LogEntry{}}, nil
		}
		return LogPage{}, err
	}
	file, err := s.root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return LogPage{Entries: []LogEntry{}}, nil
		}
		return LogPage{}, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return LogPage{}, err
	}
	if !info.Mode().IsRegular() {
		return LogPage{}, errors.New("attempt log must be a regular file")
	}
	totalBytes := info.Size()
	if totalBytes == 0 {
		return LogPage{Entries: []LogEntry{}}, nil
	}

	if opts.Backward {
		return readLogsBackward(file, totalBytes, opts.Cursor, limit, maxBytes, maxScan, streamFilter, queryLower)
	}
	return readLogsForward(file, totalBytes, opts.Cursor, limit, maxBytes, maxScan, streamFilter, queryLower)
}

func checkCursorBoundary(file *os.File, offset int64) error {
	if offset == 0 {
		return nil
	}
	var b [1]byte
	n, err := file.ReadAt(b[:], offset-1)
	if err != nil || n != 1 || b[0] != '\n' {
		return errors.New("invalid log cursor")
	}
	return nil
}

func parseLogLine(raw []byte, startOffset int64, streamFilter, queryLower string) (LogEntry, bool, error) {
	if len(raw) > maxDiskLogLineBytes {
		return LogEntry{}, false, errors.New("log record exceeds size limit")
	}
	var disk diskLogEntry
	if err := json.Unmarshal(raw, &disk); err != nil {
		return LogEntry{}, false, errors.New("corrupt log record")
	}
	if streamFilter != "" && disk.Stream != streamFilter {
		return LogEntry{}, false, nil
	}
	if queryLower != "" && !strings.Contains(strings.ToLower(disk.Text), queryLower) {
		return LogEntry{}, false, nil
	}
	return LogEntry{
		Seq:       disk.Seq,
		Timestamp: disk.Timestamp,
		Stream:    disk.Stream,
		Text:      disk.Text,
		Offset:    startOffset,
		EndOffset: startOffset + int64(len(raw)) + 1,
		Truncated: disk.Truncated,
	}, true, nil
}

func readLogsForward(file *os.File, totalBytes, cursor int64, limit, maxBytes int, maxScan int64, streamFilter, queryLower string) (LogPage, error) {
	if cursor < 0 || cursor > totalBytes {
		return LogPage{}, errors.New("invalid log cursor")
	}
	if cursor == totalBytes {
		return LogPage{
			Entries:     []LogEntry{},
			StartOffset: totalBytes,
			EndOffset:   totalBytes,
			NextCursor:  totalBytes,
			TotalBytes:  totalBytes,
			HasOlder:    totalBytes > 0,
			HasMore:     false,
		}, nil
	}
	if err := checkCursorBoundary(file, cursor); err != nil {
		return LogPage{}, err
	}

	entries := []LogEntry{}
	payloadBytes := 0
	var scanned int64
	readPos := cursor
	scanEnd := cursor
	var carry []byte
	carryOffset := cursor
	chunk := make([]byte, logReadChunkBytes)
	stoppedEarly := false
	hitScanLimit := false

	for readPos < totalBytes {
		remainingBudget := maxScan - scanned
		if remainingBudget <= 0 {
			hitScanLimit = true
			stoppedEarly = true
			break
		}
		toRead := min(int64(len(chunk)), totalBytes-readPos, remainingBudget)
		n, err := file.ReadAt(chunk[:toRead], readPos)
		if n > 0 {
			readPos += int64(n)
			scanned += int64(n)
			data := chunk[:n]
			if len(carry) > 0 {
				combined := make([]byte, len(carry)+len(data))
				copy(combined, carry)
				copy(combined[len(carry):], data)
				data = combined
				carry = nil
			}
			lineStart := carryOffset
			for {
				nl := bytes.IndexByte(data, '\n')
				if nl < 0 {
					if len(data) > maxDiskLogLineBytes {
						return LogPage{}, errors.New("log record exceeds size limit")
					}
					carry = append([]byte(nil), data...)
					carryOffset = lineStart
					break
				}
				rawLine := data[:nl]
				nextOffset := lineStart + int64(nl) + 1
				entry, matched, parseErr := parseLogLine(rawLine, lineStart, streamFilter, queryLower)
				if parseErr != nil {
					return LogPage{}, parseErr
				}
				if matched {
					entryBytes := len(entry.Text) + len(entry.Stream) + len(entry.Timestamp) + 32
					if len(entries) > 0 && payloadBytes+entryBytes > maxBytes {
						stoppedEarly = true
						break
					}
					entries = append(entries, entry)
					payloadBytes += entryBytes
					scanEnd = nextOffset
					if len(entries) >= limit || payloadBytes >= maxBytes {
						stoppedEarly = true
						break
					}
				} else {
					scanEnd = nextOffset
				}
				data = data[nl+1:]
				lineStart = nextOffset
			}
			if stoppedEarly {
				break
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return LogPage{}, err
		}
	}

	hasMore := false
	if scanEnd < totalBytes {
		// Check whether at least one complete newline-terminated record exists after scanEnd.
		hasMore = hasCompleteLineAfter(file, scanEnd, totalBytes)
	}
	startOffset := cursor
	endOffset := scanEnd
	if len(entries) > 0 {
		startOffset = entries[0].Offset
		endOffset = entries[len(entries)-1].EndOffset
	}

	return LogPage{
		Entries:     entries,
		StartOffset: startOffset,
		EndOffset:   endOffset,
		NextCursor:  scanEnd,
		TotalBytes:  totalBytes,
		HasOlder:    startOffset > 0,
		HasMore:     hasMore,
		Truncated:   hitScanLimit && hasMore,
	}, nil
}

func readLogsBackward(file *os.File, totalBytes, cursor int64, limit, maxBytes int, maxScan int64, streamFilter, queryLower string) (LogPage, error) {
	end := cursor
	if end < 0 {
		end = totalBytes
	}
	if end > totalBytes {
		return LogPage{}, errors.New("invalid log cursor")
	}
	if end == 0 {
		return LogPage{
			Entries:     []LogEntry{},
			StartOffset: 0,
			EndOffset:   0,
			NextCursor:  0,
			TotalBytes:  totalBytes,
			HasOlder:    false,
			HasMore:     hasCompleteLineAfter(file, 0, totalBytes),
		}, nil
	}
	if end < totalBytes {
		if err := checkCursorBoundary(file, end); err != nil {
			return LogPage{}, err
		}
	}

	var reversed []LogEntry
	payloadBytes := 0
	var scanned int64
	pos := end
	completeEnd := end
	trimPartialEOF := end == totalBytes
	var suffix []byte // incomplete prefix carried from a newer chunk
	scanStart := end
	stoppedEarly := false
	hitScanLimit := false

	for pos > 0 {
		remainingBudget := maxScan - scanned
		if remainingBudget <= 0 {
			hitScanLimit = true
			stoppedEarly = true
			break
		}
		toRead := min(int64(logReadChunkBytes), pos, remainingBudget)
		winStart := pos - toRead
		buf := make([]byte, toRead)
		n, err := file.ReadAt(buf, winStart)
		if err != nil && !errors.Is(err, io.EOF) {
			return LogPage{}, err
		}
		buf = buf[:n]
		scanned += int64(n)
		pos = winStart

		combined := buf
		if len(suffix) > 0 {
			combined = make([]byte, len(buf)+len(suffix))
			copy(combined, buf)
			copy(combined[len(buf):], suffix)
			suffix = nil
		}

		// When starting at EOF, ignore any incomplete trailing line lacking '\n'.
		if trimPartialEOF {
			lastNL := bytes.LastIndexByte(combined, '\n')
			if lastNL < 0 {
				// No complete line yet in this tail fragment.
				if len(combined) > maxDiskLogLineBytes {
					return LogPage{}, errors.New("log record exceeds size limit")
				}
				suffix = combined
				completeEnd = winStart
				scanStart = winStart
				continue
			}
			trimPartialEOF = false
			completeEnd = winStart + int64(lastNL) + 1
			scanStart = completeEnd
			combined = combined[:lastNL+1]
		}

		// combined now ends with '\n'. Walk complete lines from the end backwards.
		cursorInBuf := len(combined)
		for cursorInBuf > 0 {
			// combined[cursorInBuf-1] is '\n'. Find the preceding '\n'.
			prevNL := bytes.LastIndexByte(combined[:cursorInBuf-1], '\n')
			if prevNL < 0 && pos > 0 {
				// Partial line spanning into an earlier chunk.
				if cursorInBuf > maxDiskLogLineBytes {
					return LogPage{}, errors.New("log record exceeds size limit")
				}
				suffix = append([]byte(nil), combined[:cursorInBuf]...)
				break
			}
			lineStartInBuf := prevNL + 1
			rawLine := combined[lineStartInBuf : cursorInBuf-1]
			lineOffset := winStart + int64(lineStartInBuf)

			entry, matched, parseErr := parseLogLine(rawLine, lineOffset, streamFilter, queryLower)
			if parseErr != nil {
				return LogPage{}, parseErr
			}
			if matched {
				entryBytes := len(entry.Text) + len(entry.Stream) + len(entry.Timestamp) + 32
				if len(reversed) > 0 && payloadBytes+entryBytes > maxBytes {
					stoppedEarly = true
					break
				}
				reversed = append(reversed, entry)
				payloadBytes += entryBytes
				scanStart = lineOffset
				if len(reversed) >= limit || payloadBytes >= maxBytes {
					stoppedEarly = true
					break
				}
			} else {
				scanStart = lineOffset
			}
			cursorInBuf = lineStartInBuf
		}
		if stoppedEarly {
			break
		}
	}

	// Reverse back to ascending chronological order.
	slices.Reverse(reversed)
	if reversed == nil {
		reversed = []LogEntry{}
	}

	startOffset := scanStart
	endOffset := completeEnd
	if len(reversed) > 0 {
		startOffset = reversed[0].Offset
		endOffset = reversed[len(reversed)-1].EndOffset
	}
	hasMore := completeEnd < totalBytes && hasCompleteLineAfter(file, completeEnd, totalBytes)

	return LogPage{
		Entries:     reversed,
		StartOffset: startOffset,
		EndOffset:   endOffset,
		NextCursor:  scanStart,
		TotalBytes:  totalBytes,
		HasOlder:    scanStart > 0,
		HasMore:     hasMore,
		Truncated:   hitScanLimit && scanStart > 0,
	}, nil
}

func hasCompleteLineAfter(file *os.File, offset, totalBytes int64) bool {
	if offset >= totalBytes {
		return false
	}
	toRead := min(int64(maxDiskLogLineBytes), totalBytes-offset)
	buf := make([]byte, toRead)
	n, _ := file.ReadAt(buf, offset)
	return bytes.IndexByte(buf[:n], '\n') >= 0
}
