package apprun

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

func inspectProcess(pid int) (processMember, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return processMember{}, processLookupError(err)
	}
	end := strings.LastIndexByte(string(data), ')')
	if end < 0 {
		return processMember{}, fmt.Errorf("malformed process identity for %d", pid)
	}
	fields := strings.Fields(string(data[end+1:]))
	if len(fields) < 20 {
		return processMember{}, fmt.Errorf("incomplete process identity for %d", pid)
	}
	group, err := strconv.Atoi(fields[2])
	if err != nil {
		return processMember{}, err
	}
	return processMember{PID: pid, Group: group, Birth: fields[19], Dead: fields[0] == "Z"}, nil
}

func processLookupError(err error) error {
	if errors.Is(err, syscall.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}

func processBinary(pid int) (string, error) {
	return os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
}

func processArguments(pid int) ([]string, error) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"), nil
}

func sameProcessArguments(actual, expected []string) bool { return slices.Equal(actual, expected) }

func groupMembers(group int) ([]processMember, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var members []processMember
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid == os.Getpid() {
			continue
		}
		member, err := inspectProcess(pid)
		if os.IsNotExist(err) || errors.Is(err, os.ErrProcessDone) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if member.Group == group && !member.Dead {
			members = append(members, member)
		}
	}
	return members, nil
}
