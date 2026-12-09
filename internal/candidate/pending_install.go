package candidate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

// PendingInstall retains an incomplete launch independently of any published artifact.
type PendingInstall struct {
	Version   int                    `json:"version"`
	SessionID string                 `json:"session_id"`
	Tool      string                 `json:"tool"`
	Source    string                 `json:"source"`
	Profile   string                 `json:"runtime_profile"`
	Stage     string                 `json:"stage"`
	Owner     processowner.Reference `json:"owner"`
}

func (s Store) installOwnerRoot() string { return filepath.Join(s.Root, ".process-owners") }
func installScope(session Session, tool, stage string) string {
	return session.ID + "/" + tool + "/install/" + filepath.Base(stage)
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s Store) pendingPath(session Session, tool string) (string, error) {
	dir, err := s.toolDir(session, tool)
	return filepath.Join(dir, "pending-install.json"), err
}

// Pending reads ownership metadata without creating locks or running any manager.
func (s Store) Pending(session Session, tool string) (*PendingInstall, error) {
	path, err := s.pendingPath(session, tool)
	if err != nil {
		return nil, err
	}
	if err = noSymlinkPath(path); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Mode().Perm()&0o077 != 0 || stat.Size() > 16384 {
		return nil, errors.New("pending installer metadata is not a private bounded regular file")
	}
	var p PendingInstall
	decoder := json.NewDecoder(io.LimitReader(f, 16385))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&p); err != nil {
		return nil, fmt.Errorf("pending installer metadata is malformed: %w", err)
	}
	if err = decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return nil, errors.New("pending installer metadata has trailing data")
	}
	dir, _ := s.toolDir(session, tool)
	if p.Version != 1 || p.SessionID != session.ID || p.Tool != tool || !filepath.IsAbs(p.Source) || filepath.Clean(p.Source) != p.Source || (!within(session.Root, p.Source) && p.Source != session.Root) || !filepath.IsAbs(p.Stage) || filepath.Clean(p.Stage) != p.Stage || filepath.Dir(p.Stage) != filepath.Join(dir, "generations") || !filepath.IsAbs(p.Owner.Path) || filepath.Clean(p.Owner.Path) != p.Owner.Path || !within(s.installOwnerRoot(), p.Owner.Path) || p.Owner.Scope != installScope(session, tool, p.Stage) {
		return nil, errors.New("pending installer identity does not match its session, stage and owner scope")
	}
	return &p, nil
}

func (s Store) registerPending(session Session, p PendingInstall) error {
	old, err := s.Pending(session, p.Tool)
	if err != nil {
		return err
	}
	if old != nil {
		return errors.New("another installer still requires verified cleanup")
	}
	path, err := s.pendingPath(session, p.Tool)
	if err != nil {
		return err
	}
	return atomicJSON(path, p)
}

func (s Store) clearPending(session Session, p PendingInstall) error {
	current, err := s.Pending(session, p.Tool)
	if err != nil {
		return err
	}
	if current == nil {
		return nil
	}
	if *current != p {
		return errors.New("pending installer changed during cleanup")
	}
	path, _ := s.pendingPath(session, p.Tool)
	return os.Remove(path)
}

// RetirePending retries only authenticated current-owner cleanup under the session lock.
func (s Store) RetirePending(ctx context.Context, session Session, tool string) error {
	p, err := s.Pending(session, tool)
	if err != nil {
		return err
	}
	if p == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	options := processowner.Options{Root: s.installOwnerRoot(), Scope: p.Owner.Scope}
	if err = processowner.Stop(ctx, options, p.Owner); err != nil {
		return fmt.Errorf("installer cleanup remains unverified; staging and prior artifact retained: %w", err)
	}
	status, err := processowner.Inspect(ctx, options, p.Owner)
	if err != nil {
		return err
	}
	if !status.Complete {
		return &processowner.IncompleteError{RecordPath: p.Owner.Path, Reason: "installer descendants have not acknowledged cleanup"}
	}
	dir, _ := s.toolDir(session, tool)
	if data, e := os.ReadFile(filepath.Join(dir, "record.json")); e == nil {
		var published Record
		if json.Unmarshal(data, &published) != nil || (published.FormatVersion != 1 && published.FormatVersion != 2) {
			return errors.New("published candidate is unreadable; installer staging retained")
		}
		if published.Binary != "" && within(p.Stage, published.Binary) {
			return errors.New("pending stage contains the published artifact; refusing deletion")
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	if err = noSymlinkPath(p.Stage); err != nil {
		return err
	}
	if err = os.RemoveAll(p.Stage); err != nil {
		return err
	}
	return s.clearPending(session, *p)
}

func (s Store) pendingRecord(session Session, p *PendingInstall) Record {
	dir, _ := s.toolDir(session, p.Tool)
	return Record{FormatVersion: 2, RuntimeContract: CurrentRuntimeContract, Kind: "pending_install", Tool: p.Tool, SessionID: session.ID, SessionNumber: session.Number, Source: p.Source, Profile: p.Profile, RuntimeRoot: filepath.Join(dir, "runtime"), Bin: filepath.Join(dir, "bin"), LastAttemptLog: filepath.Join(dir, "last-install.log"), BuildLog: filepath.Join(p.Stage, "build.log"), Status: "cleanup_unverified", Problem: "installer cleanup is unverified; retry current xwing tool install or remove", PendingInstall: p}
}

func (s Store) finishInstallAttempt(ctx context.Context, session Session, p *PendingInstall, runErr error) (bool, error) {
	if p == nil {
		return false, runErr
	}
	var incomplete *processowner.IncompleteError
	if errors.As(runErr, &incomplete) {
		return true, runErr
	}
	var notStarted *processowner.NotStartedError
	if !errors.As(runErr, &notStarted) {
		proof, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		status, err := processowner.Inspect(proof, processowner.Options{Root: s.installOwnerRoot(), Scope: p.Owner.Scope}, p.Owner)
		if err != nil || !status.Complete {
			return true, errors.Join(runErr, &processowner.IncompleteError{RecordPath: p.Owner.Path, Reason: "installer terminal cleanup was not verified"})
		}
	}
	if err := s.clearPending(session, *p); err != nil {
		return true, errors.Join(runErr, &processowner.IncompleteError{RecordPath: p.Owner.Path, Reason: "installer ownership marker could not be retired"})
	}
	return false, runErr
}
