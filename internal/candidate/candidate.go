// Package candidate publishes worktree tools without changing stable installations.
package candidate

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/processowner"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

// Session identifies the environment independently of its mutable name.
type (
	Session struct {
		ID     string
		Number int
		Root   string
	}
	// Store keeps candidates and persistent runtime state outside removable worktrees.
	Store struct{ Root, LauncherDir, Manager string }
	// Identity records source content, including uncommitted and untracked inputs.
	Identity struct {
		Head   string `json:"head"`
		Dirty  bool   `json:"dirty"`
		Digest string `json:"digest"`
	}
	// Record describes one published generation and its most recent failed attempt.
	Record struct {
		PendingInstall  *PendingInstall `json:"pending_install,omitempty"`
		FormatVersion   int             `json:"format_version"`
		RuntimeContract int             `json:"runtime_contract"`
		ManagerDigest   string          `json:"manager_digest,omitempty"`
		Problem         string          `json:"problem,omitempty"`
		BuildLog        string          `json:"build_log,omitempty"`
		LastAttemptLog  string          `json:"last_attempt_log,omitempty"`
		Kind            string          `json:"kind"`
		Tool            string          `json:"tool"`
		SessionID       string          `json:"session_id"`
		SessionNumber   int             `json:"session_number"`
		Source          string          `json:"source"`
		Profile         string          `json:"runtime_profile"`
		Generation      string          `json:"generation,omitempty"`
		ArtifactDigest  string          `json:"artifact_digest,omitempty"`
		Manager         string          `json:"manager,omitempty"`
		Binary          string          `json:"binary,omitempty"`
		Launcher        string          `json:"launcher"`
		RuntimeRoot     string          `json:"runtime_root"`
		Bin             string          `json:"bin"`
		Identity        Identity        `json:"source_identity"`
		BuiltAt         string          `json:"built_at,omitempty"`
		LastFailed      string          `json:"last_failed,omitempty"`
		Status          string          `json:"status"`
		Stale           bool            `json:"stale"`
	}
)

// CurrentRuntimeContract fences managers that lack protected process ownership.
const CurrentRuntimeContract = 2

// LegacyRuntimeContract preserves old process metadata without authorizing cleanup.
const LegacyRuntimeContract = 1

// NeedsRefresh reports whether execution would reuse a legacy manager contract.
func (r Record) NeedsRefresh() bool {
	return r.Profile != "build-only" && (r.FormatVersion != 2 || r.RuntimeContract != CurrentRuntimeContract)
}

var (
	namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	idPattern   = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
)

func (s Store) sessionDir(session Session) (string, error) {
	if !idPattern.MatchString(session.ID) || session.Number < 1 || !filepath.IsAbs(session.Root) || !filepath.IsAbs(s.Root) {
		return "", fmt.Errorf("invalid candidate session or store path")
	}
	return filepath.Join(s.Root, session.ID), nil
}

func (s Store) toolDir(session Session, tool string) (string, error) {
	if !namePattern.MatchString(tool) {
		return "", fmt.Errorf("invalid tool name %q", tool)
	}
	root, err := s.sessionDir(session)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, tool), nil
}

// Lock serializes publication and cleanup; runs hold a shared lock until exit.
func (s Store) Lock(session Session, exclusive bool) (func(), error) {
	root, err := s.sessionDir(session)
	if err != nil {
		return nil, err
	}
	if err = noSymlinkPath(root); err != nil {
		return nil, err
	}
	if err = os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(root, ".lock")
	fd, err := unix.Open(lockPath, unix.O_CREAT|unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), lockPath)
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("candidate lock must be a regular file")
	}
	op := unix.LOCK_SH
	if exclusive {
		op = unix.LOCK_EX
	}
	if err = unix.Flock(int(f.Fd()), op|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("candidate environment is busy; retry after its build or invocation exits: %w", err)
	}
	return func() { _ = unix.Flock(int(f.Fd()), unix.LOCK_UN); _ = f.Close() }, nil
}

