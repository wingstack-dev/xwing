//go:build linux || darwin

package apprun

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
)

type processMember struct {
	PID   int
	Group int
	Birth string
	Dead  bool
}

func startSupervisor(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

func (s Store) supervisorArgs(sessionID, id string) []string {
	return []string{"__run-supervise", "--root", s.Root, "--session", sessionID, "--run", id}
}

func (s Store) supervisorAlive(record Record) (bool, error) {
	identity := record.Supervisor
	if identity.PID <= 0 || identity.Birth == "" || identity.Binary == "" {
		return false, errors.New("supervisor identity was not recorded")
	}
	member, err := inspectProcess(identity.PID)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrProcessDone) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if member.Dead {
		return false, nil
	}
	if member.Birth != identity.Birth || member.Group != identity.PID {
		return false, errors.New("supervisor PID birth or process group no longer matches")
	}
	binary, err := processBinary(identity.PID)
	if err != nil {
		return supervisorInspectionFailure(identity.PID, err)
	}
	actual, err := os.Stat(binary)
	if err != nil {
		return supervisorInspectionFailure(identity.PID, err)
	}
	expected, err := os.Stat(identity.Binary)
	if err != nil || !os.SameFile(actual, expected) {
		return false, errors.New("supervisor no longer executes its recorded manager image")
	}
	args, err := processArguments(identity.PID)
	if err != nil {
		return supervisorInspectionFailure(identity.PID, err)
	}
	want := append([]string{identity.Binary}, s.supervisorArgs(record.SessionID, record.ID)...)
	if !sameProcessArguments(args, want) {
		return false, errors.New("supervisor arguments do not identify this managed run")
	}
	return true, nil
}

// supervisorInspectionFailure reports a supervisor that exited between identity
// reads as gone, and keeps the lookup error while the process still exists.
func supervisorInspectionFailure(pid int, cause error) (bool, error) {
	member, err := inspectProcess(pid)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrProcessDone) || err == nil && member.Dead {
		return false, nil
	}
	return false, cause
}

func (s Store) signalSupervisor(record Record) error {
	alive, err := s.supervisorAlive(record)
	if err != nil {
		return fmt.Errorf("refusing to signal supervisor: %w", err)
	}
	if !alive {
		return errors.New("supervisor exited without a confirmed terminal receipt")
	}
	return syscall.Kill(record.Supervisor.PID, syscall.SIGTERM)
}

func stopChildGroup() error {
	owner := os.Getpid()
	group, err := syscall.Getpgid(owner)
	if err != nil || group != owner {
		return errors.New("supervisor does not own its process group")
	}
	deadline := time.Now().Add(5 * time.Second)
	term := map[int]string{}
	for {
		members, err := groupMembers(owner)
		if err != nil {
			return err
		}
		if len(members) == 0 {
			return nil
		}
		signal := syscall.SIGTERM
		if time.Now().After(deadline) {
			signal = syscall.SIGKILL
		}
		for _, member := range members {
			if signal == syscall.SIGTERM && term[member.PID] == member.Birth {
				continue
			}
			current, err := inspectProcess(member.PID)
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, os.ErrProcessDone) {
				continue
			}
			if err != nil {
				return err
			}
			if current.Dead || current.Group != owner || current.Birth != member.Birth {
				continue
			}
			if err := syscall.Kill(member.PID, signal); err != nil && !errors.Is(err, syscall.ESRCH) {
				return err
			}
			term[member.PID] = member.Birth
		}
		if time.Now().After(deadline.Add(time.Second)) {
			return errors.New("owned application group did not stop")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func applicationExit(err error) int {
	if err == nil {
		return 0
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return 128 + int(status.Signal())
		}
		return exit.ExitCode()
	}
	return 1
}
