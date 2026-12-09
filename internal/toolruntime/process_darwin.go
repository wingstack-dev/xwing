package toolruntime

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func configureProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func processBirth(pid int) (string, error) {
	cmd := exec.Command("/bin/ps", "-p", fmt.Sprint(pid), "-o", "lstart=")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	birth := strings.TrimSpace(string(out))
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && birth == "" && len(bytes.TrimSpace(exit.Stderr)) == 0 {
		// hack: ps exits 1 with no row and no diagnostic only when no process has this ID.
		return "", fmt.Errorf("process %d: %w", pid, os.ErrNotExist)
	}
	if err != nil {
		return "", err
	}
	if birth == "" {
		return "", malformedProcess(pid)
	}
	return birth, nil
}

func processExecutable(pid int) (string, error) {
	cmd := exec.Command("/bin/ps", "-p", fmt.Sprint(pid), "-o", "comm=")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}
