//go:build linux || darwin

package toolruntime

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func legacyInactive(s Spec) error {
	if err := validateSpec(s); err != nil {
		return err
	}
	if _, err := os.Stat(s.RuntimeRoot); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	lockPath := filepath.Join(s.RuntimeRoot, "runtime.lock")
	if err := noSymlink(lockPath); err != nil {
		return err
	}
	lock, err := os.OpenFile(lockPath, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err == nil {
		defer lock.Close()
		info, err := lock.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("legacy runtime lock is not a regular file")
		}
		if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			return errors.New("legacy runtime is active; its owner must finish first")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var lease invocationLease
	if present, err := readRuntimeJSON(filepath.Join(s.RuntimeRoot, "invocation.json"), &lease, 4096); err != nil {
		return err
	} else if present {
		return errors.New("retained legacy invocation lease cannot prove descendant cleanup; inspect its existing owner")
	}
	var dashboard struct{ Dashboard, Daemon processInfo }
	if present, err := readRuntimeJSON(dashboardPath(s), &dashboard, 8192); err != nil {
		return err
	} else if present {
		for _, p := range []processInfo{dashboard.Dashboard, dashboard.Daemon} {
			if p.PID <= 0 || p.Birth == "" || p.Binary != s.Binary {
				return errors.New("legacy dashboard ownership is incomplete")
			}
			if err = legacyGroupAbsent(p.PID); err != nil {
				return err
			}
		}
	}
	var daemon processInfo
	if present, err := readRuntimeJSON(filepath.Join(s.RuntimeRoot, "daemon.json"), &daemon, 4096); err != nil {
		return err
	} else if present {
		if daemon.PID <= 0 || daemon.Birth == "" || daemon.Binary != s.Binary {
			return errors.New("legacy daemon ownership is incomplete")
		}
		if err = legacyGroupAbsent(daemon.PID); err != nil {
			return err
		}
	}
	if s.Tool != "sparkwing" {
		return nil
	}
	pidPath := filepath.Join(s.RuntimeRoot, "home", ".sparkwing", "dashboard.pid")
	if pid, err := legacyPID(pidPath); err != nil {
		return err
	} else if pid > 0 {
		if err = legacyGroupAbsent(pid); err != nil {
			return err
		}
	}
	description, err := Describe(s)
	if err != nil {
		return err
	}
	if err = noSymlink(description.DaemonSocket); err != nil {
		return err
	}
	endpoint, err := os.Lstat(description.DaemonSocket)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if endpoint.Mode()&os.ModeSocket == 0 {
		return errors.New("legacy daemon endpoint is not a socket")
	}
	connection, err := net.DialTimeout("unix", description.DaemonSocket, 200*time.Millisecond)
	if err == nil {
		return errors.Join(errors.New("legacy daemon socket is active; its existing owner must stop it"), connection.Close())
	}
	if !errors.Is(err, syscall.ECONNREFUSED) && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("legacy daemon endpoint is unverified: %w", err)
	}
	return nil
}

func legacyGroupAbsent(pid int) error {
	if pid <= 0 {
		return errors.New("legacy process group is invalid")
	}
	err := syscall.Kill(-pid, 0)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return fmt.Errorf("legacy process group %d remains live or unverified; no signal was sent", pid)
}

func legacyPID(path string) (int, error) {
	if err := noSymlink(path); err != nil {
		return 0, err
	}
	f, err := openServiceArtifact(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > 128 {
		return 0, errors.New("legacy PID file is not bounded regular metadata")
	}
	data, err := io.ReadAll(io.LimitReader(f, 129))
	if err != nil {
		return 0, err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return 0, errors.New("legacy PID file is invalid")
	}
	return pid, nil
}
