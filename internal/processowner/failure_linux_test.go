//go:build linux

package processowner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type failingInput struct{ err error }

func (r failingInput) Read([]byte) (int, error) { return 0, r.err }

func TestInputFailureIsPreserved(t *testing.T) {
	failure := errors.New("synthetic input failed")
	command := exec.Command("sh", "-c", "cat >/dev/null")
	command.Stdin = failingInput{failure}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := Run(ctx, command, ownerOptions(t))
	if !errors.Is(err, failure) {
		t.Fatalf("stdin failure lost: %v", err)
	}
}

func TestCancelledRegistrationNeverDispatches(t *testing.T) {
	options := ownerOptions(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	options.Register = func(Reference) error { cancel(); return nil }
	marker := filepath.Join(t.TempDir(), "dispatched")
	p, err := Start(ctx, exec.Command("sh", "-c", "printf started > \"$1\"", "fixture", marker), options)
	if p != nil {
		defer p.Close()
		defer stopWithBudget(options, p.Reference)
		wait, cancelWait := context.WithTimeout(context.Background(), 3*time.Second)
		_ = p.Wait(wait)
		cancelWait()
	}
	if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
		t.Fatalf("payload dispatched after registration canceled context: %v", statErr)
	}
	var notStarted *NotStartedError
	if !errors.As(err, &notStarted) || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled launch did not report not-started: %v", err)
	}
}

func TestControlSocketDoesNotUseCallerTMPDIR(t *testing.T) {
	temporary, err := os.MkdirTemp("/tmp", "owner-control-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(temporary)
	t.Setenv("TMPDIR", temporary)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err = Run(ctx, exec.Command("true"), ownerOptions(t)); err != nil {
		t.Fatalf("valid TMPDIR prevented protected launch: %v", err)
	}
}

func TestUnacknowledgedStopRetainsIncompleteClassification(t *testing.T) {
	options := ownerOptions(t)
	p, err := Start(context.Background(), exec.Command("sleep", "60"), options)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := unix.PidfdOpen(p.Identity.OwnerPID, 0)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := unix.PidfdOpen(p.Identity.PID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = unix.PidfdSendSignal(owner, unix.SIGCONT, nil, 0)
		if err := stopWithBudget(options, p.Reference); err != nil {
			_ = unix.PidfdSendSignal(payload, unix.SIGKILL, nil, 0)
			_ = unix.PidfdSendSignal(owner, unix.SIGKILL, nil, 0)
		}
		p.Close()
		_ = unix.Close(payload)
		_ = unix.Close(owner)
	}()
	if err = unix.PidfdSendSignal(owner, unix.SIGSTOP, nil, 0); err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err = Stop(ctx, options, p.Reference)
	var incomplete *IncompleteError
	if !errors.As(err, &incomplete) {
		t.Fatalf("missing stop acknowledgement lost unverified classification: %T %v", err, err)
	}
}
