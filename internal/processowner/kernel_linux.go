//go:build linux

package processowner

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// Supported verifies the protected process-handle operations without spawning a payload.
func Supported() error {
	if err := verifyProcView(); err != nil {
		return err
	}
	fd, err := unix.PidfdOpen(os.Getpid(), 0)
	if err != nil {
		return fmt.Errorf("protected candidate execution requires Linux pidfds: %w", err)
	}
	defer func() { cleanupError("close process handle", unix.Close(fd)) }()
	if err = unix.PidfdSendSignal(fd, 0, nil, 0); err != nil {
		return fmt.Errorf("protected candidate signaling unavailable: %w", err)
	}
	return nil
}

func spawnOwner(files []*os.File) (*os.Process, error) {
	return os.StartProcess("/proc/self/exe", []string{"xwing", HelperArgument}, &os.ProcAttr{Env: []string{"PATH=/usr/bin:/bin", "GOMAXPROCS=2"}, Files: files, Sys: &syscall.SysProcAttr{Setsid: true}})
}

func openRecord(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

func bootIdentity() (string, error) {
	data, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", errors.New("kernel boot identity missing")
	}
	return value, nil
}

type processSnapshot struct {
	PID, Parent, Session int
	Birth                string
}

func snapshot(pid int) (processSnapshot, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return processSnapshot{}, err
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return processSnapshot{}, errors.New("malformed process identity")
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 {
		return processSnapshot{}, errors.New("short process identity")
	}
	parent, e := strconv.Atoi(fields[1])
	if e != nil {
		return processSnapshot{}, e
	}
	session, e := strconv.Atoi(fields[3])
	if e != nil {
		return processSnapshot{}, e
	}
	return processSnapshot{PID: pid, Parent: parent, Session: session, Birth: fields[19]}, nil
}

func verifyOwner(saved record) error {
	if err := verifyProcView(); err != nil {
		return err
	}
	actual, err := snapshot(saved.Status.OwnerPID)
	if err != nil {
		return fmt.Errorf("retained owner unavailable: %w", err)
	}
	boot, err := bootIdentity()
	if err != nil {
		return err
	}
	if actual.Birth != saved.OwnerBirth || actual.Session != actual.PID || boot != saved.Boot {
		return errors.New("retained owner identity changed")
	}
	return nil
}

func verifyPeer(conn net.Conn, saved record) error {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return errors.New("owner control transport is not Unix")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return err
	}
	var peer *unix.Ucred
	var peerErr error
	if err = raw.Control(func(fd uintptr) { peer, peerErr = unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED) }); err != nil {
		return err
	}
	if peerErr != nil {
		return peerErr
	}
	if int(peer.Pid) != saved.Status.OwnerPID || int(peer.Uid) != os.Geteuid() {
		return errors.New("owner control peer identity changed")
	}
	return nil
}

func initializeOwner() (processSnapshot, string, error) {
	if err := Supported(); err != nil {
		return processSnapshot{}, "", err
	}
	own, err := snapshot(os.Getpid())
	if err != nil {
		return own, "", err
	}
	if own.Session != own.PID {
		return own, "", errors.New("native owner must lead a private session")
	}
	if err = unix.Prctl(unix.PR_SET_CHILD_SUBREAPER, 1, 0, 0, 0); err != nil {
		return own, "", fmt.Errorf("enable descendant reaping: %w", err)
	}
	boot, err := bootIdentity()
	return own, boot, err
}

