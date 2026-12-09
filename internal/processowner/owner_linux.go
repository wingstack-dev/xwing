//go:build linux

package processowner

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

type attempt struct {
	done     chan struct{}
	result   Status
	finished bool
}
type ownerState struct {
	termSent map[string]bool

	mu      sync.Mutex
	launch  launch
	record  record
	attempt *attempt
	started time.Time
}

func (s *ownerState) begin(explicit bool) *attempt {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.beginLocked(explicit)
}

func (s *ownerState) beginLocked(explicit bool) *attempt {
	if s.record.Status.Complete {
		return s.attempt
	}
	if s.record.Status.Phase == "running" || explicit && s.record.Status.Phase == "incomplete" {
		if s.attempt.finished {
			s.attempt = &attempt{done: make(chan struct{})}
		}
		s.record.Status.Phase = "draining"
		s.record.Status.Attempt++
		s.record.Status.Error = ""
		s.started = time.Now()
		s.termSent = make(map[string]bool)
	}
	return s.attempt
}
func (s *ownerState) current() Status { s.mu.Lock(); defer s.mu.Unlock(); return s.record.Status }
func (s *ownerState) parentGone() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.record.Persistent {
		s.beginLocked(false)
	}
}

func (s *ownerState) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != "/control" {
		http.NotFound(w, r)
		return
	}
	var req request
	if err := json.NewDecoder(io.LimitReader(r.Body, 8193)).Decode(&req); err != nil {
		http.Error(w, "invalid owner request", http.StatusBadRequest)
		return
	}
	if req.Scope != s.launch.Record.Scope || subtle.ConstantTimeCompare([]byte(req.Token), []byte(s.launch.Record.Token)) != 1 {
		http.Error(w, "owner authentication refused", http.StatusForbidden)
		return
	}
	var result response
	switch req.Action {
	case "status":
		result.Status = s.current()
	case "register":
		result = s.register(r, req)
	case "detach":
		s.mu.Lock()
		if s.record.Status.Phase != "running" {
			result.Error = "owner is already draining"
		} else {
			s.record.Persistent = true
			if err := writeRecord(s.launch.RecordPath, s.record); err != nil {
				s.record.Persistent = false
				result.Error = "cannot persist owner handoff"
			}
		}
		result.Status = s.record.Status
		s.mu.Unlock()
	case "stop", "wait":
		var a *attempt
		if req.Action == "stop" {
			a = s.begin(true)
		} else {
			s.mu.Lock()
			a = s.attempt
			s.mu.Unlock()
		}
		select {
		case <-a.done:
			result.Status = a.result
		case <-r.Context().Done():
			return
		}
	default:
		result.Error = "unknown owner action"
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(result); err != nil {
		return
	}
}

func (s *ownerState) finishFailure(reason string) {
	s.record.Status.Phase = "incomplete"
	s.record.Status.Error = reason
	if err := writeRecord(s.launch.RecordPath, s.record); err != nil {
		s.record.Status.Error += "; cannot persist updated owner state"
	}
	if !s.attempt.finished {
		s.attempt.result = s.record.Status
		s.attempt.finished = true
		close(s.attempt.done)
	}
}

func (s *ownerState) complete() bool {
	next := s.record
	next.Status.Phase = "complete"
	next.Status.Complete = true
	next.Status.Error = ""
	next.Status.Remaining = 0
	if err := writeRecord(s.launch.RecordPath, next); err != nil {
		s.finishFailure("cannot persist cleanup acknowledgement")
		return false
	}
	s.record = next
	if !s.attempt.finished {
		s.attempt.result = next.Status
		s.attempt.finished = true
		close(s.attempt.done)
	}
	return true
}

