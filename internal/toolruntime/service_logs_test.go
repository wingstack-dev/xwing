package toolruntime

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServiceLogsBoundHistoryAndOversizedLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 2*serviceLogWindow)+"\nlast\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var lines []serviceLogRecord

	if err := streamServiceLog(context.Background(), path, 40, false, func(line serviceLogRecord) error { lines = append(lines, line); return nil }); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("missing history bound: %v", err)
	}
	if len(lines) != 0 {
		t.Fatal("size failure emitted partial history")
	}
	if err := streamServiceLog(context.Background(), path, 1, false, func(line serviceLogRecord) error { lines = append(lines, line); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || lines[0].Line != "last" {
		t.Fatalf("bounded tail: %+v", lines)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("x", serviceLogLine+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	lines = nil
	if err := streamServiceLog(context.Background(), path, 40, false, func(line serviceLogRecord) error { lines = append(lines, line); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 1 || len(lines[0].Line) != serviceLogLine || !lines[0].Truncated {
		t.Fatal("oversized line not marked bounded")
	}
	lines = nil
	if err := streamServiceLog(context.Background(), path, 0, false, func(line serviceLogRecord) error { lines = append(lines, line); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(lines) != 0 {
		t.Fatal("limit0 emitted historical lines")
	}
}

func TestServiceLogFollowRetainsPartialAndCancelsDuringAvailableData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "service.log")
	if err := os.WriteFile(path, []byte("ready\npart"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	output := make(chan serviceLogRecord, 4)
	done := make(chan error, 1)
	go func() {
		done <- streamServiceLog(ctx, path, 40, true, func(line serviceLogRecord) error {
			output <- line
			if line.Line == "partial" {
				cancel()
			}
			return nil
		})
	}()
	select {
	case line := <-output:
		if line.Line != "ready" {
			t.Fatal(line)
		}
	case <-ctx.Done():
		t.Fatal("missing history")
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.WriteString("ial\nafter\n" + strings.Repeat("more\n", 1000)); err != nil {
		t.Fatal(err)
	}
	f.Close()
	select {
	case line := <-output:
		if line.Line != "partial" {
			t.Fatalf("split logical line: %+v", line)
		}
	case <-time.After(time.Second):
		t.Fatal("missing continuation")
	}
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("continuous data ignored cancellation")
	}
	if len(output) != 0 {
		t.Fatal("emitted after cancellation")
	}
}
