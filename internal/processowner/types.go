// Package processowner retains an operating-system owner until candidate descendants are reaped.
package processowner

import (
	"fmt"
	"time"
)

const (
	HelperArgument  = "__xwing-process-owner"
	ContractVersion = 2
)

// Options binds one protected launch to a durable private directory and caller scope.
type Options struct {
	Register func(Reference) error

	Root  string
	Scope string
	Grace time.Duration
	Force time.Duration
}

// Reference identifies an owner record without exposing its control credential.
type Reference struct {
	Path  string `json:"path"`
	Scope string `json:"scope"`
}

// Identity describes the payload separately from the retained native owner.
type Identity struct {
	PID      int    `json:"pid"`
	Birth    string `json:"birth"`
	Binary   string `json:"binary"`
	OwnerPID int    `json:"owner_pid"`
}

// Status preserves payload exit facts and an independently verified cleanup result.
type Status struct {
	CoveredBy string `json:"covered_by,omitempty"`
	Identity
	Phase        string `json:"phase"`
	PayloadAlive bool   `json:"payload_alive"`
	StartError   string `json:"start_error,omitempty"`
	ExitKnown    bool   `json:"exit_known"`
	ExitCode     int    `json:"exit_code"`
	Signal       int    `json:"signal,omitempty"`
	Complete     bool   `json:"cleanup_complete"`
	Error        string `json:"error,omitempty"`
	Remaining    int    `json:"remaining,omitempty"`
	Attempt      int    `json:"attempt"`
}

// ExitError reports the payload's own status after verified descendant cleanup.
type ExitError struct {
	Subject string
	Code    int
	Signal  int
}

func (e *ExitError) Error() string {
	subject := e.Subject
	if subject == "" {
		subject = "candidate"
	}
	return fmt.Sprintf("%s exited with status %d", subject, e.Code)
}
func (e *ExitError) ExitCode() int   { return e.Code }
func (e *ExitError) SignalCode() int { return e.Signal }

// IncompleteError leaves a durable owner reference when cleanup was not acknowledged.
type IncompleteError struct {
	RecordPath string
	Reason     string
}

func (e *IncompleteError) Error() string {
	return fmt.Sprintf("candidate cleanup unverified: %s; owner record: %s", e.Reason, e.RecordPath)
}
func (e *IncompleteError) ExitCode() int { return 2 }

type record struct {
	Parent     *parentLink `json:"parent,omitempty"`
	ID         string      `json:"id"`
	Version    int         `json:"version"`
	Scope      string      `json:"scope"`
	Token      string      `json:"token"`
	Socket     string      `json:"socket"`
	OwnerBirth string      `json:"owner_birth"`
	Boot       string      `json:"boot"`
	Persistent bool        `json:"persistent"`
	Status     Status      `json:"status"`
}
type launch struct {
	RecordPath string        `json:"record_path"`
	Record     record        `json:"record"`
	Path       string        `json:"path"`
	Args       []string      `json:"args"`
	Env        []string      `json:"env"`
	Dir        string        `json:"dir"`
	Grace      time.Duration `json:"grace"`
	Force      time.Duration `json:"force"`
}
type request struct {
	ChildID   string    `json:"child_id,omitempty"`
	ChildHash string    `json:"child_hash,omitempty"`
	Child     Reference `json:"child,omitempty"`
	Token     string    `json:"token"`
	Scope     string    `json:"scope"`
	Action    string    `json:"action"`
}
type response struct {
	Certificate string `json:"certificate,omitempty"`
	Status      Status `json:"status"`
	Error       string `json:"error,omitempty"`
}

// NotStartedError proves no native owner or payload was dispatched.
type NotStartedError struct{ Cause error }

func (e *NotStartedError) Error() string { return e.Cause.Error() }
func (e *NotStartedError) Unwrap() error { return e.Cause }
