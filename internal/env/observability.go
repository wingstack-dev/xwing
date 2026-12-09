package env

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const generatedStateDir = ".xwing-state"

type Event struct {
	ID         string            `json:"id"`
	At         string            `json:"at"`
	Type       string            `json:"type"`
	Repository string            `json:"repository,omitempty"`
	Details    map[string]string `json:"details,omitempty"`
	Agent      *AgentIdentity    `json:"agent,omitempty"`
}

// GeneratedStatePath is the directory holding an environment's event log,
// operations, snapshots, and logs.
func GeneratedStatePath(id string) string {
	return filepath.Join(SessionPath(id), generatedStateDir)
}

func EventsPath(id string) string {
	return filepath.Join(GeneratedStatePath(id), "events.jsonl")
}

func EnsureGeneratedState(id string) error {
	root := GeneratedStatePath(id)
	for _, path := range []string{root, filepath.Join(root, "operations"), filepath.Join(root, "snapshots"), filepath.Join(root, "logs")} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// RecordEvent appends an event to the environment's log, attributed to the
// agent session running xwing when one is detected.
func RecordEvent(id, eventType, repository string, details map[string]string) (Event, error) {
	event, err := newEvent(eventType, repository, details, DetectAgent(os.Getenv))
	if err != nil {
		return Event{}, err
	}
	release, err := lockEventLog(id)
	if err != nil {
		return Event{}, err
	}
	defer release()
	return event, appendEvent(id, event)
}

func newEvent(eventType, repository string, details map[string]string, agent *AgentIdentity) (Event, error) {
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		return Event{}, fmt.Errorf("event type is required")
	}
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return Event{}, err
	}
	return Event{ID: hex.EncodeToString(random), At: time.Now().UTC().Format(time.RFC3339Nano), Type: eventType, Repository: strings.TrimSpace(repository), Details: details, Agent: agent}, nil
}

func lockEventLog(id string) (func(), error) {
	if err := EnsureGeneratedState(id); err != nil {
		return nil, err
	}
	return acquireLock("events-" + id)
}

func appendEvent(id string, event Event) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(EventsPath(id), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(append(data, '\n')); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func ReadEvents(id string, since time.Time, limit int) ([]Event, error) {
	file, err := os.Open(EventsPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return []Event{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	// bug: RFC3339Nano trims trailing zeros, so string order puts .6Z after .677178Z.
	type timedEvent struct {
		event Event
		at    time.Time
		seq   int
	}
	var timed []timedEvent
	scanner := bufio.NewScanner(file)
	buffer := make([]byte, 64*1024)
	scanner.Buffer(buffer, 1024*1024)
	for scanner.Scan() {
		var event Event
		if err := json.Unmarshal(scanner.Bytes(), &event); err != nil {
			return nil, fmt.Errorf("read %s: %w", EventsPath(id), err)
		}
		at, err := time.Parse(time.RFC3339Nano, event.At)
		if err != nil {
			return nil, fmt.Errorf("read %s: invalid event time %q", EventsPath(id), event.At)
		}
		if since.IsZero() || !at.Before(since) {
			timed = append(timed, timedEvent{event: event, at: at, seq: len(timed)})
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	sort.Slice(timed, func(i, j int) bool {
		if timed[i].at.Equal(timed[j].at) {
			return timed[i].seq > timed[j].seq
		}
		return timed[i].at.After(timed[j].at)
	})
	if limit > 0 && len(timed) > limit {
		timed = timed[:limit]
	}
	events := make([]Event, 0, len(timed))
	for _, item := range timed {
		events = append(events, item.event)
	}
	return events, nil
}
