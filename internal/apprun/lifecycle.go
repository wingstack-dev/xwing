package apprun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/candidate"
)

type supervisorInput struct {
	Spec        Spec     `json:"spec"`
	Environment []string `json:"environment"`
}

type startReply struct {
	Record Record `json:"record"`
	Error  string `json:"error,omitempty"`
}

func validateSpec(spec Spec) error {
	if !pathID.MatchString(spec.ID) || !pathID.MatchString(spec.SessionID) || spec.SessionNumber < 1 {
		return errors.New("managed run needs valid run and environment identities")
	}
	if strings.TrimSpace(spec.Name) == "" || len(spec.Name) > 128 || strings.ContainsAny(spec.Name, "\x00\r\n\t") {
		return errors.New("managed run name must be nonempty and fit on one line")
	}
	if !filepath.IsAbs(spec.EnvRoot) || !filepath.IsAbs(spec.Dir) || !filepath.IsAbs(spec.LeaseRoot) {
		return errors.New("managed run directories must be absolute")
	}
	root, err := filepath.EvalSymlinks(spec.EnvRoot)
	if err != nil {
		return fmt.Errorf("managed run environment is unavailable: %w", err)
	}
	info, err := os.Stat(filepath.Join(root, ".xwing"))
	if err != nil || !info.Mode().IsRegular() {
		return errors.New("managed run environment manifest is unavailable")
	}
	dir, err := filepath.EvalSymlinks(spec.Dir)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return errors.New("managed run directory is outside its environment")
	}
	if len(spec.Argv) == 0 || strings.TrimSpace(spec.Argv[0]) == "" {
		return errors.New("managed run needs an executable argv")
	}
	for _, value := range append(slices.Clone(spec.Argv), spec.Environment...) {
		if strings.ContainsRune(value, 0) {
			return errors.New("managed run argv or environment contains NUL")
		}
	}
	return nil
}

