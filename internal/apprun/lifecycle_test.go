package apprun

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/candidate"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "__run-supervise" {
		if os.Getenv("XWING_TEST_UNACKNOWLEDGED") == "1" {
			_, _ = io.Copy(io.Discard, os.Stdin)
			os.Exit(9)
		}
		if err := (Store{Root: os.Args[3]}).Supervise(context.Background(), os.Stdin); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func canonicalTempDir(t *testing.T) string {
	t.Helper()
	path, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestManagedCanceledStartCreatesNoArtifacts(t *testing.T) {
	s, spec, manager := managedFixture(t, "sleep 60")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Start(ctx, manager, spec); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled start: %v", err)
	}
	if _, err := os.Stat(s.Root); !os.IsNotExist(err) {
		t.Fatalf("canceled start created state: %v", err)
	}
}

func TestManagedOversizedEncodedRecordCreatesNoArtifacts(t *testing.T) {
	s, spec, manager := managedFixture(t, "exit 0")
	spec.Argv = append(spec.Argv, strings.Repeat("\x01", maxRecordBytes/8))
	if _, err := s.Start(context.Background(), manager, spec); err == nil || !strings.Contains(err.Error(), "record exceeds") {
		t.Fatalf("oversized encoded record: %v", err)
	}
	if _, err := os.Stat(s.Root); !os.IsNotExist(err) {
		t.Fatalf("oversized record created state: %v", err)
	}
}

func TestManagedFailedInitialReceiptDoesNotBlockNeighbor(t *testing.T) {
	s, spec, manager := managedFixture(t, "sleep 60")
	neighbor, err := s.Start(context.Background(), manager, spec)
	if err != nil {
		t.Fatal(err)
	}
	invalid := neighbor
	invalid.ID, invalid.Name = "failed-initial", "invalid"
	invalid.Argv = []string{strings.Repeat("\x01", maxRecordBytes/4)}
	if err := s.create(invalid); err == nil {
		t.Fatal("oversized initial receipt was accepted")
	}
	path, err := s.recordPath(spec.SessionID, invalid.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(path)); !os.IsNotExist(err) {
		t.Fatalf("failed receipt retained directory: %v", err)
	}
	if _, err := s.Stop(context.Background(), spec.SessionID, neighbor.ID); err != nil {
		t.Fatalf("failed receipt blocked neighbor stop: %v", err)
	}
}

