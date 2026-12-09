//go:build linux || darwin

package toolruntime

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestServiceInspectionFailureConfirmsProcessExit(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	alive, err := serviceInspectionFailure(cmd.Process.Pid, &os.PathError{Op: "readlink", Path: "process executable", Err: os.ErrNotExist})
	if alive || err != nil {
		t.Fatalf("confirmed exit retained lookup error: alive=%v err=%v", alive, err)
	}
}

func TestServiceInspectionFailurePreservesLiveProcessErrors(t *testing.T) {
	for _, cause := range []error{os.ErrNotExist, os.ErrPermission, errors.New("candidate binary differs"), errors.New("process group differs")} {
		alive, err := serviceInspectionFailure(os.Getpid(), cause)
		if alive || !errors.Is(err, cause) {
			t.Fatalf("live process inspection error was discarded: alive=%v err=%v cause=%v", alive, err, cause)
		}
	}
}
