//go:build unix

package env

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// Git children stay in xwing's own process group; their own group would make them
// unreachable from a group kill aimed at xwing.
func TestGitChildStaysInXwingsProcessGroup(t *testing.T) {
	restore := bindForTest(t)
	defer restore()
	repo := initRepoForCancel(t, t.TempDir())

	// hack: an alias runs in a shell git forks, which inherits git's group, so the number it
	// reports is the group the child under test landed in.
	out, err := git(repo, "-c", `alias.reportpgid=!ps -o pgid= -p $$`, "reportpgid")
	if err != nil {
		t.Fatalf("could not ask a git child for its process group: %v", err)
	}
	reported, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil {
		t.Fatalf("a git child reported %q, which is not a process group: %v", out, err)
	}
	mine, err := syscall.Getpgid(os.Getpid())
	if err != nil {
		t.Fatalf("could not read xwing's own process group: %v", err)
	}
	if reported != mine {
		t.Fatalf("a git child ran in process group %d while xwing is in %d; a group kill aimed at xwing would miss it",
			reported, mine)
	}
}

func assertKilledByCancellation(t *testing.T, err error) {
	t.Helper()
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("canceled git error = %v, want the child's own exit status", err)
	}
	status, ok := exitErr.Sys().(syscall.WaitStatus)
	if !ok {
		t.Fatalf("canceled git child left no wait status: %v", exitErr)
	}
	if !status.Signaled() {
		t.Fatalf("canceled git child exited on its own with %d; cancellation is not what stopped it", status.ExitStatus())
	}
}
