package apprun

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func inspectProcess(pid int) (processMember, error) {
	cmd := exec.Command("/bin/ps", "-p", strconv.Itoa(pid), "-o", "pgid=,stat=,lstart=")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
			return processMember{}, os.ErrProcessDone
		}
		return processMember{}, err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 7 {
		return processMember{}, fmt.Errorf("incomplete process identity for %d", pid)
	}
	group, err := strconv.Atoi(fields[0])
	if err != nil {
		return processMember{}, err
	}
	return processMember{PID: pid, Group: group, Birth: strings.Join(fields[2:], " "), Dead: strings.HasPrefix(fields[1], "Z")}, nil
}

func processBinary(pid int) (string, error) {
	cmd := exec.Command("/bin/ps", "-p", strconv.Itoa(pid), "-o", "comm=")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	return strings.TrimSpace(string(out)), err
}

func processArguments(pid int) ([]string, error) {
	cmd := exec.Command("/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "command=")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	return []string{strings.TrimSpace(string(out))}, err
}

func sameProcessArguments(actual, expected []string) bool {
	return len(actual) == 1 && actual[0] == strings.Join(expected, " ")
}

func groupMembers(group int) ([]processMember, error) {
	cmd := exec.Command("/bin/ps", "-axo", "pid=,pgid=")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var members []processMember
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, _ := strconv.Atoi(fields[0])
		pgid, _ := strconv.Atoi(fields[1])
		if pgid != group || pid == os.Getpid() || pid == cmd.Process.Pid {
			continue
		}
		member, err := inspectProcess(pid)
		if os.IsNotExist(err) || err == os.ErrProcessDone {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !member.Dead {
			members = append(members, member)
		}
	}
	return members, nil
}