// Main is the hidden native entry point; it accepts only inherited launch descriptors.
func Main() int {
	config := os.NewFile(3, "owner launch")
	life := os.NewFile(4, "owner lifeline")
	ready := os.NewFile(5, "owner readiness")
	for _, fd := range []int{3, 4, 5} {
		unix.CloseOnExec(fd)
	}
	var cfg launch
	if err := json.NewDecoder(io.LimitReader(config, 1<<20)).Decode(&cfg); err != nil {
		return 2
	}
	config.Close()
	options, err := normalize(Options{Root: filepath.Dir(cfg.RecordPath), Scope: cfg.Record.Scope, Grace: cfg.Grace, Force: cfg.Force})
	if err != nil {
		return 2
	}
	if filepath.Clean(cfg.RecordPath) != cfg.RecordPath || len(cfg.Record.Token) != 64 || cfg.Path == "" {
		return 2
	}
	socketDir := filepath.Dir(cfg.Record.Socket)
	if filepath.Dir(socketDir) != "/tmp" || !strings.HasPrefix(filepath.Base(socketDir), "xwing-owner-") || filepath.Base(cfg.Record.Socket) != "control.sock" || len(cfg.Record.ID) != 32 || filepath.Base(cfg.RecordPath) != cfg.Record.ID+".json" {
		return 2
	}
	own, boot, err := initializeOwner()
	if err != nil {
		reportNoPayload(ready, cfg, err.Error())
		return 2
	}
	if cfg.Record.Status.OwnerPID != own.PID || cfg.Record.OwnerBirth != own.Birth || cfg.Record.Boot != boot {
		return 2
	}
	if err = validateParentAtCreation(cfg); err != nil {
		reportNoPayload(ready, cfg, "enclosing ownership could not be verified at child creation")
		return 2
	}
	cfg.Record.OwnerBirth = own.Birth
	cfg.Record.Boot = boot
	cfg.Record.Status = Status{Identity: Identity{OwnerPID: own.PID, Binary: cfg.Path}, Phase: "running"}
	if err = writeRecord(cfg.RecordPath, cfg.Record); err != nil {
		reportNoPayload(ready, cfg, "cannot create owner record")
		return 2
	}
	listener, err := net.Listen("unix", cfg.Record.Socket)
	if err != nil {
		reportNoPayload(ready, cfg, err.Error())
		return 2
	}
	defer func() {
		cleanupError("remove control socket", os.Remove(cfg.Record.Socket))
		cleanupError("remove control directory", os.Remove(filepath.Dir(cfg.Record.Socket)))
	}()
	state := &ownerState{launch: cfg, record: cfg.Record, attempt: &attempt{done: make(chan struct{})}}
	server := &http.Server{Handler: http.HandlerFunc(state.handle), ConnContext: connectionContext, ReadHeaderTimeout: time.Second, ReadTimeout: 2 * time.Second, MaxHeaderBytes: 4096}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			state.begin(false)
		}
	}()
	gone := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, life); life.Close(); close(gone); state.parentGone() }()
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGTERM, os.Interrupt)
	defer signal.Stop(signals)
	go func() {
		for range signals {
			state.begin(false)
		}
	}()
	select {
	case <-gone:
		state.begin(false)
	default:
	}
	state.mu.Lock()
	draining := state.record.Status.Phase != "running"
	var payload *exec.Cmd
	if !draining {
		payload = &exec.Cmd{Path: cfg.Path, Args: cfg.Args, Env: cfg.Env, Dir: cfg.Dir, Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}
		err = payload.Start()
		if err == nil {
			identity, e := snapshot(payload.Process.Pid)
			if e != nil {
				err = e
			} else {
				state.record.Status.Identity.PID = identity.PID
				state.record.Status.Identity.Birth = identity.Birth
				state.record.Status.PayloadAlive = true
			}
		}
	}
	state.mu.Unlock()
	detachStdio()
	if err != nil || draining {
		state.mu.Lock()
		if err != nil {
			state.record.Status.StartError = err.Error()
		}
		state.mu.Unlock()
		state.begin(false)
	}
	state.mu.Lock()
	if err = writeRecord(cfg.RecordPath, state.record); err != nil {
		state.beginLocked(false)
	}
	state.mu.Unlock()
	initial := response{Status: state.current()}
	if err = json.NewEncoder(ready).Encode(initial); err != nil {
		state.begin(false)
	}
	ready.Close()
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for range tick.C {
		state.mu.Lock()
		empty, reapErr := reap(state.record.Status.PID, &state.record.Status)
		if state.record.Status.ExitKnown && state.record.Status.Phase == "running" {
			state.mu.Unlock()
			state.begin(false)
			state.mu.Lock()
		}
		phase := state.record.Status.Phase
		if phase == "draining" || phase == "incomplete" {
			signal := unix.Signal(0)
			if phase == "draining" {
				signal = unix.SIGTERM
				if time.Since(state.started) >= options.Grace {
					signal = unix.SIGKILL
				}
			}
			deadline := state.started.Add(options.Grace + options.Force)
			if phase == "incomplete" {
				deadline = time.Now().Add(time.Second)
			}
			members, sweepErr := 0, error(nil)
			if phase != "incomplete" || empty {
				members, sweepErr = sweep(own.PID, signal, state.termSent, deadline)
			}
			state.record.Status.Remaining = members
			if reapErr != nil || sweepErr != nil {
				state.finishFailure(fmt.Sprintf("cannot verify or signal remaining children: %v", errors.Join(reapErr, sweepErr)))
			} else if empty && members == 0 {
				if state.complete() {
					state.mu.Unlock()
					break
				}
			} else if phase == "draining" && time.Since(state.started) >= options.Grace+options.Force {
				state.finishFailure("descendants remain after the cleanup deadline")
			}
		}
		state.mu.Unlock()
	}
	if payload != nil && payload.Process != nil {
		cleanupError("release payload handle", payload.Process.Release())
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cleanupError("close owner control server", server.Shutdown(shutdown))
	return 0
}

func detachStdio() {
	file, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return
	}
	defer file.Close()
	for _, fd := range []int{0, 1, 2} {
		cleanupError("detach owner stream", unix.Dup2(int(file.Fd()), fd))
	}
}

func reportNoPayload(ready *os.File, cfg launch, reason string) {
	cfg.Record.Status.Phase = "not_started"
	cfg.Record.Status.Complete = true
	cfg.Record.Status.StartError = reason
	if err := writeRecord(cfg.RecordPath, cfg.Record); err != nil {
		cfg.Record.Status.Complete = false
		reason += "; cannot persist no-payload acknowledgement"
	}
	cleanupError("report owner startup failure", json.NewEncoder(ready).Encode(response{Status: cfg.Record.Status, Error: reason}))
}
