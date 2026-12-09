//go:build !unix

package env

import "os"

// fileUsage reports a file's length and no link count where the platform
// exposes neither blocks nor links, so each file counts at its full size.
func fileUsage(info os.FileInfo) (int64, inodeKey, uint64) {
	return info.Size(), inodeKey{}, 0
}

func sameDevice(os.FileInfo, os.FileInfo) bool { return false }

func ownedByUser(os.FileInfo) bool { return false }

func fileOwner(os.FileInfo) string { return "" }
