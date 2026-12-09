package staleness

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"time"
)

// NoticeInterval is how often one source checkout may print the stale-binary
// notice.
const NoticeInterval = time.Hour

// NoticeDue reports whether the notice for key may print again. It reads one
// file's modification time, so a suppressed notice costs no git call. A missing
// or unreadable stamp reads as due: the notice matters more than the throttle.
func NoticeDue(stateDir, key string, now time.Time) bool {
	info, err := os.Stat(noticeStampPath(stateDir, key))
	if err != nil {
		return true
	}
	return now.Sub(info.ModTime()) >= NoticeInterval
}

// MarkNoticed records that the notice for key printed at now. Every failure is
// swallowed: an unwritable state directory means the notice repeats, never that
// the command the user ran fails.
func MarkNoticed(stateDir, key string, now time.Time) {
	path := noticeStampPath(stateDir, key)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	if err := file.Close(); err != nil {
		return
	}
	_ = os.Chtimes(path, now, now)
}

// The key is hashed because it is a filesystem path, which cannot be a file name
// on its own.
func noticeStampPath(stateDir, key string) string {
	sum := sha256.Sum256([]byte(key))
	return filepath.Join(stateDir, "notices", hex.EncodeToString(sum[:8])+".stamp")
}
