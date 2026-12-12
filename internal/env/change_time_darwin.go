package env

import (
	"io/fs"
	"syscall"
	"time"
)

// changeTime reports when the file's inode last changed, which tools copying
// a file with its old modification time cannot set back.
func changeTime(info fs.FileInfo) time.Time {
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		return time.Unix(stat.Ctimespec.Unix())
	}
	return info.ModTime()
}