// Start returns after a detached supervisor holds the environment lease and starts the child.
// The manager image is retained; resolved environment values travel only through its stdin.
func (s Store) Start(ctx context.Context, managerPath string, spec Spec) (Record, error) {
	if err := ctx.Err(); err != nil {
		return Record{}, err
	}
	if spec.ID == "" {
		var id [16]byte
		if _, err := rand.Read(id[:]); err != nil {
			return Record{}, err
		}
		spec.ID = "run-" + hex.EncodeToString(id[:])
	}
	if err := validateSpec(spec); err != nil {
		return Record{}, err
	}
	path, err := s.recordPath(spec.SessionID, spec.ID)
	if err != nil {
		return Record{}, err
	}
	record := Record{
		Version: 1, ID: spec.ID, Name: spec.Name, SessionID: spec.SessionID, SessionNumber: spec.SessionNumber,
		EnvRoot: spec.EnvRoot, Repo: spec.Repo, Project: spec.Project, Profile: spec.Profile, Command: spec.Command,
		Dir: spec.Dir, Argv: slices.Clone(spec.Argv), Status: StatusStarting, CreatedAt: time.Now().UTC(), LogPath: filepath.Join(filepath.Dir(path), "output.ndjson"),
		NetworkPlan: spec.NetworkPlan, URLs: maps.Clone(spec.URLs),
	}
	encoded, err := encodeRecord(record)
	if err != nil {
		return Record{}, err
	}
	// safety: process identity and terminal errors need room in later receipts.
	if len(encoded) > maxRecordBytes/2 {
		return Record{}, errors.New("initial managed run record exceeds 1 MiB")
	}
	if err := privateDirectory(s.Root); err != nil {
		return Record{}, err
	}
	unlock, err := s.lock(ctx, spec.SessionID)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	existing, err := s.List(spec.SessionID)
	if err != nil {
		return Record{}, err
	}
	for _, record := range existing {
		if record.Name == spec.Name && record.Active() {
			return record, fmt.Errorf("managed run name %q is already active or uncertain; stop it before starting another", spec.Name)
		}
	}
	manager, _, err := (candidate.Store{Root: s.Root, Manager: managerPath}).SnapshotManager()
	if err != nil {
		return Record{}, err
	}
	if err := s.create(record); err != nil {
		return Record{}, err
	}
	cmd := exec.Command(manager, s.supervisorArgs(spec.SessionID, spec.ID)...)
	cmd.Env = os.Environ()
	cmd.Dir = spec.Dir
	cmd.Stderr = io.Discard
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return s.startFailed(record, err)
	}
	stdout, ackOutput, err := os.Pipe()
	if err != nil {
		_ = stdin.Close()
		return s.startFailed(record, err)
	}
	cmd.Stdout = ackOutput
	if err := ctx.Err(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = ackOutput.Close()
		return s.startFailed(record, err)
	}
	if err := startSupervisor(cmd); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = ackOutput.Close()
		return s.startFailed(record, err)
	}
	_ = ackOutput.Close()
	member, identityErr := inspectProcess(cmd.Process.Pid)
	record.Supervisor = ProcessIdentity{PID: cmd.Process.Pid, Birth: member.Birth, Binary: manager}
	go func() { _ = cmd.Wait() }()
	defer stdout.Close()
	defer stdin.Close()
	if identityErr == nil {
		if err := s.write(record); err != nil {
			return record, err
		}
	}
	writeErr := make(chan error, 1)
	go func() {
		err := json.NewEncoder(stdin).Encode(supervisorInput{Spec: spec, Environment: spec.Environment})
		_ = stdin.Close()
		writeErr <- err
	}()
	type answer struct {
		reply startReply
		err   error
	}
	ready := make(chan answer, 1)
	go func() {
		var reply startReply
		err := json.NewDecoder(io.LimitReader(stdout, 2<<20)).Decode(&reply)
		ready <- answer{reply, err}
	}()
	startup, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		select {
		case result := <-ready:
			if result.err != nil {
				return record, fmt.Errorf("managed supervisor did not acknowledge startup: %w", result.err)
			}
			if result.reply.Error != "" {
				return result.reply.Record, errors.New(result.reply.Error)
			}
			return s.Status(spec.SessionID, spec.ID)
		case err := <-writeErr:
			if err != nil {
				return record, fmt.Errorf("send managed run environment: %w", err)
			}
			writeErr = nil
		case <-startup.Done():
			if identityErr == nil {
				_ = s.signalSupervisor(record)
			}
			return record, fmt.Errorf("managed run startup was not confirmed: %w", startup.Err())
		}
	}
}

func (s Store) startFailed(record Record, cause error) (Record, error) {
	record.Status, record.Error, record.FinishedAt = StatusFailed, cause.Error(), time.Now().UTC()
	return record, errors.Join(cause, s.write(record))
}

func resolvedExecutable(dir string, environment []string, name string) (string, error) {
	if strings.ContainsRune(name, '/') {
		if !filepath.IsAbs(name) {
			name = filepath.Join(dir, name)
		}
		return name, nil
	}
	search := ""
	for _, value := range environment {
		if strings.HasPrefix(value, "PATH=") {
			search = strings.TrimPrefix(value, "PATH=")
		}
	}
	for _, entry := range filepath.SplitList(search) {
		if !filepath.IsAbs(entry) {
			entry = filepath.Join(dir, entry)
		}
		path := filepath.Join(entry, name)
		if info, err := os.Stat(path); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return path, nil
		}
	}
	return "", fmt.Errorf("executable %q not found in resolved PATH", name)
}

