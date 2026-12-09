package apprun

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var pathID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

const maxRecordBytes = 2 << 20

func (s Store) sessionPath(id string) (string, error) {
	if !filepath.IsAbs(s.Root) || !pathID.MatchString(id) {
		return "", errors.New("managed runs need an absolute store and valid session ID")
	}
	path := filepath.Join(s.Root, id)
	return path, rejectSymlinks(path)
}

func rejectSymlinks(path string) error {
	for current := path; current != filepath.Dir(current); current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("managed run path contains a symlink: %s", current)
		}
	}
	return nil
}

func privateDirectory(path string) error {
	if err := rejectSymlinks(path); err != nil {
		return err
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	return os.Chmod(path, 0o700)
}

func openPrivate(path string, flags int) (*os.File, error) {
	if err := rejectSymlinks(path); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		_ = f.Close()
		return nil, fmt.Errorf("managed run artifact must be a private regular file: %s", path)
	}
	return f, nil
}

func (s Store) lock(ctx context.Context, sessionID string) (func(), error) {
	dir, err := s.sessionPath(sessionID)
	if err != nil {
		return nil, err
	}
	if err := privateDirectory(dir); err != nil {
		return nil, err
	}
	f, err := openPrivate(filepath.Join(dir, ".start.lock"), unix.O_CREAT|unix.O_RDWR)
	if err != nil {
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if err == nil {
			return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
		}
		if !errors.Is(err, unix.EWOULDBLOCK) && !errors.Is(err, unix.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func (s Store) recordPath(sessionID, id string) (string, error) {
	if !pathID.MatchString(id) {
		return "", errors.New("invalid managed run ID")
	}
	dir, err := s.sessionPath(sessionID)
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, id, "record.json")
	return path, rejectSymlinks(path)
}

func (s Store) read(sessionID, id string) (Record, error) {
	path, err := s.recordPath(sessionID, id)
	if err != nil {
		return Record{}, err
	}
	f, err := openPrivate(path, unix.O_RDONLY)
	if err != nil {
		return Record{}, err
	}
	defer f.Close()
	var record Record
	if err := json.NewDecoder(io.LimitReader(f, maxRecordBytes)).Decode(&record); err != nil {
		return Record{}, fmt.Errorf("read managed run %s: %w", id, err)
	}
	if record.Version != 1 || record.ID != id || record.SessionID != sessionID {
		return Record{}, fmt.Errorf("managed run %s identity or version differs from its location", id)
	}
	record.LogPath = filepath.Join(filepath.Dir(path), "output.ndjson")
	return record, nil
}

func encodeRecord(record Record) ([]byte, error) {
	data, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if len(data) > maxRecordBytes {
		return nil, errors.New("managed run record exceeds 2 MiB")
	}
	return data, nil
}

func (s Store) create(record Record) error {
	path, err := s.recordPath(record.SessionID, record.ID)
	if err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := s.write(record); err != nil {
		return errors.Join(err, os.Remove(filepath.Dir(path)))
	}
	return nil
}

func (s Store) write(record Record) error {
	data, err := encodeRecord(record)
	if err != nil {
		return err
	}
	path, err := s.recordPath(record.SessionID, record.ID)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".record-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s Store) observed(record Record) Record {
	switch record.Status {
	case StatusExited, StatusStopped, StatusFailed:
		if record.finished() {
			return record
		}
	case StatusStarting, StatusRunning, StatusStopping:
		alive, err := s.supervisorAlive(record)
		if err == nil && alive {
			return record
		}
		// safety: the supervisor writes its receipt before it exits, so a receipt written since record was read settles the run.
		if latest, readErr := s.read(record.SessionID, record.ID); readErr == nil && latest.finished() {
			return latest
		}
		if err != nil {
			record.Error = err.Error()
		} else {
			members, inspectErr := groupMembers(record.Supervisor.PID)
			if inspectErr == nil && len(members) == 0 {
				record.Status, record.ExitCode, record.FinishedAt = StatusExited, nil, time.Time{}
				record.Error = "supervisor disappeared without an exit receipt; no application group remains"
				return record
			}
			record.Error = "supervisor disappeared before recording completion; process ownership is uncertain"
		}
	}
	record.Status = StatusUnknown
	if record.Error == "" {
		record.Error = "managed run state is incomplete or unrecognized"
	}
	return record
}

// List returns retained runs newest first, reporting uncertain ownership explicitly.
func (s Store) List(sessionID string) ([]Record, error) {
	dir, err := s.sessionPath(sessionID)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return []Record{}, nil
	}
	if err != nil {
		return nil, err
	}
	var records []Record
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if !entry.IsDir() {
			return nil, fmt.Errorf("unexpected managed run artifact: %s", entry.Name())
		}
		record, err := s.read(sessionID, entry.Name())
		if err != nil {
			return nil, err
		}
		records = append(records, s.observed(record))
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].ID > records[j].ID
		}
		return records[i].CreatedAt.After(records[j].CreatedAt)
	})
	return records, nil
}

// Status resolves an exact ID or the newest retained invocation of a name.
func (s Store) Status(sessionID, ref string) (Record, error) {
	records, err := s.List(sessionID)
	if err != nil {
		return Record{}, err
	}
	for _, record := range records {
		if record.ID == ref {
			return record, nil
		}
	}
	for _, record := range records {
		if record.Name == ref {
			return record, nil
		}
	}
	return Record{}, fmt.Errorf("managed run %q not found in environment %s", ref, sessionID)
}

// Stop asks only a verified supervisor to stop its owned application group.
func (s Store) Stop(ctx context.Context, sessionID, ref string) (Record, error) {
	unlock, err := s.lock(ctx, sessionID)
	if err != nil {
		return Record{}, err
	}
	defer unlock()
	record, err := s.Status(sessionID, ref)
	if err != nil {
		return record, err
	}
	if record.Status == StatusUnknown {
		return record, fmt.Errorf("refusing to signal managed run %s: %s", record.ID, record.Error)
	}
	if record.Active() {
		if err := s.signalSupervisor(record); err != nil {
			return record, err
		}
	}
	deadline := time.NewTimer(12 * time.Second)
	defer deadline.Stop()
	for {
		latest, err := s.read(sessionID, record.ID)
		if err != nil {
			return record, err
		}
		latest = s.observed(latest)
		if !latest.Active() {
			if alive, err := s.supervisorAlive(latest); err == nil && !alive {
				return latest, nil
			}
		}
		if latest.Status == StatusUnknown {
			return latest, fmt.Errorf("managed run ownership became uncertain: %s", latest.Error)
		}
		select {
		case <-ctx.Done():
			return latest, ctx.Err()
		case <-deadline.C:
			return latest, errors.New("managed supervisor did not finish shutdown; run remains retained")
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// StopSession stops active managed runs without touching unrelated processes.
func (s Store) StopSession(ctx context.Context, sessionID string) ([]Record, error) {
	records, err := s.List(sessionID)
	if err != nil {
		return nil, err
	}
	var stopped []Record
	var failures []error
	for _, record := range records {
		if !record.Active() {
			continue
		}
		result, err := s.Stop(ctx, sessionID, record.ID)
		stopped = append(stopped, result)
		if err != nil {
			failures = append(failures, err)
		}
	}
	return stopped, errors.Join(failures...)
}
