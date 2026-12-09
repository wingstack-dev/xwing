//go:build linux

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type serveHandle struct{ fd int }

func serveProcessSupported() error {
	fd, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		return fmt.Errorf("managed dashboard lifecycle requires Linux pidfds: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	return unix.PidfdSendSignal(fd, 0, nil, 0)
}

func startServeCommand(cmd *exec.Cmd) (*serveHandle, error) {
	fd := -1
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, PidFD: &fd}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if fd < 0 {
		return nil, errors.New("dashboard start did not retain a process handle")
	}
	return &serveHandle{fd: fd}, nil
}

func (h *serveHandle) close() { _ = unix.Close(h.fd) }
func (h *serveHandle) alive() (bool, error) {
	poll := []unix.PollFd{{Fd: int32(h.fd), Events: unix.POLLIN}}
	_, err := unix.Poll(poll, 0)
	if err != nil {
		return false, err
	}
	return poll[0].Revents == 0, nil
}

func serveProcessBirth(pid int) (string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return "", errors.New("malformed dashboard process identity")
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 {
		return "", errors.New("short dashboard process identity")
	}
	return fields[19], nil
}

func serveBoot() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	boot := strings.TrimSpace(string(data))
	if boot == "" {
		return "", errors.New("linux boot identity unavailable")
	}
	return boot, nil
}

func identifyServeProcess(h *serveHandle, pid int) (serveReceipt, error) {
	receipt := serveReceipt{PID: pid}
	var err error
	receipt.Birth, err = serveProcessBirth(pid)
	if err != nil {
		return receipt, err
	}
	receipt.Boot, err = serveBoot()
	if err != nil {
		return receipt, err
	}
	receipt.Build = serveBuild(fmt.Sprintf("/proc/%d/exe", pid))
	if receipt.Build.SHA256 == "" {
		return receipt, errors.New("cannot identify executing dashboard artifact")
	}
	if alive, err := h.alive(); err != nil || !alive {
		return receipt, errors.Join(errors.New("dashboard exited during startup"), err)
	}
	return receipt, nil
}

func openServeProcess(receipt serveReceipt) (*serveHandle, error) {
	boot, err := serveBoot()
	if err != nil {
		return nil, err
	}
	if receipt.Boot != boot {
		return nil, nil
	}
	fd, err := unix.PidfdOpen(receipt.PID, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	handle := &serveHandle{fd: fd}
	fail := func(err error) (*serveHandle, error) { handle.close(); return nil, err }
	alive, err := handle.alive()
	if err != nil {
		return fail(err)
	}
	if !alive {
		return fail(nil)
	}
	birth, err := serveProcessBirth(receipt.PID)
	build := serveBuild(fmt.Sprintf("/proc/%d/exe", receipt.PID))
	alive, pollErr := handle.alive()
	if pollErr != nil {
		return fail(pollErr)
	}
	if !alive {
		return fail(nil)
	}
	if err != nil || birth != receipt.Birth || build.SHA256 == "" || build.SHA256 != receipt.Build.SHA256 {
		return fail(errors.New("live process does not match the dashboard's recorded birth and executing artifact; refusing mutation"))
	}
	return handle, nil
}

func (h *serveHandle) stop(ctx context.Context) error {
	if err := unix.PidfdSendSignal(h.fd, unix.SIGTERM, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
		return err
	}
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	forced := false
	for {
		alive, err := h.alive()
		if err != nil {
			return err
		}
		if !alive {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			if forced {
				return errors.New("dashboard process did not exit after SIGKILL")
			}
			if err := unix.PidfdSendSignal(h.fd, unix.SIGKILL, nil, 0); err != nil && !errors.Is(err, unix.ESRCH) {
				return err
			}
			forced = true
			deadline.Reset(3 * time.Second)
		case <-ticker.C:
		}
	}
}
