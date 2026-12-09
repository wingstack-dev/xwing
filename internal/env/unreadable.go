package env

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Unreadable is an entry a storage pass could not read or measure. The pass
// reports it, keeps going, and never counts it as reclaimable or as empty.
type Unreadable struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	// Fix makes the entry readable when the current user owns it.
	Fix string `json:"fix,omitempty"`
	err error
}

func unreadableEntry(path string, err error) Unreadable {
	entry := Unreadable{Path: path, Reason: err.Error(), err: err}
	failed := path
	if pathErr := (*fs.PathError)(nil); errors.As(err, &pathErr) {
		entry.Reason = pathErr.Err.Error()
		if pathErr.Path != "" {
			failed = pathErr.Path
		}
	}
	if !errors.Is(err, fs.ErrPermission) {
		return entry
	}
	info, statErr := os.Lstat(failed)
	if statErr != nil {
		return entry
	}
	if ownedByUser(info) {
		entry.Reason += "; you own it"
		entry.Fix = "chmod -R u+rwX '" + strings.ReplaceAll(failed, "'", `'\''`) + "'"
	} else if owner := fileOwner(info); owner != "" {
		entry.Reason += "; owned by " + owner
	}
	return entry
}

// notReadableError refuses removal of a tree with a part no pass can see.
type notReadableError struct{ entry Unreadable }

func (e notReadableError) Error() string {
	return fmt.Sprintf("cannot read %s: %s", e.entry.Path, e.entry.Reason)
}

// requireReadable walks a tree until the first entry it cannot list, since
// removing such a tree would delete what no pass has seen.
func requireReadable(path string) error {
	return filepath.WalkDir(path, func(current string, _ fs.DirEntry, err error) error {
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return notReadableError{unreadableEntry(current, err)}
		}
		return nil
	})
}

// UnreadableFrom returns the entry a removal refused because it could not be
// read in full.
func UnreadableFrom(err error) (Unreadable, bool) {
	var refused notReadableError
	if errors.As(err, &refused) {
		return refused.entry, true
	}
	return Unreadable{}, false
}

// environmentExists rechecks, just before an orphan is removed, every place an
// environment with this ID can live.
func environmentExists(id string) bool {
	for _, path := range []string{filepath.Join(sessionIDsRoot(), id), filepath.Join(legacyArchivesDir(), id), filepath.Join(SessionsRoot(), id), filepath.Join(Home(), "sessions", id)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			return true
		}
	}
	return false
}

// liveIDs names the environments a candidate tree may belong to. The identity
// index and legacy roots named by ID reserve an active ID whose manifest is
// lost, unless the index link names a root that no longer exists. Any
// unreadable manifest, or an unreadable index, hides an ID, so then no
// candidate can be proven orphaned and the index is reported.
func liveIDs(sessions []Session, unreadable []Unreadable) (map[string]bool, bool, []Unreadable) {
	live := map[string]bool{}
	for _, s := range sessions {
		live[s.ID] = true
	}
	known := true
	var problems []Unreadable
	for _, root := range []string{sessionIDsRoot(), legacyArchivesDir(), SessionsRoot(), filepath.Join(Home(), "sessions")} {
		entries, err := os.ReadDir(root)
		if err != nil && !os.IsNotExist(err) {
			known = false
			problems = append(problems, unreadableEntry(root, err))
		}
		for _, entry := range entries {
			if _, err := os.Stat(filepath.Join(root, entry.Name())); !os.IsNotExist(err) {
				live[entry.Name()] = true
			}
		}
	}
	if len(unreadable) > 0 {
		known = false
	}
	return live, known, problems
}

func manifestUnreadable(dir string, err error) Unreadable {
	if errors.Is(err, fs.ErrNotExist) {
		return Unreadable{Path: dir, Reason: "no manifest (.xwing), so what it holds is unknown", err: err}
	}
	entry := unreadableEntry(dir, err)
	entry.Reason = "manifest: " + entry.Reason
	return entry
}

// MergeUnreadable joins the entries of several passes, keeping the first
// report of each path.
func MergeUnreadable(lists ...[]Unreadable) []Unreadable {
	seen := map[string]bool{}
	var merged []Unreadable
	for _, list := range lists {
		for _, entry := range list {
			if !seen[entry.Path] {
				seen[entry.Path] = true
				merged = append(merged, entry)
			}
		}
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].Path < merged[j].Path })
	return merged
}

// storageScan is what one pass shares across the trees it measures.
type storageScan struct {
	links      hardlinks
	unreadable []Unreadable
}

func newStorageScan() *storageScan { return &storageScan{links: hardlinks{}} }

// stats measures a candidate tree. A tree with any unreadable part is
// recorded and reported as not measurable, because removing what could not be
// read would delete data nobody has seen.
func (s *storageScan) stats(path string) (treeStats, bool) {
	stats, err := measureDirectory(path)
	switch {
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, errNotStorageDirectory):
		return treeStats{}, false
	case err != nil:
		s.unreadable = append(s.unreadable, unreadableEntry(path, err))
		return treeStats{}, false
	}
	s.unreadable = append(s.unreadable, stats.unreadable...)
	return stats, len(stats.unreadable) == 0
}

// scanSessionDirs loads every environment directory under root, returning the
// ones whose manifest could not be loaded as unreadable.
func scanSessionDirs(root string, load func(dir string) (Session, error)) ([]Session, []Unreadable, error) {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var sessions []Session
	var unreadable []Unreadable
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		s, err := load(dir)
		if err == nil && s.ID == "" {
			err = errors.New("manifest names no environment id")
		}
		if err != nil {
			if _, statErr := os.Lstat(dir); !os.IsNotExist(statErr) {
				unreadable = append(unreadable, manifestUnreadable(dir, err))
			}
			continue
		}
		sessions = append(sessions, s)
	}
	return sessions, unreadable, nil
}

// firstManifestError keeps the strict listings strict: a directory without a
// manifest is not an environment, but a manifest that cannot be read is.
func firstManifestError(unreadable []Unreadable) error {
	for _, entry := range unreadable {
		if !errors.Is(entry.err, fs.ErrNotExist) {
			return entry.err
		}
	}
	return nil
}

// ScanEnvironments lists active and archived environments for a storage pass
// without migrating anything. An environment whose manifest is missing,
// unreadable or malformed is returned as unreadable rather than failing the
// pass, so it is reported and kept.
func ScanEnvironments() (active, archived []Session, unreadable []Unreadable, err error) {
	return scanEnvRoots()
}
