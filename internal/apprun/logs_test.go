package apprun

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func captureRecord(sequence uint64, stream, text string) LogRecord {
	return LogRecord{Sequence: sequence, Time: time.Unix(int64(sequence), 0).UTC(), Stream: stream, Text: text}
}

func appendLog(t *testing.T, path string, records ...LogRecord) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if err := json.NewEncoder(f).Encode(record); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func collectedLogs(t *testing.T, path string, options LogOptions) []LogRecord {
	t.Helper()
	var records []LogRecord
	if err := ReadLogs(context.Background(), path, options, func(record LogRecord) error { records = append(records, record); return nil }); err != nil {
		t.Fatal(err)
	}
	return records
}

func sequences(records []LogRecord) []uint64 {
	result := make([]uint64, len(records))
	for i, record := range records {
		result[i] = record.Sequence
	}
	return result
}

func TestLogsTailAppliesAfterFiltersAndUsesCaptureTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.ndjson")
	appendLog(t, path+".1", captureRecord(1, "stderr", `{"level":"error","message":"needle"}`), captureRecord(2, "stderr", "error needle is plain text"), captureRecord(3, "stderr", `{"severity":"ERROR","time":"1900-01-01","message":"needle"}`))
	appendLog(t, path, captureRecord(4, "stdout", `{"level":"error","message":"needle"}`), captureRecord(5, "stderr", `{"level":"error","message":"Needle"}`), captureRecord(6, "stderr", `{"level":"ERROR","message":"needle"}`), captureRecord(7, "stderr", `{"level":"error","message":"needle"}`))
	var summary LogSummary
	options := LogOptions{Since: time.Unix(3, 0), Stream: "stderr", Level: "error", Search: "needle", Limit: 2, Summary: &summary}
	if got := sequences(collectedLogs(t, path, options)); !reflect.DeepEqual(got, []uint64{6, 7}) {
		t.Fatalf("tail=%v", got)
	}
	if summary != (LogSummary{Matched: 3, Returned: 2, Truncated: true}) {
		t.Fatalf("summary=%+v", summary)
	}
	options.Limit = 0
	if got := sequences(collectedLogs(t, path, options)); !reflect.DeepEqual(got, []uint64{3, 6, 7}) {
		t.Fatalf("all matches=%v", got)
	}
	if summary != (LogSummary{Matched: 3, Returned: 3}) {
		t.Fatalf("summary=%+v", summary)
	}
}

func TestLogsPreserveMalformedApplicationTextAndBinary(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.ndjson")
	broken := captureRecord(1, "stderr", "{bad JSON error\n")
	binary := captureRecord(2, "stdout", "")
	binary.Encoding, binary.Data = "base64", base64.StdEncoding.EncodeToString([]byte{0xff, 'a', 0})
	appendLog(t, path, broken, binary)
	if got := collectedLogs(t, path, LogOptions{}); !reflect.DeepEqual(got, []LogRecord{broken, binary}) {
		t.Fatalf("records changed: %+v", got)
	}
	if got := collectedLogs(t, path, LogOptions{Level: "error"}); len(got) != 0 {
		t.Fatalf("guessed severity for unstructured text: %+v", got)
	}
	if got := sequences(collectedLogs(t, path, LogOptions{Search: "a"})); !reflect.DeepEqual(got, []uint64{1, 2}) {
		t.Fatalf("search=%v", got)
	}
	if logLevel(`{"level":50}`) != "" || logLevel(`{"message":"fatal"}`) != "" || logLevel(`{"severity":"INFO"}`) != "info" {
		t.Fatal("structured level classification is not exact")
	}
}

func TestLogsRejectInvalidOptionsBeforeAccess(t *testing.T) {
	for _, options := range []LogOptions{{Limit: -1}, {Limit: 10001}, {Stream: "both"}, {Level: "probably"}} {
		if err := ValidateLogOptions(options); err == nil {
			t.Fatalf("accepted %+v", options)
		}
		if err := ReadLogs(context.Background(), "/does-not-exist", options, func(LogRecord) error { return nil }); err == nil {
			t.Fatal("reader accepted invalid options")
		}
	}
}

