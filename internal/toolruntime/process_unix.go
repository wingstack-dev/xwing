//go:build linux || darwin

package toolruntime

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

func lockRuntime(ctx context.Context, root string) (func(), error) {
	path := filepath.Join(root, "runtime.lock")
	if err := noSymlink(path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); _ = f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func runtimeLockHeld(root string) (bool, error) {
	if err := noSymlink(filepath.Join(root, "runtime.lock")); err != nil {
		return false, err
	}
	f, err := os.OpenFile(filepath.Join(root, "runtime.lock"), os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false, nil
}

func legacyServiceAlive(info processInfo) (bool, error) {
	if info.PID == 0 {
		return false, nil
	}
	birth, err := processBirth(info.PID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrProcessDone) || errors.Is(syscall.Kill(info.PID, 0), syscall.ESRCH) {
			return false, nil
		}
		return false, fmt.Errorf("cannot verify candidate process %d: %w", info.PID, err)
	}
	if birth != info.Birth {
		return false, fmt.Errorf("process %d no longer matches its recorded birth", info.PID)
	}
	binary, err := processExecutable(info.PID)
	if err != nil {
		return serviceInspectionFailure(info.PID, err)
	}
	actual, actualErr := os.Stat(binary)
	expected, expectedErr := os.Stat(info.Binary)
	if actualErr != nil || expectedErr != nil || !os.SameFile(actual, expected) {
		return serviceInspectionFailure(info.PID, fmt.Errorf("process %d does not execute its recorded candidate binary", info.PID))
	}
	group, err := syscall.Getpgid(info.PID)
	if err != nil || group != info.PID {
		return serviceInspectionFailure(info.PID, fmt.Errorf("process %d no longer owns its process group", info.PID))
	}
	return true, nil
}

func serviceInspectionFailure(pid int, cause error) (bool, error) {
	// safety: shutdown can finish between the birth, executable, and group reads.
	_, err := processBirth(pid)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrProcessDone) {
		return false, nil
	}
	return false, cause
}
