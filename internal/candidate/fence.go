package candidate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// Fence replaces managed entry points without rebuilding or reauthorizing old runtimes.
// The caller holds the exclusive session lock and has verified runtime inactivity.
func (s Store) Fence(session Session, tool string) (result Record, changed bool, err error) {
	r, err := s.Load(session, tool, false)
	if err != nil {
		return r, false, err
	}
	if r.PendingInstall != nil {
		return r, false, errors.New("pending installer prevents manager fencing")
	}
	if r.FormatVersion == 2 {
		return r, false, nil
	}
	if r.Status == "damaged" || r.Status == "missing" {
		return r, false, fmt.Errorf("candidate cannot be fenced while %s: %s", r.Status, r.Problem)
	}
	if r.Launcher != filepath.Join(s.LauncherDir, "x-"+tool+"-"+strconv.Itoa(session.Number)) {
		return r, false, fmt.Errorf("candidate launcher does not belong to the selected home")
	}
	owner := s
	owner.Manager = r.Manager
	old := owner.launcher(session, tool)
	paths := []string{filepath.Join(r.Bin, tool), r.Launcher}
	for _, path := range paths {
		if err = noSymlinkPath(path); err != nil {
			return r, false, err
		}
		if err = checkManaged(path, old); err != nil {
			return r, false, err
		}
		if data, e := os.ReadFile(path); e != nil || string(data) != string(old) {
			return r, false, fmt.Errorf("candidate launcher is missing or changed: %s", path)
		}
	}
	manager, digest, err := s.snapshotManager()
	if err != nil {
		return r, false, err
	}
	s.Manager = manager
	next := s.launcher(session, tool)
	published := false
	defer func() {
		if published {
			return
		}
		for _, path := range paths {
			data, e := os.ReadFile(path)
			if e == nil && string(data) == string(next) {
				err = errors.Join(err, atomicFile(path, old, 0o755))
			}
		}
	}()
	for _, path := range paths {
		if err = noSymlinkPath(path); err != nil {
			return r, false, err
		}
		if err = checkManaged(path, old); err != nil {
			return r, false, err
		}
		if err = atomicFile(path, next, 0o755); err != nil {
			return r, false, err
		}
	}
	r.FormatVersion = 2
	r.RuntimeContract = LegacyRuntimeContract
	r.Manager, r.ManagerDigest = manager, digest
	if r.Profile != "build-only" {
		r.Status = "refresh_required"
		r.Problem = "candidate launchers fenced; legacy runtime still requires a safe refresh with xwing tool install"
	}
	dir, err := s.toolDir(session, tool)
	if err != nil {
		return r, false, err
	}
	if err = atomicJSON(filepath.Join(dir, "record.json"), r); err != nil {
		return r, false, err
	}
	published = true
	return r, true, nil
}

// ReadLock protects an existing catalog without creating state during inspection.
func (s Store) ReadLock(session Session) (func(), error) {
	root, err := s.sessionDir(session)
	if err != nil {
		return nil, err
	}
	if err = noSymlinkPath(root); err != nil {
		return nil, err
	}
	return readCatalogLock(filepath.Join(root, ".lock"))
}
