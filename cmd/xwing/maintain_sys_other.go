//go:build !darwin && !linux

package main

import "os/exec"

func lowerMaintainPriority() {}

func backgroundMaintainCommand(exe string) *exec.Cmd {
	return exec.Command(exe, maintainBackgroundCommand)
}

func hostLoad1() (float64, bool) {
	return 0, false
}
