//go:build unix

package env

import (
	"os"
	"os/user"
	"strconv"
	"syscall"
)

// fileUsage reports the bytes a file's blocks occupy, which is what removing
// its last link frees: a sparse or preallocated file differs from its length.
func fileUsage(info os.FileInfo) (int64, inodeKey, uint64) {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return info.Size(), inodeKey{}, 0
	}
	key := inodeKey{dev: uint64(stat.Dev), ino: uint64(stat.Ino)} //nolint:unconvert // Stat_t field widths differ across unix platforms
	return int64(stat.Blocks) * 512, key, uint64(stat.Nlink)      //nolint:unconvert // Stat_t field widths differ across unix platforms
}

func sameDevice(a, b os.FileInfo) bool {
	left, ok := a.Sys().(*syscall.Stat_t)
	right, rightOK := b.Sys().(*syscall.Stat_t)
	return ok && rightOK && left.Dev == right.Dev
}

func ownedByUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == os.Getuid()
}

// fileOwner names the account that owns info, or "" when it cannot be told.
func fileOwner(info os.FileInfo) string {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return ""
	}
	id := strconv.FormatUint(uint64(stat.Uid), 10)
	if account, err := user.LookupId(id); err == nil {
		return account.Username
	}
	return "uid " + id
}