func TestManagedUnacknowledgedStartupRetainsRecoveryIdentity(t *testing.T) {
	t.Setenv("XWING_TEST_UNACKNOWLEDGED", "1")
	s, spec, manager := managedFixture(t, "sleep 60")
	record, err := s.Start(context.Background(), manager, spec)
	if err == nil {
		t.Fatal("unacknowledged supervisor accepted")
	}
	saved, err := s.read(spec.SessionID, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Supervisor.PID == 0 || saved.Supervisor.Birth == "" {
		t.Fatalf("startup identity was lost: %+v", saved)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		record, err = s.Status(spec.SessionID, record.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !record.Active() {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if record.Status != StatusExited || record.ExitCode != nil || !record.FinishedAt.IsZero() {
		t.Fatalf("dead startup did not recover with unknown exit details: %+v", record)
	}
}

func managedFixture(t *testing.T, script string) (Store, Spec, string) {
	t.Helper()
	root := canonicalTempDir(t)
	envRoot := filepath.Join(root, "env")
	if err := os.Mkdir(envRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(envRoot, ".xwing"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	manager, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	store := Store{Root: filepath.Join(root, "runs")}
	spec := Spec{
		Name: "app", SessionID: "fixture-session", SessionNumber: 1, EnvRoot: envRoot,
		Repo: "fixture", Dir: envRoot, Argv: []string{"/bin/sh", "-c", script}, Environment: []string{"PATH=/usr/bin:/bin"}, LeaseRoot: filepath.Join(root, "candidates"),
	}
	t.Cleanup(func() {
		if _, err := store.StopSession(context.Background(), spec.SessionID); err != nil {
			t.Error(err)
		}
	})
	return store, spec, manager
}

func TestManagedOwnershipRefusalAndLease(t *testing.T) {
	s, spec, manager := managedFixture(t, "sleep 60 & wait")
	record, err := s.Start(context.Background(), manager, spec)
	if err != nil {
		t.Fatal(err)
	}
	leaseStore := candidate.Store{Root: spec.LeaseRoot}
	session := candidate.Session{ID: spec.SessionID, Number: spec.SessionNumber, Root: spec.EnvRoot}
	if release, err := leaseStore.Lock(session, true); err == nil {
		release()
		t.Fatal("active run did not retain shared lease")
	}
	if _, err := s.Start(context.Background(), manager, spec); err == nil {
		t.Fatal("duplicate active name accepted")
	}
	original := record
	record.Supervisor.Birth = "not-the-owner"
	if err := s.write(record); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Stop(context.Background(), spec.SessionID, record.ID); err == nil {
		t.Fatal("unverified identity was signaled")
	}
	if err := s.write(original); err != nil {
		t.Fatal(err)
	}
	if alive, err := s.supervisorAlive(original); err != nil || !alive {
		t.Fatalf("refused stop affected owner: alive=%v err=%v", alive, err)
	}
	stopped, err := s.Stop(context.Background(), spec.SessionID, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Status != StatusStopped || stopped.FinishedAt.IsZero() {
		t.Fatalf("stop receipt: %+v", stopped)
	}
	release, err := leaseStore.Lock(session, true)
	if err != nil {
		t.Fatalf("stopped run retained lease: %v", err)
	}
	release()
	spec.Argv = []string{"/bin/sh", "-c", "exit 7"}
	next, err := s.Start(context.Background(), manager, spec)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for next.Active() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		next, err = s.Status(spec.SessionID, next.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	if next.Status != StatusFailed || next.ExitCode == nil || *next.ExitCode != 7 {
		t.Fatalf("exit receipt: %+v", next)
	}
	if _, err := s.Stop(context.Background(), spec.SessionID, next.ID); err != nil {
		t.Fatal(err)
	}
	next.Status, next.FinishedAt, next.ExitCode = StatusRunning, time.Time{}, nil
	if err := s.write(next); err != nil {
		t.Fatal(err)
	}
	recovered, err := s.Status(spec.SessionID, next.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Active() || recovered.ExitCode != nil || !strings.Contains(recovered.Error, "no application group remains") {
		t.Fatalf("empty orphan group did not recover: %+v", recovered)
	}
}

func TestManagedResolvedExecutableAndContainment(t *testing.T) {
	s, spec, manager := managedFixture(t, "exit 0")
	bin := filepath.Join(spec.Dir, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "selected-tool"), []byte("#!/bin/sh\nprintf '%s' \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	spec.Environment = []string{"PATH=bin", "PRIVATE_VALUE=not-for-receipts"}
	spec.Argv = []string{"selected-tool", "literal $HOME; content"}
	record, err := s.Start(context.Background(), manager, spec)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for record.Active() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		record, err = s.Status(spec.SessionID, record.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	if record.Status != StatusExited {
		t.Fatalf("selected tool: %+v", record)
	}
	var text strings.Builder
	if err := ReadLogs(context.Background(), record.LogPath, LogOptions{}, func(r LogRecord) error { text.WriteString(r.Text); return nil }); err != nil {
		t.Fatal(err)
	}
	if text.String() != spec.Argv[1] {
		t.Fatalf("literal argv changed: %q", text.String())
	}
	path, _ := s.recordPath(record.SessionID, record.ID)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "not-for-receipts") {
		t.Fatal("resolved secret persisted")
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(spec.Dir, "outside")); err != nil {
		t.Fatal(err)
	}
	spec.Dir = filepath.Join(spec.Dir, "outside")
	if _, err := s.Start(context.Background(), manager, spec); err == nil {
		t.Fatal("outside directory accepted")
	}
}

func TestManagedStopEscalatesOnlyOwnedDescendants(t *testing.T) {
	s, spec, manager := managedFixture(t, "trap '' TERM; sleep 60 & echo $! > child.pid; wait")
	record, err := s.Start(context.Background(), manager, spec)
	if err != nil {
		t.Fatal(err)
	}
	var child processMember
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		data, readErr := os.ReadFile(filepath.Join(spec.Dir, "child.pid"))
		if readErr == nil {
			value := strings.TrimSpace(string(data))
			if value == "" {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			pid, parseErr := strconv.Atoi(value)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			child, err = inspectProcess(pid)
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if child.PID == 0 || child.Group != record.Supervisor.PID {
		t.Fatalf("child ownership: %+v", child)
	}
	stopped, err := s.Stop(context.Background(), spec.SessionID, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Status != StatusStopped {
		t.Fatalf("stop receipt: %+v", stopped)
	}
	current, err := inspectProcess(child.PID)
	if err == nil && !current.Dead && current.Birth == child.Birth {
		t.Fatal("owned descendant survived stop")
	}
}

func TestManagedCrashedSupervisorWithLiveGroupRemainsUnknown(t *testing.T) {
	s, spec, manager := managedFixture(t, "exec sleep 60")
	record, err := s.Start(context.Background(), manager, spec)
	if err != nil {
		t.Fatal(err)
	}
	child, err := inspectProcess(record.PID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		current, err := inspectProcess(child.PID)
		if err == nil && current.Birth == child.Birth && current.Group == record.Supervisor.PID {
			_ = syscall.Kill(child.PID, syscall.SIGKILL)
		}
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			current, err := inspectProcess(child.PID)
			if err != nil || current.Dead {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	})
	if alive, err := s.supervisorAlive(record); err != nil || !alive {
		t.Fatalf("supervisor ownership: %v %v", alive, err)
	}
	if err := syscall.Kill(record.Supervisor.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		alive, err := s.supervisorAlive(record)
		if err == nil && !alive {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	observed, err := s.Status(spec.SessionID, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if observed.Status != StatusUnknown {
		t.Fatalf("orphan group was treated as finished: %+v", observed)
	}
	if _, err := s.Stop(context.Background(), spec.SessionID, record.ID); err == nil {
		t.Fatal("stop accepted a run without a supervisor")
	}
}

func TestCapturePreservesLinesBytesAndBounds(t *testing.T) {
	path := filepath.Join(canonicalTempDir(t), "output.ndjson")
	w, err := newCaptureWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	input := "one\n" + strings.Repeat("a", MaxLogTextBytes+3) + "\n" + string([]byte{0xff, 0xfe})
	if err := w.capture("stderr", strings.NewReader(input)); err != nil {
		t.Fatal(err)
	}
	if err := w.close(); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	var recovered strings.Builder
	var sequence uint64
	for {
		var record LogRecord
		if err := decoder.Decode(&record); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		sequence++
		if record.Sequence != sequence || record.Stream != "stderr" || record.Time.IsZero() {
			t.Fatalf("capture metadata: %+v", record)
		}
		data := []byte(record.Text)
		if record.Encoding == "base64" {
			data, err = base64.StdEncoding.DecodeString(record.Data)
			if err != nil {
				t.Fatal(err)
			}
		}
		if len(data) > MaxLogTextBytes {
			t.Fatal("unbounded capture fragment")
		}
		recovered.Write(data)
	}
	if recovered.String() != input || sequence != 4 {
		t.Fatalf("capture changed bytes or boundaries: records=%d", sequence)
	}
}

func TestCaptureRotationRetainsTwoBoundedFiles(t *testing.T) {
	path := filepath.Join(canonicalTempDir(t), "output.ndjson")
	w, err := newCaptureWriter(path)
	if err != nil {
		t.Fatal(err)
	}
	w.limit = 1024
	for range 30 {
		if err := w.append("stdout", []byte(strings.Repeat("x", 200))); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("retained %d files", len(entries))
	}
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > w.limit {
			t.Fatalf("rotation size %d", info.Size())
		}
	}
	var last uint64
	if err := ReadLogs(context.Background(), path, LogOptions{}, func(r LogRecord) error {
		if last != 0 && r.Sequence != last+1 {
			t.Fatalf("sequence gap %d -> %d", last, r.Sequence)
		}
		last = r.Sequence
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if last != 30 {
		t.Fatalf("last retained sequence %d", last)
	}
}

func TestTerminalReceiptDoesNotHideUnverifiedSupervisor(t *testing.T) {
	store, spec, manager := managedFixture(t, "sleep 60 & wait")
	record, err := store.Start(context.Background(), manager, spec)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.write(record); err != nil {
			t.Error(err)
		}
	}()
	unverified := record
	unverified.Status = StatusExited
	unverified.FinishedAt = time.Now().UTC()
	unverified.Supervisor.Birth = "not-the-owner"
	if err := store.write(unverified); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := store.Stop(ctx, spec.SessionID, record.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("unverified supervisor accepted as stopped: %v", err)
	}
	if alive, err := store.supervisorAlive(record); err != nil || !alive {
		t.Fatalf("unverified stop affected live supervisor: alive=%v err=%v", alive, err)
	}
}
