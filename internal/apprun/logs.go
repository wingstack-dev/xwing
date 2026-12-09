package apprun

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
)

const maxCaptureRecordBytes = 256 * 1024

// LogOptions selects capture records. Limit applies to the initial matching tail;
// zero streams all retained records. Follow emits new matches until Done or cancellation.
type LogOptions struct {
	Since                 time.Time
	Stream, Level, Search string
	Limit                 int
	Follow                bool
	Done                  func() (bool, error)
	Summary               *LogSummary
}

// LogSummary counts matches and emitted records from the initial retained snapshot.
// Records arriving during Follow do not change these counts.
type LogSummary struct {
	Matched   int  `json:"matched"`
	Returned  int  `json:"returned"`
	Truncated bool `json:"truncated"`
}

// ValidateLogOptions rejects invalid filters before a caller accesses run state.
func ValidateLogOptions(options LogOptions) error {
	if options.Limit < 0 || options.Limit > 10000 {
		return errors.New("log limit must be between 0 and 10000")
	}
	if options.Stream != "" && options.Stream != "stdout" && options.Stream != "stderr" {
		return errors.New("log stream must be stdout or stderr")
	}
	if options.Level != "" && !knownLogLevel(strings.ToLower(options.Level)) {
		return errors.New("log level must be trace, debug, info, notice, warn, warning, error, fatal, critical, alert, or emergency")
	}
	return nil
}

// ReadLogs reads the current NDJSON capture and its .1 rotation, oldest first.
// Capture timestamps drive Since; application JSON remains unchanged in Text.
// A follower reports a gap if rotation discarded unread records.
func ReadLogs(ctx context.Context, logPath string, options LogOptions, emit func(LogRecord) error) error {
	if err := ValidateLogOptions(options); err != nil {
		return err
	}
	if logPath == "" || emit == nil {
		return errors.New("log path and record callback are required")
	}
	options.Level = strings.ToLower(options.Level)
	reader := logReader{path: logPath}
	defer reader.close()
	summary := options.Summary
	if summary == nil {
		summary = &LogSummary{}
	}
	*summary = LogSummary{}
	defer func() { summary.Truncated = summary.Matched > summary.Returned }()
	initialEmit := func(record LogRecord) error {
		if err := emit(record); err != nil {
			return err
		}
		summary.Returned++
		return nil
	}
	ring := logTail{limit: options.Limit}
	initial := func(record LogRecord) error {
		if !matchesLog(record, options) {
			return nil
		}
		summary.Matched++
		if options.Limit == 0 {
			return initialEmit(record)
		}
		ring.add(record)
		return nil
	}
	if err := reader.poll(ctx, initial); err != nil {
		return err
	}
	if err := ring.emit(ctx, initialEmit); err != nil {
		return err
	}
	summary.Truncated = summary.Matched > summary.Returned
	if !options.Follow {
		return nil
	}
	live := func(record LogRecord) error {
		if matchesLog(record, options) {
			return emit(record)
		}
		return nil
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := reader.poll(ctx, live); err != nil {
			return err
		}
		if options.Done != nil {
			done, err := options.Done()
			if err != nil {
				return err
			}
			if done {
				return reader.poll(ctx, live)
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

type logTail struct {
	limit, next int
	records     []LogRecord
}

func (tail *logTail) add(record LogRecord) {
	if len(tail.records) < tail.limit {
		tail.records = append(tail.records, record)
		return
	}
	tail.records[tail.next] = record
	tail.next = (tail.next + 1) % tail.limit
}

func (tail *logTail) emit(ctx context.Context, emit func(LogRecord) error) error {
	for i := range tail.records {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := emit(tail.records[(tail.next+i)%len(tail.records)]); err != nil {
			return err
		}
	}
	return nil
}

func matchesLog(record LogRecord, options LogOptions) bool {
	if !options.Since.IsZero() && record.Time.Before(options.Since) || options.Stream != "" && record.Stream != options.Stream {
		return false
	}
	text := record.Text
	if record.Encoding == "base64" {
		data, _ := base64.StdEncoding.DecodeString(record.Data)
		text = string(data)
	}
	if options.Search != "" && !strings.Contains(text, options.Search) {
		return false
	}
	return options.Level == "" || logLevel(text) == options.Level
}

func knownLogLevel(level string) bool {
	switch level {
	case "trace", "debug", "info", "notice", "warn", "warning", "error", "fatal", "critical", "alert", "emergency":
		return true
	}
	return false
}

func logLevel(text string) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &fields) != nil {
		return ""
	}
	for _, name := range []string{"level", "severity"} {
		var value string
		if json.Unmarshal(fields[name], &value) == nil {
			value = strings.ToLower(value)
			if knownLogLevel(value) {
				return value
			}
		}
	}
	return ""
}

type logCursor struct {
	file    *os.File
	info    os.FileInfo
	offset  int64
	pending []byte
}

type logReader struct {
	path    string
	cursors []*logCursor
	last    uint64
}

func (reader *logReader) close() {
	for _, cursor := range reader.cursors {
		_ = cursor.file.Close()
	}
}

func (reader *logReader) poll(ctx context.Context, emit func(LogRecord) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	files, err := snapshotLogs(reader.path)
	if err != nil {
		return err
	}
	retained := make(map[*logCursor]bool)
	for _, file := range files {
		var found *logCursor
		for _, old := range reader.cursors {
			if os.SameFile(old.info, file.info) {
				found = old
				break
			}
		}
		if found != nil {
			_ = file.file.Close()
		} else {
			found = file
			reader.cursors = append(reader.cursors, found)
		}
		retained[found] = true
	}
	for _, cursor := range reader.cursors {
		if err := cursor.read(ctx, func(record LogRecord) error {
			if record.Sequence <= reader.last {
				return nil
			}
			if reader.last != 0 && record.Sequence != reader.last+1 {
				return errors.New("log capture has a sequence gap; unread output may have rotated beyond retention")
			}
			reader.last = record.Sequence
			return emit(record)
		}); err != nil {
			return err
		}
	}
	kept := reader.cursors[:0]
	for _, cursor := range reader.cursors {
		if retained[cursor] {
			kept = append(kept, cursor)
		} else {
			_ = cursor.file.Close()
		}
	}
	reader.cursors = kept
	return nil
}

func snapshotLogs(path string) ([]*logCursor, error) {
	for range 4 {
		var files []*logCursor
		closeFiles := func() {
			for _, file := range files {
				_ = file.file.Close()
			}
		}
		for _, name := range []string{path + ".1", path} {
			f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				closeFiles()
				return nil, fmt.Errorf("open retained log: %w", err)
			}
			info, err := f.Stat()
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
				_ = f.Close()
				closeFiles()
				return nil, errors.New("retained log must be a private regular file")
			}
			files = append(files, &logCursor{file: f, info: info})
		}
		stable := true
		for _, name := range []string{path + ".1", path} {
			info, err := os.Lstat(name)
			found := false
			for _, file := range files {
				if file.file.Name() == name {
					found = err == nil && os.SameFile(info, file.info)
					break
				}
			}
			if os.IsNotExist(err) {
				found = true
				for _, file := range files {
					if file.file.Name() == name {
						found = false
					}
				}
			}
			if err != nil && !os.IsNotExist(err) {
				closeFiles()
				return nil, err
			}
			stable = stable && found
		}
		if stable {
			return files, nil
		}
		closeFiles()
	}
	return nil, errors.New("log capture rotated during inspection; retry reading logs")
}