// Supervise is the hidden manager entrypoint. It retains the shared session lease
// until the application group stops and both capture pipes have drained.
func (s Store) Supervise(ctx context.Context, input io.Reader) (result error) {
	ackFD, err := unix.Dup(int(os.Stdout.Fd()))
	if err != nil {
		return err
	}
	ackOutput := os.NewFile(uintptr(ackFD), "managed-run-ready")
	defer ackOutput.Close()
	var request supervisorInput
	if err := json.NewDecoder(io.LimitReader(input, 4<<20)).Decode(&request); err != nil {
		_ = json.NewEncoder(ackOutput).Encode(startReply{Error: "invalid managed run startup input"})
		return err
	}
	spec := request.Spec
	spec.Environment = request.Environment
	var record Record
	acknowledged := false
	defer func() {
		if !acknowledged && result != nil {
			if record.ID != "" {
				record, result = s.startFailed(record, result)
			}
			_ = json.NewEncoder(ackOutput).Encode(startReply{Record: record, Error: result.Error()})
		}
	}()
	if err := validateSpec(spec); err != nil {
		return err
	}
	if !slices.Equal(os.Args[1:], s.supervisorArgs(spec.SessionID, spec.ID)) {
		return errors.New("supervisor arguments differ from startup identity")
	}
	record, result = s.read(spec.SessionID, spec.ID)
	if result != nil {
		return result
	}
	lease, err := (candidate.Store{Root: spec.LeaseRoot}).Lock(candidate.Session{ID: spec.SessionID, Number: spec.SessionNumber, Root: spec.EnvRoot}, false)
	if err != nil {
		return err
	}
	defer lease()
	if err := validateSpec(spec); err != nil {
		return err
	}
	self, err := inspectProcess(os.Getpid())
	if err != nil || self.Group != os.Getpid() {
		return errors.New("managed supervisor lacks its own process group")
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	record.Supervisor = ProcessIdentity{PID: os.Getpid(), Birth: self.Birth, Binary: binary}
	executable, err := resolvedExecutable(spec.Dir, request.Environment, spec.Argv[0])
	if err != nil {
		return err
	}
	capture, err := newCaptureWriter(record.LogPath)
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, capture.close()) }()
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer stdoutR.Close()
	defer stdoutW.Close()
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		return err
	}
	defer stderrR.Close()
	defer stderrW.Close()
	runCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	cmd := exec.Command(executable, spec.Argv[1:]...)
	cmd.Dir, cmd.Env = spec.Dir, append([]string{}, request.Environment...)
	cmd.Stdout, cmd.Stderr = stdoutW, stderrW
	if err := cmd.Start(); err != nil {
		return err
	}
	_ = stdoutW.Close()
	_ = stderrW.Close()
	record.PID, record.Status, record.StartedAt = cmd.Process.Pid, StatusRunning, time.Now().UTC()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	captured := make(chan error, 2)
	go func() { captured <- capture.capture("stdout", stdoutR) }()
	go func() { captured <- capture.capture("stderr", stderrR) }()
	startupErr := s.write(record)
	if startupErr == nil {
		startupErr = json.NewEncoder(ackOutput).Encode(startReply{Record: record})
	}
	if startupErr != nil {
		if cleanupErr := stopChildGroup(); cleanupErr != nil {
			acknowledged = true
			record.Status, record.Error = StatusUnknown, errors.Join(startupErr, cleanupErr).Error()
			return errors.Join(startupErr, cleanupErr, s.write(record))
		}
		<-done
		<-captured
		<-captured
		return startupErr
	}
	acknowledged = true
	var waitErr error
	stopped := false
	var captureErr error
	remaining := 2
	waited := false
	for !waited && !stopped && captureErr == nil {
		select {
		case waitErr = <-done:
			waited = true
		case err := <-captured:
			remaining--
			captureErr = errors.Join(captureErr, err)
		case <-runCtx.Done():
			stopped = true
			record.Status = StatusStopping
			captureErr = errors.Join(captureErr, s.write(record))
		}
	}
	cleanupErr := stopChildGroup()
	if cleanupErr != nil {
		record.Status, record.Error = StatusUnknown, cleanupErr.Error()
		_ = s.write(record)
		return cleanupErr
	}
	if !waited {
		waitErr = <-done
	}
	for range remaining {
		captureErr = errors.Join(captureErr, <-captured)
	}
	captureErr = errors.Join(captureErr, capture.close())
	capture.file = nil
	code := applicationExit(waitErr)
	record.ExitCode, record.FinishedAt = &code, time.Now().UTC()
	switch {
	case captureErr != nil:
		record.Status, record.Error = StatusFailed, captureErr.Error()
	case stopped:
		record.Status = StatusStopped
	case code != 0:
		record.Status = StatusFailed
	default:
		record.Status = StatusExited
	}
	return s.write(record)
}
