package env

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

const (
	ReclaimCommandScratch = "command-scratch"
	// EnvScratchDirName is the per-environment scratch directory inside an
	// environment root, preserved across archive and restore until permanent deletion.
	EnvScratchDirName = ".scratch"
)

// ScratchRoot returns the command-scratch root under Xwing home.
func ScratchRoot() string { return filepath.Join(Home(), "scratch") }

// SessionScratchPath returns the per-environment scratch directory for id.
func SessionScratchPath(id string) string { return filepath.Join(SessionPath(id), EnvScratchDirName) }

func validScratchSessionID(id string) error {
	if id == "" || id == "." || id == ".." || id == "envs" || filepath.Base(id) != id || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("invalid scratch environment identity %q", id)
	}
	return nil
}

// EnsureSessionScratch creates and returns the per-environment scratch
// directory directly inside root, refusing symlinks or non-directories.
func EnsureSessionScratch(root string) (string, error) {
	if err := ensureScratchRoot(root); err != nil {
		return "", err
	}
	return filepath.Join(root, EnvScratchDirName), nil
}

// InspectSessionScratch validates and returns the per-environment scratch path
// inside root without creating directories.
func InspectSessionScratch(root string) (string, error) {
	if err := validatePlainExistingPath(Home(), root); err != nil {
		return "", err
	}
	if err := validateScratchRoot(root); err != nil {
		return "", err
	}
	return filepath.Join(root, EnvScratchDirName), nil
}

func ensureScratchRoot(root string) error {
	scratch := filepath.Join(root, EnvScratchDirName)
	info, err := os.Lstat(scratch)
	if os.IsNotExist(err) {
		if err := os.Mkdir(scratch, 0o700); err != nil && !os.IsExist(err) {
			return err
		}
		info, err = os.Lstat(scratch)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("session scratch path %s must be a real directory", scratch)
	}
	return os.Chmod(scratch, 0o700)
}

func validateScratchRoot(root string) error {
	scratch := filepath.Join(root, EnvScratchDirName)
	info, err := os.Lstat(scratch)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("session scratch path %s must be a real directory", scratch)
	}
	return nil
}

func commandScratchRoot() string {
	root, _ := filepath.Abs(Home())
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	return filepath.Join(root, "scratch")
}

// RunScratch gives a foreground command a private TMPDIR and removes it only
// after the native owner acknowledges that all descendants have exited.
func RunScratch(ctx context.Context, session Session, cmd *exec.Cmd) error {
	if err := processowner.Supported(); err != nil {
		return err
	}
	if err := validScratchSessionID(session.ID); err != nil {
		return errors.New("invalid scratch session identity")
	}
	root := filepath.Join(commandScratchRoot(), session.ID)
	if filepath.Dir(root) != commandScratchRoot() {
		return errors.New("invalid scratch session identity")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	run, err := os.MkdirTemp(root, "run-")
	if err != nil {
		return err
	}
	tmp := filepath.Join(run, "tmp")
	if err := os.Mkdir(tmp, 0o700); err != nil {
		return errors.Join(err, os.RemoveAll(run))
	}
	if cmd.Env == nil {
		cmd.Env = os.Environ()
	}
	environment := make([]string, 0, len(cmd.Env)+1)
	for _, value := range cmd.Env {
		if !strings.HasPrefix(value, "TMPDIR=") {
			environment = append(environment, value)
		}
	}
	cmd.Env = append(environment, "TMPDIR="+tmp)
	err = processowner.Run(ctx, cmd, scratchOwnerOptions(run))
	var exit *processowner.ExitError
	if errors.As(err, &exit) {
		exit.Subject = "command"
	}
	var notStarted *processowner.NotStartedError
	if errors.As(err, &notStarted) || commandScratchComplete(run) {
		return errors.Join(err, removeFinishedScratch(run))
	}
	if _, statErr := os.Lstat(run); os.IsNotExist(statErr) {
		return err
	}
	return errors.Join(err, fmt.Errorf("scratch retained pending verified cleanup: %s", run))
}

func scratchOwnerOptions(run string) processowner.Options {
	return processowner.Options{Root: run, Scope: filepath.Base(filepath.Dir(run)) + "/scratch/" + filepath.Base(run)}
}

func commandScratchComplete(run string) bool {
	if filepath.Clean(run) != run || filepath.Dir(filepath.Dir(run)) != commandScratchRoot() || !strings.HasPrefix(filepath.Base(run), "run-") {
		return false
	}
	real, err := filepath.EvalSymlinks(run)
	if err != nil || real != run {
		return false
	}
	owners, err := filepath.Glob(filepath.Join(run, "*.json"))
	if err != nil || len(owners) != 1 {
		return false
	}
	options := scratchOwnerOptions(run)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	status, err := processowner.Inspect(ctx, options, processowner.Reference{Path: owners[0], Scope: options.Scope})
	return err == nil && status.Complete
}

// commandScratchItems lists completed scratch scopes, recording on scan each
// one it cannot read in full; those are kept.
func commandScratchItems(scan *storageScan) []Reclaimable {
	root := commandScratchRoot()
	sessions, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		scan.unreadable = append(scan.unreadable, unreadableEntry(root, err))
		return nil
	}
	var items []Reclaimable
	for _, session := range sessions {
		if !session.IsDir() || session.Name() == "envs" || scan.held(session.Name()) {
			continue
		}
		sessionPath := filepath.Join(root, session.Name())
		runs, err := os.ReadDir(sessionPath)
		if err != nil {
			if !os.IsNotExist(err) {
				scan.unreadable = append(scan.unreadable, unreadableEntry(sessionPath, err))
			}
			continue
		}
		for _, run := range runs {
			path := filepath.Join(root, session.Name(), run.Name())
			if !run.IsDir() || !commandScratchComplete(path) {
				continue
			}
			stats, ok := scan.stats(path)
			if !ok {
				continue
			}
			items = append(items, Reclaimable{
				SessionID: session.Name(), Kind: ReclaimCommandScratch, Path: path,
				Bytes: stats.bytes + scan.links.claim(stats.linked), Modified: stats.newest.UTC().Format(time.RFC3339), stats: stats,
			})
		}
	}
	return items
}

// Retain completion metadata until the payload is gone, so failed removal stays retryable.
// Go module caches need owner write on completed user-owned directories.
func removeFinishedScratch(run string) error {
	payload := filepath.Join(run, "tmp")
	if err := removeScratchTree(payload); err != nil {
		return err
	}
	return os.RemoveAll(run)
}

func removeScratchTree(target string) error {
	err := os.RemoveAll(target)
	if errors.Is(err, fs.ErrPermission) {
		_ = filepath.WalkDir(target, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil || !entry.IsDir() {
				return nil
			}
			info, infoErr := entry.Info()
			if infoErr == nil && ownedByUser(info) && info.Mode().Perm()&0o700 != 0o700 {
				_ = os.Chmod(path, info.Mode().Perm()|0o700)
			}
			return nil
		})
		err = os.RemoveAll(target)
	}
	return err
}
