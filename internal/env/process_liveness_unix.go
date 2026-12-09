//go:build !windows

package env

import (
	"errors"
	"os"
	"syscall"
)

func platformProcessLiveness(pid int) processLiveness {
	process, err := os.FindProcess(pid)
	if err != nil {
		return processUnknown
	}
	err = process.Signal(syscall.Signal(0))
	switch {
	case err == nil, errors.Is(err, syscall.EPERM):
		return processLive
	case errors.Is(err, os.ErrProcessDone), errors.Is(err, syscall.ESRCH):
		return processDead
	default:
		return processUnknown
	}
}
