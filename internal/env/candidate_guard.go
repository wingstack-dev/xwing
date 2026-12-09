package env

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/candidate"
)

// readOnlyCandidateIdle reports whether s has no active managed runs, no
// installed candidate tools, and no active candidate lock, without creating
// directories or lockfiles on disk.
func readOnlyCandidateIdle(s Session) bool {
	runs, err := (apprun.Store{Root: ApplicationRunsRoot()}).List(s.ID)
	if err != nil {
		return false
	}
	for _, run := range runs {
		if run.Active() {
			return false
		}
	}
	if s.Number < 1 {
		return true
	}
	store := candidate.Store{Root: filepath.Join(Home(), "candidates")}
	session := candidate.Session{ID: s.ID, Number: s.Number, Root: sessionStorageRoot(s)}
	records, err := store.List(session, false)
	if err != nil || len(records) > 0 {
		return false
	}
	lockPath := filepath.Join(store.Root, s.ID, ".lock")
	fd, err := unix.Open(lockPath, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return os.IsNotExist(err)
	}
	f := os.NewFile(uintptr(fd), lockPath)
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return false
	}
	_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
	return true
}

// safety: the lock covers the check and source removal, including a first build
// that has not published a candidate record yet.
func guardCandidateLifecycle(s Session) (func(), error) {
	if s.Number < 1 {
		return func() {}, nil
	}
	store := candidate.Store{Root: filepath.Join(Home(), "candidates")}
	session := candidate.Session{ID: s.ID, Number: s.Number, Root: sessionStorageRoot(s)}
	release, err := store.Lock(session, true)
	if err != nil {
		return nil, fmt.Errorf("active commands or candidate tools prevent changing environment %d: %w; inspect managed runs with xwing app list and stop them before cleanup", s.Number, err)
	}
	runs, err := (apprun.Store{Root: ApplicationRunsRoot()}).List(s.ID)
	if err != nil {
		release()
		return nil, fmt.Errorf("inspect managed runs before changing environment: %w", err)
	}
	for _, run := range runs {
		if run.Active() {
			release()
			return nil, fmt.Errorf("managed run %s is %s; inspect it with xwing app show --session %d --run %s before cleanup", run.Name, run.Status, s.Number, run.ID)
		}
	}
	records, err := store.List(session, false)
	if err != nil {
		release()
		return nil, err
	}
	if len(records) > 0 {
		release()
		return nil, fmt.Errorf("environment %d has candidate tools; inspect with xwing tool list --session %d and remove them with xwing tool remove before changing its sources", s.Number, s.Number)
	}
	return release, nil
}

func guardCandidateWorktree(path string) (func(), error) {
	sessions, err := ListSessions("")
	if err != nil {
		return nil, fmt.Errorf("cannot determine candidate ownership for %s: %w", path, err)
	}
	for _, s := range sessions {
		for _, repo := range s.Repositories {
			if samePath(repo.Path, path) {
				return guardCandidateLifecycle(s)
			}
		}
		if pathInside(path, SessionPath(s.ID)) {
			return guardCandidateLifecycle(s)
		}
	}
	return func() {}, nil
}
