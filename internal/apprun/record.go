// Package apprun owns explicitly detached repository commands and their retained logs.
package apprun

import "time"

const (
	StatusStarting = "starting"
	StatusRunning  = "running"
	StatusStopping = "stopping"
	StatusExited   = "exited"
	StatusStopped  = "stopped"
	StatusFailed   = "failed"
	StatusUnknown  = "unknown"
)

// Store keeps run records outside worktrees, so archive moves preserve them.
type Store struct {
	Root string
}

// Spec describes one resolved invocation. Environment travels only through stdin.
type Spec struct {
	ID            string
	Name          string
	SessionID     string
	SessionNumber int
	EnvRoot       string
	Repo          string
	Project       string
	Profile       string
	Command       string
	Dir           string
	Argv          []string
	Environment   []string `json:"-"`
	LeaseRoot     string
	NetworkPlan   string
	URLs          map[string]string
}

// ProcessIdentity distinguishes an owned supervisor from a reused PID.
type ProcessIdentity struct {
	PID    int    `json:"pid"`
	Birth  string `json:"birth"`
	Binary string `json:"binary"`
}

// Record is retained metadata; it never contains the resolved environment.
type Record struct {
	Version       int               `json:"version"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	SessionID     string            `json:"session_id"`
	SessionNumber int               `json:"session_number"`
	EnvRoot       string            `json:"env_root"`
	Repo          string            `json:"repo"`
	Project       string            `json:"project"`
	Profile       string            `json:"profile"`
	Command       string            `json:"command"`
	Dir           string            `json:"dir"`
	Argv          []string          `json:"argv"`
	Status        string            `json:"status"`
	CreatedAt     time.Time         `json:"created_at"`
	StartedAt     time.Time         `json:"started_at,omitzero"`
	FinishedAt    time.Time         `json:"finished_at,omitzero"`
	PID           int               `json:"pid,omitempty"`
	Supervisor    ProcessIdentity   `json:"supervisor"`
	ExitCode      *int              `json:"exit_code,omitempty"`
	Error         string            `json:"error,omitempty"`
	LogPath       string            `json:"log_path"`
	NetworkPlan   string            `json:"network_plan,omitempty"`
	URLs          map[string]string `json:"urls,omitempty"`
}

// finished reports a terminal status with a completion time, the receipt a supervisor writes before it exits.
func (r Record) finished() bool {
	return (r.Status == StatusExited || r.Status == StatusStopped || r.Status == StatusFailed) && !r.FinishedAt.IsZero()
}

// Active includes uncertain ownership because those runs cannot be retired safely.
func (r Record) Active() bool {
	return r.Status == StatusStarting || r.Status == StatusRunning || r.Status == StatusStopping || r.Status == StatusUnknown
}

// MaxLogTextBytes bounds one captured line or fragment before JSON encoding.
const MaxLogTextBytes = 32 * 1024

// MaxLogFileBytes bounds each of output.ndjson and its single .1 predecessor.
const MaxLogFileBytes = 10 * 1024 * 1024

// LogRecord captures one stream line, or a bounded fragment of an oversized line.
// Invalid UTF-8 uses Encoding "base64" and Data instead of Text.
type LogRecord struct {
	Sequence uint64    `json:"seq"`
	Time     time.Time `json:"time"`
	Stream   string    `json:"stream"`
	Text     string    `json:"text,omitempty"`
	Encoding string    `json:"encoding,omitempty"`
	Data     string    `json:"data,omitempty"`
}