// SourceIdentity hashes Git-selected source bytes; ignored build caches are excluded.
func SourceIdentity(ctx context.Context, source string) (Identity, error) {
	git := func(args ...string) ([]byte, error) {
		cmd := gitenv.CommandContext(ctx, source, append([]string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}, args...)...)
		cmd.Env = cleanGitEnvironment(os.Environ())
		return cmd.Output()
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		return Identity{}, fmt.Errorf("source HEAD: %w", err)
	}
	objectFormat, err := git("rev-parse", "--show-object-format")
	if err != nil {
		return Identity{}, err
	}
	staged, err := git("diff-index", "--cached", "--name-only", "--no-ext-diff", "HEAD", "--")
	if err != nil {
		return Identity{}, err
	}
	indexed, err := git("ls-files", "--stage", "-z")
	if err != nil {
		return Identity{}, err
	}
	type entry struct{ mode, object string }
	entries := map[string]entry{}
	for _, line := range strings.Split(string(indexed), "\x00") {
		if line == "" {
			continue
		}
		metadata, name, ok := strings.Cut(line, "\t")
		fields := strings.Fields(metadata)
		if !ok || len(fields) != 3 || fields[2] != "0" {
			return Identity{}, fmt.Errorf("source index contains unresolved entries")
		}
		entries[name] = entry{fields[0], fields[1]}
	}
	files, err := git("ls-files", "--cached", "--others", "--exclude-standard", "-z")
	if err != nil {
		return Identity{}, err
	}
	names := strings.Split(strings.TrimRight(string(files), "\x00"), "\x00")
	sort.Strings(names)
	h := sha256.New()
	_, _ = h.Write(head)
	_, _ = h.Write(indexed)
	dirty := len(staged) > 0
	last := ""
	for _, name := range names {
		if name == "" || name == last {
			continue
		}
		last = name
		path := filepath.Join(source, name)
		info, e := os.Lstat(path)
		if os.IsNotExist(e) {
			dirty = true
			_, _ = fmt.Fprintf(h, "%s\x00deleted\x00", name)
			continue
		}
		if e != nil {
			return Identity{}, e
		}
		indexedEntry, tracked := entries[name]
		dirty = dirty || !tracked
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%d\x00", name, info.Mode(), info.Size())
		var blob hash.Hash = sha1.New()
		if strings.TrimSpace(string(objectFormat)) == "sha256" {
			blob = sha256.New()
		}
		var mode string
		if info.Mode()&os.ModeSymlink != 0 {
			mode = "120000"
			target, e := os.Readlink(path)
			if e != nil {
				return Identity{}, e
			}
			_, _ = fmt.Fprintf(blob, "blob %d\x00", len(target))
			_, _ = io.WriteString(io.MultiWriter(h, blob), target)
		} else if info.Mode().IsRegular() {
			mode = "100644"
			if info.Mode().Perm()&0o111 != 0 {
				mode = "100755"
			}
			_, _ = fmt.Fprintf(blob, "blob %d\x00", info.Size())
			f, e := os.Open(path)
			if e != nil {
				return Identity{}, e
			}
			_, e = io.Copy(io.MultiWriter(h, blob), f)
			_ = f.Close()
			if e != nil {
				return Identity{}, e
			}
		} else {
			return Identity{}, fmt.Errorf("unsupported source input %s", path)
		}
		dirty = dirty || mode != indexedEntry.mode || hex.EncodeToString(blob.Sum(nil)) != indexedEntry.object
		_, _ = h.Write([]byte{0})
	}
	return Identity{strings.TrimSpace(string(head)), dirty, hex.EncodeToString(h.Sum(nil))}, nil
}

func atomicJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return atomicFile(path, append(data, '\n'), 0o600)
}

