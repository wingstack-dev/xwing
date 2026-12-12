//go:build !linux && !darwin

package env

import (
	"io/fs"
	"time"
)

// changeTime falls back to the modification time where Xwing reads no inode
// change time.
func changeTime(info fs.FileInfo) time.Time {
	return info.ModTime()
}
