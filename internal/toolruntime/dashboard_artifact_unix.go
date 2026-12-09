//go:build linux || darwin

package toolruntime

import (
	"os"
	"syscall"
)

func openServiceArtifact(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
