//go:build linux

package processowner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "--nested-owner-payload" {
		os.Exit(nestedOwnerPayload(os.Args[2], os.Args[3]))
	}
	if len(os.Args) == 2 && os.Args[1] == HelperArgument {
		os.Exit(Main())
	}
	os.Exit(m.Run())
}

func ownerOptions(t *testing.T) Options {
	t.Helper()
	return Options{Root: filepath.Join(t.TempDir(), "owners"), Scope: "fixture", Grace: 80 * time.Millisecond, Force: 2 * time.Second}
}

func TestRunPreservesOutputAndPayloadExitWhileReapingDescendants(t *testing.T) {
	options := ownerOptions(t)
	pidfile := filepath.Join(t.TempDir(), "child")
	command := exec.Command("sh", "-c", "sleep 60 & echo $! > \"$1\"; printf 'payload-output'; exit 7", "fixture", pidfile)
	var output bytes.Buffer
	command.Stdout = &output
	err := Run(context.Background(), command, options)
	var exited *ExitError
	if !errors.As(err, &exited) || exited.ExitCode() != 7 {
		t.Fatalf("payload status: %v", err)
	}
	if output.String() != "payload-output" {
		t.Fatalf("output: %q", output.String())
	}
	data, err := os.ReadFile(pidfile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = snapshot(pid); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("descendant was not reaped: %v", err)
	}
}

func TestRunReapsAdoptedSetsidDescendants(t *testing.T) {
	options := ownerOptions(t)
	command := exec.Command("sh", "-c", "setsid sh -c 'trap \"\" TERM; sleep 60 & wait' & exit 7")
	err := Run(context.Background(), command, options)
	var exited *ExitError
	if !errors.As(err, &exited) || exited.Code != 7 {
		t.Fatalf("escaped-session descendants: %v", err)
	}
	entries, err := os.ReadDir(options.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		record, err := readRecord(options, Reference{Path: filepath.Join(options.Root, entry.Name()), Scope: options.Scope})
		if err != nil || !record.Status.Complete {
			t.Fatalf("cleanup acknowledgement: %+v %v", record.Status, err)
		}
	}
}

func TestStopRejectsWrongControlTokenAndSharesCompletion(t *testing.T) {
	options := ownerOptions(t)
	p, err := Start(context.Background(), exec.Command("sleep", "60"), options)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	defer stopWithBudget(options, p.Reference)
	original, err := readRecord(options, p.Reference)
	if err != nil {
		t.Fatal(err)
	}
	forged := original
	forged.Token = original.Token[:32] + strings.Repeat("0", 32)
	if err = writeRecord(p.Reference.Path, forged); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = Stop(ctx, options, p.Reference); err == nil {
		t.Fatal("forged token accepted")
	}
	if _, err = snapshot(p.Identity.PID); err != nil {
		t.Fatal("forged token stopped payload")
	}
	if err = writeRecord(p.Reference.Path, original); err != nil {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- stopWithBudget(options, p.Reference) }()
	}
	for i := 0; i < 2; i++ {
		if err = <-results; err != nil {
			t.Fatal(err)
		}
	}
}