func (cursor *logCursor) read(ctx context.Context, emit func(LogRecord) error) error {
	info, err := cursor.file.Stat()
	if err != nil {
		return err
	}
	if info.Size() < cursor.offset {
		return errors.New("log capture was truncated while reading")
	}
	input := bufio.NewReaderSize(io.NewSectionReader(cursor.file, cursor.offset, info.Size()-cursor.offset), 64*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		fragment, readErr := input.ReadSlice('\n')
		cursor.offset += int64(len(fragment))
		if len(cursor.pending)+len(fragment) > maxCaptureRecordBytes {
			return errors.New("log capture record exceeds the size limit")
		}
		cursor.pending = append(cursor.pending, fragment...)
		if len(fragment) != 0 && fragment[len(fragment)-1] == '\n' {
			var record LogRecord
			if err := json.Unmarshal(cursor.pending, &record); err != nil {
				return errors.New("malformed log capture record")
			}
			cursor.pending = cursor.pending[:0]
			if err := validateCaptureRecord(record); err != nil {
				return err
			}
			if err := emit(record); err != nil {
				return err
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil && !errors.Is(readErr, bufio.ErrBufferFull) {
			return readErr
		}
	}
}

func validateCaptureRecord(record LogRecord) error {
	if record.Sequence == 0 || record.Time.IsZero() || record.Stream != "stdout" && record.Stream != "stderr" {
		return errors.New("log capture record has invalid metadata")
	}
	if record.Encoding == "" {
		if record.Data != "" || len(record.Text) > MaxLogTextBytes {
			return errors.New("log capture text exceeds the size limit or has invalid encoding")
		}
	} else if record.Encoding == "base64" {
		data, err := base64.StdEncoding.DecodeString(record.Data)
		if err != nil || len(data) > MaxLogTextBytes || record.Text != "" {
			return errors.New("log capture has invalid base64 data")
		}
	} else {
		return errors.New("log capture encoding is unsupported")
	}
	return nil
}