func TestLogsFollowAppendPartialCaptureAndRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.ndjson")
	appendLog(t, path, captureRecord(1, "stdout", "first\n"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	records := make(chan LogRecord, 8)
	done := make(chan error, 1)
	go func() {
		done <- ReadLogs(ctx, path, LogOptions{Limit: 1, Follow: true}, func(record LogRecord) error { records <- record; return nil })
	}()
	awaitLog(t, records, 1)
	next, _ := json.Marshal(captureRecord(2, "stderr", "second\n"))
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(next[:len(next)/2]); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	select {
	case got := <-records:
		t.Fatalf("partial capture emitted: %+v", got)
	default:
	}
	if _, err := f.Write(append(next[len(next)/2:], '\n')); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	awaitLog(t, records, 2)
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	appendLog(t, path, captureRecord(3, "stdout", "third\n"), captureRecord(4, "stderr", "fourth\n"))
	awaitLog(t, records, 3)
	awaitLog(t, records, 4)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("follow exit=%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("follow ignored cancellation")
	}
	select {
	case got := <-records:
		t.Fatalf("duplicate capture: %+v", got)
	default:
	}
}

func awaitLog(t *testing.T, records <-chan LogRecord, want uint64) {
	t.Helper()
	select {
	case got := <-records:
		if got.Sequence != want {
			t.Fatalf("sequence=%d, want%d", got.Sequence, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("did not receive capture%d", want)
	}
}

func TestLogsFollowDrainsFinalWritesAfterTerminalStatus(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.ndjson")
	appendLog(t, path, captureRecord(1, "stdout", "first"))
	options := LogOptions{Follow: true, Done: func() (bool, error) { appendLog(t, path, captureRecord(2, "stdout", "last")); return true, nil }}
	if got := sequences(collectedLogs(t, path, options)); !reflect.DeepEqual(got, []uint64{1, 2}) {
		t.Fatalf("final capture lost: %v", got)
	}
}

func TestLogsFollowReportsRetentionGap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.ndjson")
	appendLog(t, path, captureRecord(1, "stdout", "first"))
	reader := logReader{path: path}
	defer reader.close()
	if err := reader.poll(context.Background(), func(LogRecord) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	appendLog(t, path, captureRecord(4, "stdout", "unread rotation"))
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	appendLog(t, path, captureRecord(5, "stdout", "latest"))
	if err := reader.poll(context.Background(), func(LogRecord) error { return nil }); err == nil || !strings.Contains(err.Error(), "sequence gap") {
		t.Fatalf("gap hidden: %v", err)
	}
}

func TestLogsBoundCaptureRecordsAndRejectUnsafeFiles(t *testing.T) {
	for _, mode := range []string{"malformed", "oversized encoding", "oversized text", "symlink", "public file"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "output.ndjson")
			switch mode {
			case "malformed":
				if err := os.WriteFile(path, []byte("not capture JSON\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "oversized encoding":
				if err := os.WriteFile(path, []byte(strings.Repeat("x", maxCaptureRecordBytes+1)), 0o600); err != nil {
					t.Fatal(err)
				}
			case "oversized text":
				appendLog(t, path, captureRecord(1, "stdout", strings.Repeat("x", MaxLogTextBytes+1)))
			case "symlink":
				target := filepath.Join(t.TempDir(), "foreign")
				appendLog(t, target, captureRecord(1, "stdout", "private"))
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "public file":
				appendLog(t, path, captureRecord(1, "stdout", "secret"))
				if err := os.Chmod(path, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if err := ReadLogs(context.Background(), path, LogOptions{}, func(LogRecord) error { return nil }); err == nil {
				t.Fatalf("accepted %s", mode)
			}
		})
	}
}

func TestLogsLargeInitialHistoryKeepsOnlyLastMatchingRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "output.ndjson")
	for sequence := uint64(1); sequence <= 2000; sequence++ {
		appendLog(t, path, captureRecord(sequence, "stdout", "line"))
	}
	if got := sequences(collectedLogs(t, path, LogOptions{Limit: 3})); !reflect.DeepEqual(got, []uint64{1998, 1999, 2000}) {
		t.Fatalf("tail=%v", got)
	}
	failure := errors.New("output stopped")
	if err := ReadLogs(context.Background(), path, LogOptions{}, func(LogRecord) error { return failure }); !errors.Is(err, failure) {
		t.Fatalf("callback failure=%v", err)
	}
}
