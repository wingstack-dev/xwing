//go:build windows

package env

import (
	"errors"
	"syscall"
)

func platformProcessLiveness(pid int) processLiveness {
	handle, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		if errors.Is(err, syscall.EINVAL) {
			return processDead
		}
		return processUnknown
	}
	defer syscall.CloseHandle(handle)

	var exitCode uint32
	err = syscall.GetExitCodeProcess(handle, &exitCode)
	return windowsExitCodeLiveness(exitCode, err)
}