func atomicFile(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".write-")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if err = f.Chmod(mode); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp, path)
}
func quote(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'" }
func (s Store) launcher(session Session, tool string) []byte {
	return []byte("#!/bin/sh\n# xwing candidate " + session.ID + " " + tool + "\nexport XWING_HOME=" + quote(filepath.Dir(s.Root)) + "\nexec " + quote(s.Manager) + " tool run --session " + quote("id:"+session.ID) + " --tool " + quote(tool) + " -- \"$@\"\n")
}

func checkManaged(path string, want []byte) error {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || string(data) != string(want) {
		return fmt.Errorf("launcher collision at %s; refusing to replace an unmanaged command", path)
	}
	return nil
}

func executable(path, root string) error {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return fmt.Errorf("artifact escapes private staging directory")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if resolved != path {
		return fmt.Errorf("artifact must not contain symlinks: %s", path)
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("installer did not produce a regular executable at XWING_TOOL_DEST")
	}
	if err = unix.Access(path, unix.X_OK); err != nil {
		return fmt.Errorf("artifact is not executable: %w", err)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink != 1 {
		return fmt.Errorf("installer artifact must not be hard linked")
	}
	return nil
}

// Install runs a repository's declared argv hook and atomically publishes its output.
// The caller holds the exclusive session lock and validates the runtime profile first.
// It keeps the new generation and the one it replaced and removes older ones, so
// the caller must first verify that no process runs from the prior runtime.
func (s Store) Install(ctx context.Context, session Session, source, tool string, hook projectenv.Tool, log io.Writer) (result Record, err error) {
	dir, err := s.toolDir(session, tool)
	if err != nil {
		return result, err
	}
	if !filepath.IsAbs(source) || !filepath.IsAbs(s.Manager) || !filepath.IsAbs(s.LauncherDir) {
		return result, fmt.Errorf("candidate source, manager and launcher paths must be absolute")
	}
	if len(hook.Install) == 0 {
		return result, fmt.Errorf("tool %s has no install hook", tool)
	}
	if source != session.Root && !within(session.Root, source) {
		return result, errors.New("candidate source must belong to its session")
	}
	if err = s.RetirePending(ctx, session, tool); err != nil {
		return result, err
	}
	retainStage := false
	if err = noSymlinkPath(dir); err != nil {
		return result, err
	}
	if err = os.MkdirAll(filepath.Join(dir, "generations"), 0o700); err != nil {
		return result, err
	}
	if err = os.MkdirAll(s.LauncherDir, 0o755); err != nil {
		return result, err
	}
	manager, managerDigest, snapshotErr := s.snapshotManager()
	if snapshotErr != nil {
		return result, snapshotErr
	}
	s.Manager = manager
	launcher := filepath.Join(s.LauncherDir, "x-"+tool+"-"+strconv.Itoa(session.Number))
	content := s.launcher(session, tool)
	previous, loadErr := s.Load(session, tool, false)
	if loadErr != nil && !os.IsNotExist(loadErr) {
		return result, loadErr
	}
	expected := content
	if previous.Manager != "" {
		oldStore := s
		oldStore.Manager = previous.Manager
		expected = oldStore.launcher(session, tool)
	}
	if err = checkManaged(launcher, expected); err != nil {
		return result, err
	}
	result = previous
	result.FormatVersion = 2
	result.RuntimeContract = CurrentRuntimeContract
	result.Manager = s.Manager
	result.ManagerDigest = managerDigest
	result.Kind = "candidate"
	result.Tool = tool
	result.SessionID = session.ID
	result.SessionNumber = session.Number
	result.Source = source
	result.Profile = hook.Runtime
	result.Launcher = launcher
	result.RuntimeRoot = filepath.Join(dir, "runtime")
	result.Bin = filepath.Join(dir, "bin")
	result.LastAttemptLog = ""
	defer func() {
		if err != nil {
			if retainStage && previous.Tool == "" {
				return
			}
			failed := previous
			if failed.Tool == "" {
				failed = result
				failed.Status = "missing"
			}
			failed.LastFailed = err.Error()
			failed.LastAttemptLog = result.LastAttemptLog
			_ = atomicJSON(filepath.Join(dir, "record.json"), failed)
		}
	}()
	before, err := SourceIdentity(ctx, source)
	if err != nil {
		return result, err
	}
	if _, e := os.Stat(filepath.Join(source, projectenv.ManifestName)); e == nil {
		project, e := projectenv.Open(source, "", "")
		if e != nil {
			return result, e
		}
		declared, ok := project.Manifest.Tools[tool]
		if !ok || !reflect.DeepEqual(declared, hook) {
			return result, fmt.Errorf("install contract changed; retry against the current manifest")
		}
	}
	stage, err := os.MkdirTemp(filepath.Join(dir, "generations"), "g-")
	if err != nil {
		return result, err
	}
	published := false
	defer func() {
		if !published && !retainStage {
			_ = os.RemoveAll(stage)
		}
	}()
	dest := filepath.Join(stage, tool)
	gobin := stage
	cmd := exec.Command(hook.Install[0], hook.Install[1:]...)
	cmd.Dir = source
	buildLog, e := os.OpenFile(filepath.Join(stage, "build.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if e != nil {
		return result, e
	}
	result.LastAttemptLog = filepath.Join(dir, "last-install.log")
	tail := &tailBuffer{limit: 16 * 1024}
	cmd.Stdout = io.MultiWriter(buildLog, tail)
	cmd.Stderr = cmd.Stdout
	ambient := projectenv.Environment(cleanGitEnvironment(os.Environ()))
	for key, val := range map[string]string{"XWING_TOOL_SOURCE": source, "XWING_TOOL_DEST": dest, "XWING_TOOL_NAME": tool, "XWING_SESSION_ID": session.ID, "XWING_SESSION_NUMBER": strconv.Itoa(session.Number), "XWING_SESSION_ROOT": session.Root, "GOBIN": gobin} {
		ambient[key] = val
	}
	keys := make([]string, 0, len(ambient))
	for key := range ambient {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		cmd.Env = append(cmd.Env, key+"="+ambient[key])
	}
	var registered *PendingInstall
	options := processowner.Options{Root: s.installOwnerRoot(), Scope: installScope(session, tool, stage), Register: func(ref processowner.Reference) error {
		pending := PendingInstall{Version: 1, SessionID: session.ID, Tool: tool, Source: source, Profile: hook.Runtime, Stage: stage, Owner: ref}
		if e := s.registerPending(session, pending); e != nil {
			return e
		}
		registered = &pending
		return nil
	}}
	err = processowner.Run(ctx, cmd, options)
	retainStage, err = s.finishInstallAttempt(ctx, session, registered, err)
	closeErr := buildLog.Close()
	logLink := filepath.Join(dir, ".log-"+filepath.Base(stage))
	if linkErr := os.Link(filepath.Join(stage, "build.log"), logLink); linkErr == nil {
		if renameErr := os.Rename(logLink, result.LastAttemptLog); renameErr != nil {
			_ = os.Remove(logLink)
			if err == nil {
				err = renameErr
			}
		}
	} else if err == nil {
		err = linkErr
	}

	if err != nil {
		lines := strings.Split(strings.TrimSpace(string(tail.data)), "\n")
		if len(lines) > 20 {
			lines = lines[len(lines)-20:]
		}
		if len(tail.data) > 0 {
			_, _ = fmt.Fprintln(log, strings.Join(lines, "\n"))
		}
		_, _ = fmt.Fprintln(log, "Full install log:", result.LastAttemptLog)
		return result, fmt.Errorf("install hook for %s failed: %w", tool, err)
	}
	if closeErr != nil {
		return result, closeErr
	}
	if err = executable(dest, stage); err != nil {
		return result, err
	}
	after, err := SourceIdentity(ctx, source)
	if err != nil {
		return result, err
	}
	if before != after {
		return result, fmt.Errorf("source changed during install; previous candidate retained")
	}
	if err = os.MkdirAll(result.Bin, 0o700); err != nil {
		return result, err
	}
	privateLauncher := filepath.Join(result.Bin, tool)
	if err = checkManaged(privateLauncher, expected); err != nil {
		return result, err
	}
	oldPrivate, _ := os.ReadFile(privateLauncher)
	oldGlobal, _ := os.ReadFile(launcher)
	defer func() {
		if !published {
			for path, old := range map[string][]byte{privateLauncher: oldPrivate, launcher: oldGlobal} {
				now, e := os.ReadFile(path)
				if e != nil || string(now) != string(content) {
					continue
				}
				if old == nil {
					_ = os.Remove(path)
				} else {
					_ = atomicFile(path, old, 0o755)
				}
			}
		}
	}()
	if err = checkManaged(launcher, expected); err != nil {
		return result, err
	}
	if err = atomicFile(privateLauncher, content, 0o755); err != nil {
		return result, err
	}
	if err = atomicFile(launcher, content, 0o755); err != nil {
		return result, err
	}
	artifact, e := os.Open(dest)
	if e != nil {
		return result, e
	}
	hash := sha256.New()
	_, e = io.Copy(hash, artifact)
	_ = artifact.Close()
	if e != nil {
		return result, e
	}
	result.ArtifactDigest = hex.EncodeToString(hash.Sum(nil))
	result.BuildLog = filepath.Join(stage, "build.log")
	result.Generation = filepath.Base(stage)
	result.Binary = dest
	result.Identity = after
	result.BuiltAt = time.Now().UTC().Format(time.RFC3339Nano)
	result.LastFailed = ""
	result.Status = "ready"
	result.Stale = false
	if err = atomicJSON(filepath.Join(dir, "record.json"), result); err != nil {
		return result, err
	}
	published = true
	if pruneErr := pruneGenerations(filepath.Join(dir, "generations"), result.Generation, previous.Generation); pruneErr != nil {
		_, _ = fmt.Fprintln(log, "warning: retained older generations:", pruneErr)
	}
	return result, nil
}

func pruneGenerations(root string, keep ...string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	var errs []error
	for _, entry := range entries {
		if slices.Contains(keep, entry.Name()) {
			continue
		}
		errs = append(errs, os.RemoveAll(filepath.Join(root, entry.Name())))
	}
	return errors.Join(errs...)
}

// Load inspects the last successful candidate without running its binary.
func (s Store) Load(session Session, tool string, checkSource bool) (result Record, err error) {
	pending, err := s.Pending(session, tool)
	if err != nil {
		return Record{}, err
	}
	defer func() {
		if err == nil && pending != nil {
			result.PendingInstall = pending
			result.Status = "cleanup_unverified"
			result.Problem = "installer cleanup is unverified; retry current xwing tool install or remove"
		}
	}()
	dir, err := s.toolDir(session, tool)
	if err != nil {
		return Record{}, err
	}
	if err = noSymlinkPath(dir); err != nil {
		return Record{}, err
	}
	data, err := os.ReadFile(filepath.Join(dir, "record.json"))
	if os.IsNotExist(err) && pending != nil {
		return s.pendingRecord(session, pending), nil
	}
	if err != nil {
		return Record{}, err
	}
	var r Record
	if err = json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	if r.FormatVersion != 1 && r.FormatVersion != 2 {
		return r, fmt.Errorf("unsupported candidate record format %d; use a compatible Xwing manager to remove or reinstall this candidate", r.FormatVersion)
	}
	if r.FormatVersion == 2 && r.RuntimeContract != CurrentRuntimeContract && r.RuntimeContract != LegacyRuntimeContract {
		return r, fmt.Errorf("unsupported candidate runtime contract %d; use a compatible Xwing to inspect this candidate", r.RuntimeContract)
	}
	if r.RuntimeRoot != filepath.Join(dir, "runtime") || r.Bin != filepath.Join(dir, "bin") {
		return r, fmt.Errorf("candidate runtime paths do not match its private store")
	}
	if r.Tool != tool || r.SessionID != session.ID {
		return r, fmt.Errorf("candidate identity mismatch")
	}
	if r.Binary == "" {
		r.Status = "missing"
		return r, nil
	}
	if err = executable(r.Binary, filepath.Join(dir, "generations")); err != nil {
		r.Status = "missing"
		return r, nil
	}

	artifact, readErr := os.Open(r.Binary)
	if readErr != nil {
		r.Status = "missing"
		r.Problem = readErr.Error()
		return r, nil
	}
	hash := sha256.New()
	_, readErr = io.Copy(hash, artifact)
	_ = artifact.Close()
	if readErr != nil || hex.EncodeToString(hash.Sum(nil)) != r.ArtifactDigest {
		r.Status = "damaged"
		r.Problem = "artifact bytes differ from recorded SHA-256; reinstall the candidate"
		return r, nil
	}
	if r.ManagerDigest != "" {
		if readErr = verifyManager(r.Manager, r.ManagerDigest); readErr != nil {
			r.Status = "damaged"
			r.Problem = readErr.Error()
			return r, nil
		}
	}
	owner := s
	owner.Manager = r.Manager
	private := filepath.Join(r.Bin, r.Tool)
	data, readErr = os.ReadFile(private)
	if readErr != nil || string(data) != string(owner.launcher(session, tool)) {
		r.Status = "damaged"
		r.Problem = "private child launcher is missing or changed; reinstall the candidate"
		return r, nil
	}
	if readErr = executable(private, r.Bin); readErr != nil {
		r.Status = "damaged"
		r.Problem = readErr.Error()
		return r, nil
	}

	global, readErr := os.ReadFile(r.Launcher)
	if readErr != nil || string(global) != string(owner.launcher(session, tool)) {
		r.Status = "damaged"
		r.Problem = "namespaced launcher is missing or changed; reinstall the candidate"
		return r, nil
	}
	if readErr = checkManaged(r.Launcher, owner.launcher(session, tool)); readErr != nil {
		r.Status = "damaged"
		r.Problem = readErr.Error()
		return r, nil
	}
	if readErr = unix.Access(r.Launcher, unix.X_OK); readErr != nil {
		r.Status = "damaged"
		r.Problem = "namespaced launcher is not executable; reinstall the candidate"
		return r, nil
	}
	r.Status = "ready"
	r.Problem = ""
	if checkSource {
		current, e := SourceIdentity(context.Background(), r.Source)
		r.Stale = e != nil || current != r.Identity
		if e != nil {
			r.Problem = "source inspection failed: " + e.Error()
		}
		if r.Stale {
			r.Status = "stale"
		}
	}
	if r.NeedsRefresh() {
		r.Status = "refresh_required"
		r.Problem = "legacy candidate manager lacks protected process ownership; refresh with the current xwing tool install after its runtime is verified inactive; do not run the retained launcher"
	}
	return r, nil
}

// List returns recorded tools in deterministic order.
func (s Store) List(session Session, checkSource bool) ([]Record, error) {
	root, err := s.sessionDir(session)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return []Record{}, nil
	}
	if err != nil {
		return nil, err
	}
	rows := []Record{}
	for _, entry := range entries {
		if !entry.IsDir() || !namePattern.MatchString(entry.Name()) {
			continue
		}
		r, e := s.Load(session, entry.Name(), checkSource)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return nil, e
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// Remove unpublishes a candidate after its runtime is stopped. Runtime data is retained.
// The caller holds the exclusive session lock.
func (s Store) Remove(session Session, tool string) error {
	dir, err := s.toolDir(session, tool)
	if err != nil {
		return err
	}
	r, err := s.Load(session, tool, false)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if r.PendingInstall != nil {
		return errors.New("installer cleanup remains unverified; candidate and source retained")
	}
	owner := s
	if r.Manager != "" {
		owner.Manager = r.Manager
	}
	content := owner.launcher(session, tool)
	for _, path := range []string{r.Launcher, filepath.Join(r.Bin, tool)} {
		if path == "" {
			continue
		}
		if err = noSymlinkPath(path); err != nil {
			return err
		}
		if err = checkManaged(path, content); err != nil {
			return err
		}
	}
	for _, path := range []string{r.Launcher, filepath.Join(r.Bin, tool)} {
		if path != "" {
			if err = os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return os.Remove(filepath.Join(dir, "record.json"))
}

func cleanGitEnvironment(ambient []string) []string {
	out := make([]string, 0, len(ambient))
	for _, entry := range ambient {
		key, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "GIT_") {
			continue
		}
		out = append(out, entry)
	}
	return append(out, "GIT_OPTIONAL_LOCKS=0", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
}

func noSymlinkPath(path string) error {
	for current := path; current != filepath.Dir(current); current = filepath.Dir(current) {
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("candidate path contains a symlink: %s", current)
		}
	}
	return nil
}

type tailBuffer struct {
	data  []byte
	limit int
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if len(p) >= b.limit {
		b.data = bytes.Clone(p[len(p)-b.limit:])
	} else {
		b.data = append(b.data, p...)
		if len(b.data) > b.limit {
			b.data = bytes.Clone(b.data[len(b.data)-b.limit:])
		}
	}
	return n, nil
}