func sweep(owner int, signal unix.Signal, sent map[string]bool, deadline time.Time) (int, error) {
	if err := verifyProcView(); err != nil {
		return 0, err
	}
	directory, err := os.Open("/proc")
	if err != nil {
		return 0, err
	}
	defer directory.Close()
	members := 0
	for {
		entries, readErr := directory.ReadDir(256)
		for _, entry := range entries {
			if !deadline.IsZero() && time.Now().After(deadline) {
				return members, errors.New("cleanup inspection deadline reached")
			}
			pid, err := strconv.Atoi(entry.Name())
			if err != nil || pid == owner {
				continue
			}
			before, err := snapshot(pid)
			if err != nil {
				continue
			}
			if before.Session != owner && before.Parent != owner {
				continue
			}
			members++
			key := strconv.Itoa(pid) + "/" + before.Birth
			if signal == 0 || signal == unix.SIGTERM && sent[key] {
				continue
			}
			fd, err := unix.PidfdOpen(pid, 0)
			if errors.Is(err, unix.ESRCH) {
				continue
			}
			if err != nil {
				return members, err
			}
			after, e := snapshot(pid)
			if e == nil && after.Birth == before.Birth && (after.Session == owner || after.Parent == owner) {
				e = unix.PidfdSendSignal(fd, signal, nil, 0)
				if e == nil && signal == unix.SIGTERM && len(sent) < 8192 {
					sent[key] = true
				}
			}
			cleanupError("close member handle", unix.Close(fd))
			if e != nil && !errors.Is(e, unix.ESRCH) && !errors.Is(e, os.ErrNotExist) {
				return members, e
			}
		}
		if errors.Is(readErr, io.EOF) {
			return members, nil
		}
		if readErr != nil {
			return members, readErr
		}
	}
}

func reap(primary int, status *Status) (bool, error) {
	for n := 0; n < 1024; n++ {
		var wait unix.WaitStatus
		pid, err := unix.Wait4(-1, &wait, unix.WNOHANG|unix.WALL, nil)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if errors.Is(err, unix.ECHILD) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		if pid == 0 {
			return false, nil
		}
		recordPrimaryExit(primary, pid, wait, status)
	}
	return false, nil
}

func initialRecord(cfg *launch, pid int) error {
	own, err := snapshot(pid)
	if err != nil {
		return err
	}
	if own.Session != pid {
		return errors.New("retained owner did not establish its private session")
	}
	boot, err := bootIdentity()
	if err != nil {
		return err
	}
	cfg.Record.OwnerBirth = own.Birth
	cfg.Record.Boot = boot
	cfg.Record.Status = Status{Identity: Identity{OwnerPID: pid, Binary: cfg.Path}, Phase: "starting"}
	return nil
}

func verifyProcView() error {
	var fs unix.Statfs_t
	if err := unix.Statfs("/proc", &fs); err != nil {
		return err
	}
	if fs.Type != unix.PROC_SUPER_MAGIC {
		return errors.New("protected execution requires a procfs process view")
	}
	data, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return err
	}
	if err = matchingProcPID(data, os.Getpid()); err != nil {
		return err
	}
	status, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return err
	}
	return matchingProcNamespace(status, os.Getpid())
}

func matchingProcPID(data []byte, expected int) error {
	field, _, found := strings.Cut(string(data), " ")
	pid, err := strconv.Atoi(field)
	if !found || err != nil || pid != expected {
		return errors.New("procfs does not match the current PID namespace")
	}
	return nil
}

func recordPrimaryExit(primary, pid int, wait unix.WaitStatus, status *Status) {
	if pid == primary && !status.ExitKnown && (wait.Exited() || wait.Signaled()) {
		status.ExitKnown = true
		status.PayloadAlive = false
		if wait.Signaled() {
			status.Signal = int(wait.Signal())
			status.ExitCode = 128 + status.Signal
		} else {
			status.ExitCode = wait.ExitStatus()
		}
	}
}

func matchingProcNamespace(data []byte, expected int) error {
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "NStgid:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "NStgid:"))
		if len(fields) != 1 {
			return errors.New("procfs exposes a different PID namespace mapping")
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid != expected {
			return errors.New("procfs PID namespace mapping is inconsistent")
		}
		return nil
	}
	return errors.New("procfs PID namespace mapping is unavailable")
}

func releaseDeadOwner(saved record) (bool, error) {
	if err := verifyProcView(); err != nil {
		return false, err
	}
	if saved.OwnerBirth == "" || saved.Boot == "" {
		return false, nil
	}
	boot, err := bootIdentity()
	if err != nil {
		return false, err
	}
	if boot != saved.Boot {
		return true, nil
	}
	if _, err := snapshot(saved.Status.OwnerPID); !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return false, err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		actual, err := snapshot(pid)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, err
		}
		if actual.Session == saved.Status.OwnerPID || actual.Parent == saved.Status.OwnerPID || (pid == saved.Status.PID && actual.Birth == saved.Status.Birth) {
			return false, nil
		}
	}
	return true, nil
}
