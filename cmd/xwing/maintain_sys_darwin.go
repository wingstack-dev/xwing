//go:build darwin

package main

import (
	"encoding/binary"
	"os"
	"os/exec"

	"golang.org/x/sys/unix"
)

func lowerMaintainPriority() {
	_ = unix.Setpriority(unix.PRIO_PROCESS, 0, 10)
}

func backgroundMaintainCommand(exe string) *exec.Cmd {
	if _, err := os.Stat("/usr/sbin/taskpolicy"); err == nil {
		return exec.Command("/usr/sbin/taskpolicy", "-b", exe, maintainBackgroundCommand)
	}
	return exec.Command(exe, maintainBackgroundCommand)
}

func hostLoad1() (float64, bool) {
	raw, err := unix.SysctlRaw("vm.loadavg")
	if err != nil || len(raw) < 24 {
		return 0, false
	}
	ldavg0 := binary.LittleEndian.Uint32(raw[0:4])
	fscale := binary.LittleEndian.Uint64(raw[16:24])
	if fscale == 0 {
		return 0, false
	}
	return float64(ldavg0) / float64(fscale), true
}