func TestOwnerDeathNeverBecomesSuccessfulCleanup(t *testing.T) {
	options := ownerOptions(t)
	p, err := Start(context.Background(), exec.Command("sleep", "60"), options)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	payload, err := unix.PidfdOpen(p.Identity.PID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(payload)
	defer unix.PidfdSendSignal(payload, unix.SIGKILL, nil, 0)
	owner, err := unix.PidfdOpen(p.Identity.OwnerPID, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(owner)
	if err = unix.PidfdSendSignal(owner, unix.SIGKILL, nil, 0); err != nil {
		t.Fatal(err)
	}
	<-p.exited
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err = p.Wait(ctx)
	var incomplete *IncompleteError
	if !errors.As(err, &incomplete) {
		t.Fatalf("owner death claimed cleanup: %v", err)
	}
	saved, err := readRecord(options, p.Reference)
	if err != nil || saved.Status.Complete {
		t.Fatalf("unacknowledged state removed or completed: %v", err)
	}
}

func TestProvisionalEOFStopsButCommittedOwnerPersists(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		options := ownerOptions(t)
		p, err := Start(context.Background(), exec.Command("sleep", "60"), options)
		if err != nil {
			t.Fatal(err)
		}
		if persistent {
			if err = p.Detach(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		p.Close()
		if persistent {
			status, err := Inspect(context.Background(), options, p.Reference)
			if err != nil || !status.PayloadAlive {
				t.Fatalf("committed owner stopped on parent EOF: %+v %v", status, err)
			}
			if err = stopWithBudget(options, p.Reference); err != nil {
				t.Fatal(err)
			}
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err = p.Wait(ctx)
			cancel()
			var exited *ExitError
			if !errors.As(err, &exited) {
				t.Fatalf("provisional EOF: %v", err)
			}
		}
	}
}

type failedOutput struct{ err error }

func (w failedOutput) Write([]byte) (int, error) { return 0, w.err }
func TestOutputFailureTriggersProtectedCleanup(t *testing.T) {
	options := ownerOptions(t)
	failure := errors.New("output unavailable")
	command := exec.Command("sh", "-c", "trap '' PIPE TERM; while :; do printf line; done")
	command.Stdout = failedOutput{failure}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := Run(ctx, command, options)
	if !errors.Is(err, failure) {
		t.Fatalf("output error lost: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatal("output failure did not trigger bounded cleanup")
	}
}

func TestRegistrationFailureNeverDispatches(t *testing.T) {
	options := ownerOptions(t)
	failure := errors.New("registration unavailable")
	called := false
	options.Register = func(ref Reference) error {
		called = true
		if ref.Scope != options.Scope {
			t.Fatal("wrong registration scope")
		}
		return failure
	}
	err := Run(context.Background(), exec.Command("sleep", "60"), options)
	var notStarted *NotStartedError
	if !called || !errors.As(err, &notStarted) || !errors.Is(err, failure) {
		t.Fatalf("registration boundary: %v", err)
	}
	entries, err := os.ReadDir(options.Root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed registration dispatched ownership: %v %v", entries, err)
	}
}

func TestProcViewRejectsDifferentPIDNamespace(t *testing.T) {
	if err := matchingProcPID([]byte("123 (owner) S 1 123 123"), 123); err != nil {
		t.Fatal(err)
	}
	if err := matchingProcPID([]byte("456 (owner) S 1 456 456"), 123); err == nil {
		t.Fatal("foreign procfs PID accepted")
	}
	if err := matchingProcPID([]byte("invalid"), 123); err == nil {
		t.Fatal("malformed procfs PID accepted")
	}
}

func TestPrimaryPtraceStopIsNotAnExit(t *testing.T) {
	status := Status{PayloadAlive: true}
	recordPrimaryExit(12, 12, unix.WaitStatus(0x7f|int(unix.SIGSTOP)<<8), &status)
	if status.ExitKnown || !status.PayloadAlive {
		t.Fatal("ptrace stop recorded as primary exit")
	}
	recordPrimaryExit(12, 12, unix.WaitStatus(7<<8), &status)
	if !status.ExitKnown || status.ExitCode != 7 || status.PayloadAlive {
		t.Fatalf("terminal status lost: %+v", status)
	}
	recordPrimaryExit(12, 12, unix.WaitStatus(0), &status)
	if status.ExitCode != 7 {
		t.Fatal("primary exit overwritten")
	}
}

func TestProcNamespaceRejectsCoincidentAncestorIDs(t *testing.T) {
	if err := matchingProcNamespace([]byte("Name: owner\nNStgid:\t123\n"), 123); err != nil {
		t.Fatal(err)
	}
	if err := matchingProcNamespace([]byte("NStgid:\t123\t123\n"), 123); err == nil {
		t.Fatal("coincident IDs hid a different procfs namespace")
	}
	if err := matchingProcNamespace([]byte("Name: owner\n"), 123); err == nil {
		t.Fatal("missing namespace mapping accepted")
	}
}

func nestedOwnerPayload(root, output string) int {
	p, err := Start(context.Background(), exec.Command("sleep", "60"), Options{Root: root, Scope: "nested", Grace: 80 * time.Millisecond, Force: 2 * time.Second})
	if err != nil {
		return 31
	}
	if err = p.Detach(context.Background()); err != nil {
		return 32
	}
	data, err := json.Marshal(p.Reference)
	if err != nil {
		return 33
	}
	if err = os.WriteFile(output, data, 0o600); err != nil {
		return 34
	}
	fd, err := unix.PidfdOpen(p.Identity.OwnerPID, 0)
	if err != nil {
		return 35
	}
	err = unix.PidfdSendSignal(fd, unix.SIGSTOP, nil, 0)
	unix.Close(fd)
	if err != nil {
		return 36
	}
	p.Close()
	return 7
}

func TestAncestorAcknowledgementCoversKilledNestedOwner(t *testing.T) {
	options := ownerOptions(t)
	nestedRoot := filepath.Join(t.TempDir(), "owners")
	output := filepath.Join(t.TempDir(), "nested-ref")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	err = Run(context.Background(), exec.Command(binary, "--nested-owner-payload", nestedRoot, output), options)
	var exited *ExitError
	if !errors.As(err, &exited) || exited.Code != 7 {
		t.Fatalf("outer payload: %v", err)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var ref Reference
	if err = json.Unmarshal(data, &ref); err != nil {
		t.Fatal(err)
	}
	status, err := Inspect(context.Background(), Options{Root: nestedRoot, Scope: "nested"}, ref)
	if err != nil || !status.Complete || status.Phase != "covered" || status.ExitKnown || status.PayloadAlive {
		t.Fatalf("nested cleanup coverage: %+v %v", status, err)
	}
	if err = Stop(context.Background(), Options{Root: nestedRoot, Scope: "nested"}, ref); err != nil {
		t.Fatal(err)
	}
}

func TestForgedEnclosingReferenceCannotRegisterAnUnrelatedCaller(t *testing.T) {
	options := ownerOptions(t)
	parent, err := Start(context.Background(), exec.Command("sleep", "60"), options)
	if err != nil {
		t.Fatal(err)
	}
	defer parent.Close()
	defer stopWithBudget(options, parent.Reference)
	encoded, err := json.Marshal(parent.Reference)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(ContextEnvironment, string(encoded))
	childOptions := ownerOptions(t)
	child, err := Start(context.Background(), exec.Command("sleep", "60"), childOptions)
	if child != nil {
		defer child.Close()
		defer stopWithBudget(childOptions, child.Reference)
		t.Fatal("unrelated caller was registered")
	}
	var notStarted *NotStartedError
	if !errors.As(err, &notStarted) || !strings.Contains(err.Error(), "not inside the candidate's protected owner") || !strings.Contains(err.Error(), "installed or published tool outside the candidate wrapper") {
		t.Fatalf("unrelated registration must explain recovery: %v", err)
	}
}
