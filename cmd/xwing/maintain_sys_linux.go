//go:build linux

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func lowerMaintainPriority() {
	_ = unix.Setpriority(unix.PRIO_PROCESS, 0, 10)
	// perf: ioprio_set(IOPRIO_WHO_PROCESS=1, 0, IOPRIO_CLASS_IDLE=3 << 13) yields disk I/O to builds and tests.
	_, _, _ = unix.Syscall(unix.SYS_IOPRIO_SET, 1, 0, 3<<13)
}

func backgroundMaintainCommand(exe string) *exec.Cmd {
	return exec.Command(exe, maintainBackgroundCommand)
}

func hostLoad1() (float64, bool) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0, false
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
