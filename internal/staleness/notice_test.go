package staleness

import (
	"path/filepath"
	"testing"
	"time"
)

func TestNoticeThrottlesPerSourceCheckout(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC)
	source := "/Users/x/code/xwing"

	if !NoticeDue(dir, source, start) {
		t.Fatal("the first notice must be due")
	}
	MarkNoticed(dir, source, start)

	if NoticeDue(dir, source, start.Add(NoticeInterval-time.Second)) {
		t.Error("a notice inside the interval must stay suppressed")
	}
	if !NoticeDue(dir, source, start.Add(NoticeInterval)) {
		t.Error("a notice at the interval boundary must be due again")
	}
	if !NoticeDue(dir, "/Users/x/code/other", start) {
		t.Error("a different source checkout has its own stamp")
	}
}

func TestNoticeIsDueWhenTheStateDirectoryIsUnusable(t *testing.T) {
	unusable := filepath.Join(t.TempDir(), "missing", "deeper")
	now := time.Now()
	MarkNoticed(unusable+"\x00", "/src", now)
	if !NoticeDue(unusable, "/src", now) {
		t.Error("an unreadable stamp must read as due rather than silencing the notice")
	}
}
