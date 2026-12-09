//go:build linux || darwin

package apprun

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func exitedProcess(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestSupervisorInspectionFailureConfirmsProcessExit(t *testing.T) {
	cause := errors.New("exit status 1")
	if alive, err := supervisorInspectionFailure(exitedProcess(t), cause); alive || err != nil {
		t.Fatalf("exited supervisor reported uncertain: alive=%v err=%v", alive, err)
	}
	if alive, err := supervisorInspectionFailure(os.Getpid(), cause); alive || !errors.Is(err, cause) {
		t.Fatalf("live process inspection error was discarded: alive=%v err=%v", alive, err)
	}
}

func TestObservedRunUsesReceiptWrittenAfterItWasRead(t *testing.T) {
	store := Store{Root: canonicalTempDir(t)}
	code := 7
	final := Record{
		Version: 1, ID: "run-receipt", Name: "app", SessionID: "fixture-session", Status: StatusExited,
		CreatedAt: time.Now().UTC(), FinishedAt: time.Now().UTC(), ExitCode: &code,
		Supervisor: ProcessIdentity{PID: exitedProcess(t), Birth: "recorded", Binary: "/bin/sh"},
	}
	if err := os.Mkdir(filepath.Join(store.Root, final.SessionID), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.create(final); err != nil {
		t.Fatal(err)
	}
	stale := final
	stale.Status, stale.FinishedAt, stale.ExitCode = StatusRunning, time.Time{}, nil
	got := store.observed(stale)
	if got.Status != StatusExited || got.ExitCode == nil || *got.ExitCode != code {
		t.Fatalf("receipt lost to a stale read: %+v", got)
	}
	unrecognized := final
	unrecognized.Status = "invented"
	if err := store.write(unrecognized); err != nil {
		t.Fatal(err)
	}
	if got = store.observed(stale); got.Status != StatusExited || got.ExitCode != nil {
		t.Fatalf("unrecognized receipt settled the run: %+v", got)
	}
}
