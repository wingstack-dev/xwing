package toolruntime

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestProcessBirthReportsOnlyAConfirmedMissingProcessAsGone(t *testing.T) {
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := processBirth(cmd.Process.Pid); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("reaped process was not reported missing: %v", err)
	}
	// safety: ps rejects this ID with a diagnostic, so the inspection failed rather than finding no process.
	if _, err := processBirth(1 << 30); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed inspection was reported as a missing process: %v", err)
	}
}
