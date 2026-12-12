package env

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ReclaimJunk is generated scratch that maintenance removes without asking.
const ReclaimJunk = "junk"

// JunkItems reports listed junk in active environments whose newest file is
// older than quiet, so a lint or test run still writing to it keeps it.
func JunkItems(now time.Time, quiet time.Duration) ([]Reclaimable, error) {
	sessions, err := ListSessions("")
	if err != nil {
		return nil, err
	}
	before := now.Add(-quiet)
	var items []Reclaimable
	for _, s := range sessions {
		for _, repo := range sessionWorktrees(s) {
			if info, err := os.Stat(repo.Path); err != nil || !info.IsDir() {
				continue
			}
			for _, path := range removableOutputDirs(repo, ignoredDirs(repo.Path, scratchDirs, nil, nil)) {
				if stats, ok := directoryStats(path); ok && !stats.newest.After(before) {
					items = append(items, Reclaimable{
						SessionID: s.ID, Number: s.Number, Name: s.Name, Repo: repo.Name,
						Kind: ReclaimJunk, Path: path, Bytes: stats.bytes + hardlinks{}.claim(stats.linked),
						Modified: stats.newest.UTC().Format(time.RFC3339), repo: repo,
					})
				}
			}
		}
	}
	return items, nil
}

// RemoveJunk removes a junk item unless something wrote to it after before,
// rechecked here because a build can resume between discovery and removal.
func RemoveJunk(item Reclaimable, before time.Time) (bool, error) {
	if stats, ok := directoryStats(item.Path); !ok || stats.newest.After(before) {
		return false, nil
	}
	return true, Reclaim(item)
}

// CacheTrim reports one pass over a Go build cache.
type CacheTrim struct {
	Dir     string `json:"dir"`
	Before  int64  `json:"before_bytes"`
	After   int64  `json:"after_bytes"`
	Files   int    `json:"files"`
	Removed int    `json:"removed"`
}

// StorageTrim reports a storage budget pass, with projected results for a dry
// run. Measured is false when Unreadable lists entries Before could not count,
// which makes Before a lower bound.
type StorageTrim struct {
	Dirs        []string     `json:"dirs"`
	Before      int64        `json:"before_bytes"`
	After       int64        `json:"after_bytes"`
	Items       int          `json:"items"`
	Removed     int          `json:"removed"`
	Archived    int          `json:"archived,omitempty"`
	ArchivedIDs []string     `json:"archived_ids,omitempty"`
	Deleted     int          `json:"deleted,omitempty"`
	Measured    bool         `json:"measured"`
	Unreadable  []Unreadable `json:"-"`
}

// TrimStorage measures envs, candidates and command scratch, starting reclaim above
// limit and removing items largest first until storage reaches target or no
// eligible items remain. It selects output and scratch from active and archived
// environments, however recently used, plus orphaned candidates. Storage
// modified within protect is kept: activity tracking does not see file writes,
// so this window is what keeps a running build's output out of the trim.
// Completed command scratch is reclaimed regardless of budget or age. Storage
// that could not be read in full counts what was read and is listed in
// Unreadable; a total that reaches limit that way still triggers reclaim, and
// one below limit leaves the limit state unknown, so only scratch is touched.
// dryRun reports projected removals without changing files.
func TrimStorage(now time.Time, limit, target int64, protect time.Duration, dryRun bool) (StorageTrim, error) {
	trim := StorageTrim{}
	for _, child := range []string{"envs", "candidates", "scratch"} {
		trim.Dirs = append(trim.Dirs, filepath.Join(Home(), child))
	}
	links := hardlinks{}
	for _, dir := range trim.Dirs {
		bytes, unreadable, err := measureStorageBudget(dir, links)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			trim.Unreadable = append(trim.Unreadable, unreadableEntry(dir, err))
			continue
		}
		trim.Unreadable = append(trim.Unreadable, unreadable...)
		trim.Before += bytes
		trim.After = trim.Before
	}
	trim.Measured = len(trim.Unreadable) == 0
	var report ReclaimReport
	if trim.Before <= limit {
		scan := newStorageScan()
		report.Items = commandScratchItems(scan)
		report.Unreadable = scan.unreadable
	} else {
		var err error
		if report, err = ReclaimableItems(ReclaimOptions{Now: now, OlderThan: protect}); err != nil {
			return trim, err
		}
	}
	trim.Unreadable = MergeUnreadable(trim.Unreadable, report.Unreadable)
	var items []Reclaimable
	for _, item := range report.Items {
		for _, dir := range trim.Dirs {
			if pathInside(item.Path, dir) {
				items = append(items, item)
				break
			}
		}
	}
	trim.Items = len(items)
	var projectedStage1Bytes int64
	for _, item := range items {
		projectedStage1Bytes += item.Bytes
	}
	var preStage1Newest map[string]time.Time
	if trim.Before > limit && trim.Before-projectedStage1Bytes > target {
		preStage1Newest = snapshotActiveEnvironmentMtimes()
	}
	stage1Removed := map[string]int64{}
	var failures []error
	for _, item := range items {
		if trim.After <= target && item.Kind != ReclaimCommandScratch {
			continue
		}
		if !dryRun {
			if err := Reclaim(item); err != nil {
				if entry, ok := UnreadableFrom(err); ok {
					trim.Unreadable = MergeUnreadable(trim.Unreadable, []Unreadable{entry})
				} else {
					failures = append(failures, err)
				}
				continue
			}
		}
		// safety: a linked inode leaves the budget only after its last counted path goes.
		freed := item.stats.bytes + links.release(item.stats.linked)
		trim.After -= freed
		stage1Removed[item.Path] = freed
		trim.Removed++
	}
	if trim.Before > limit && trim.After > target {
		failures = append(failures, trimStorageByArchiving(now, target, protect, dryRun, &trim, stage1Removed, preStage1Newest)...)
	}
	return trim, errors.Join(failures...)
}

type archiveTrimCandidate struct {
	session  Session
	root     string
	activity time.Time
	estFreed int64
}

func snapshotActiveEnvironmentMtimes() map[string]time.Time {
	active, _, err := scanActiveSessions()
	if err != nil {
		return nil
	}
	newest := make(map[string]time.Time, len(active))
	for _, s := range active {
		if t, ok := environmentNewestMtime(s, SessionStoragePath(s)); ok {
			newest[s.ID] = t
		}
	}
	return newest
}

func environmentNewestMtime(s Session, root string) (time.Time, bool) {
	stats, ok := directoryStats(root)
	if !ok {
		return time.Time{}, false
	}
	newest := stats.newest
	for _, repo := range sessionWorktrees(s) {
		if pathInside(repo.Path, root) {
			continue
		}
		repoStats, repoOK := directoryStats(repo.Path)
		if !repoOK {
			return time.Time{}, false
		}
		if repoStats.newest.After(newest) {
			newest = repoStats.newest
		}
	}
	return newest, true
}

func trimStorageByArchiving(now time.Time, target int64, protect time.Duration, dryRun bool, trim *StorageTrim, stage1Removed map[string]int64, preStage1Newest map[string]time.Time) []error {
	active, envUnreadable, err := scanActiveSessions()
	if err != nil {
		return []error{err}
	}
	trim.Unreadable = MergeUnreadable(trim.Unreadable, envUnreadable)
	before := now.Add(-protect)
	var candidates []archiveTrimCandidate
	for _, s := range active {
		worktrees := sessionWorktrees(s)
		if len(worktrees) == 0 {
			continue
		}
		if _, held := holdBlockers(s.ID); len(held) > 0 {
			continue
		}
		activity := LastActivity(s)
		if activity.After(before) {
			continue
		}
		root := SessionStoragePath(s)
		newest, ok := preStage1Newest[s.ID]
		if !ok {
			newest, ok = environmentNewestMtime(s, root)
		}
		if !ok || newest.After(before) {
			continue
		}
		if !readOnlyCandidateIdle(s) {
			continue
		}
		extra, extraErr := archiveExtraEntries(s, root)
		if extraErr != nil {
			continue
		}
		reserved := false
		for _, name := range extra {
			if reservesSnapshotsName(name) {
				reserved = true
				break
			}
		}
		if reserved {
			continue
		}
		var estFreed int64
		snapshottable := false
		archivable := true
		for _, repo := range worktrees {
			if reservesSnapshotsName(filepath.Base(filepath.Clean(repo.Path))) {
				reserved = true
				break
			}
			if checkWorktreeArchivable(repo) != nil {
				archivable = false
				break
			}
			if _, ok := canSnapshotWorktree(repo); ok {
				snapshottable = true
				if repoStats, repoOK := directoryStats(repo.Path); repoOK {
					repoBytes := repoStats.bytes + hardlinks{}.claim(repoStats.linked)
					for removedPath, removedBytes := range stage1Removed {
						if removedPath == repo.Path || pathInside(removedPath, repo.Path) {
							repoBytes -= removedBytes
						}
					}
					if repoBytes > 0 {
						estFreed += repoBytes
					}
				}
			}
		}
		if reserved || !archivable || !snapshottable {
			continue
		}
		candidates = append(candidates, archiveTrimCandidate{session: s, root: root, activity: activity, estFreed: estFreed})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].activity.Equal(candidates[j].activity) {
			return candidates[i].activity.Before(candidates[j].activity)
		}
		return candidates[i].session.ID < candidates[j].session.ID
	})
	var failures []error
	for _, cand := range candidates {
		if trim.After <= target {
			break
		}
		if dryRun {
			trim.After -= cand.estFreed
			if trim.After < 0 {
				trim.After = 0
			}
			trim.Archived++
			trim.ArchivedIDs = append(trim.ArchivedIDs, cand.session.ID)
			continue
		}
		beforeEnv, _, _ := measureClaimedStorage(cand.root, hardlinks{})
		r, lockErr := BeginRetirement(cand.session.ID)
		if lockErr != nil {
			continue
		}
		if r.Session.Status == "archived" || LastActivity(r.Session).After(before) || !readOnlyCandidateIdle(r.Session) {
			r.Release()
			continue
		}
		touchedByStage1 := false
		for removedPath := range stage1Removed {
			if pathInside(removedPath, cand.root) {
				touchedByStage1 = true
				break
			}
		}
		if !touchedByStage1 {
			if newest, ok := environmentNewestMtime(r.Session, cand.root); !ok || newest.After(before) {
				r.Release()
				continue
			}
		}
		_, archiveErr := r.Archive()
		r.Release()
		if archiveErr != nil {
			failures = append(failures, archiveErr)
			continue
		}
		afterEnv, _, _ := measureClaimedStorage(cand.root, hardlinks{})
		if freed := beforeEnv - afterEnv; freed > 0 {
			trim.After -= freed
			if trim.After < 0 {
				trim.After = 0
			}
		}
		trim.Archived++
		trim.ArchivedIDs = append(trim.ArchivedIDs, cand.session.ID)
	}
	return failures
}

type cacheFile struct {
	path     string
	size     int64
	modified time.Time
	dir      bool
}

// TrimGoCache removes the least recently used entries of a Go build cache until
// it holds target bytes, but only once it holds more than limit. Go refreshes an
// entry's mtime at most hourly when a build uses it, so mtime order is use order
// and an entry modified after keepAfter may belong to a running build; those
// are never removed, even if the cache stays above target. Only entries inside
// the two-hex-digit shard directories are touched, including the directories Go
// keeps cached executables in.
func TrimGoCache(dir string, limit, target int64, keepAfter time.Time, dryRun bool) (CacheTrim, error) {
	trim := CacheTrim{Dir: dir}
	subdirs, err := os.ReadDir(dir)
	if err != nil {
		return trim, err
	}
	var files []cacheFile
	for _, sub := range subdirs {
		if !sub.IsDir() || !isCacheShard(sub.Name()) {
			continue
		}
		entries, err := os.ReadDir(filepath.Join(dir, sub.Name()))
		if err != nil {
			continue
		}
		for _, entry := range entries {
			path := filepath.Join(dir, sub.Name(), entry.Name())
			f := cacheFile{path: path, dir: entry.IsDir()}
			if f.dir {
				stats, ok := directoryStats(path)
				if !ok {
					continue
				}
				f.size, f.modified = stats.bytes+hardlinks{}.claim(stats.linked), stats.newest
			} else {
				info, err := entry.Info()
				if err != nil || !info.Mode().IsRegular() {
					continue
				}
				f.size, _, _ = fileUsage(info)
				f.modified = info.ModTime()
			}
			files = append(files, f)
			trim.Before += f.size
		}
	}
	trim.Files, trim.After = len(files), trim.Before
	if trim.Before <= limit {
		return trim, nil
	}
	sort.Slice(files, func(i, j int) bool { return files[i].modified.Before(files[j].modified) })
	for _, f := range files {
		if trim.After <= target || f.modified.After(keepAfter) {
			break
		}
		if !dryRun {
			remove := os.Remove
			if f.dir {
				remove = os.RemoveAll
			}
			if err := remove(f.path); err != nil && !os.IsNotExist(err) {
				continue
			}
		}
		trim.After -= f.size
		trim.Removed++
	}
	return trim, nil
}

func isCacheShard(name string) bool {
	return len(name) == 2 && strings.Trim(name, "0123456789abcdef") == ""
}

// IdleEnvironment is an environment, active or archived, untouched for longer
// than the maintenance window, with the disk it and its candidates hold.
// Unreadable counts the entries in it that could not be measured, which make
// Bytes a lower bound.
type IdleEnvironment struct {
	SessionID  string `json:"session_id"`
	Number     int    `json:"number,omitempty"`
	Name       string `json:"name,omitempty"`
	Path       string `json:"path"`
	Archived   bool   `json:"archived"`
	IdleDays   int    `json:"idle_days"`
	Bytes      int64  `json:"bytes"`
	Unreadable int    `json:"unreadable,omitempty"`
	Reclaim    string `json:"reclaim"`
}

// IdleEnvironments lists environments idle for at least idle, largest first,
// and the environments and entries it could not read. It only measures: an
// environment may hold unpushed work, so deleting one stays a confirmed,
// per-environment decision.
func IdleEnvironments(now time.Time, idle time.Duration) ([]IdleEnvironment, []Unreadable, error) {
	active, archived, unreadable, err := ScanEnvironments()
	if err != nil {
		return nil, nil, err
	}
	var out []IdleEnvironment
	add := func(s Session, path string, isArchived bool) {
		since := now.Sub(LastActivity(s))
		if since < idle {
			return
		}
		links := hardlinks{}
		var total int64
		missed := len(unreadable)
		for _, tree := range []string{path, filepath.Join(Home(), "candidates", s.ID)} {
			bytes, treeUnreadable, err := measureClaimedStorage(tree, links)
			switch {
			case os.IsNotExist(err) || errors.Is(err, errNotStorageDirectory):
			case err != nil:
				unreadable = append(unreadable, unreadableEntry(tree, err))
			default:
				unreadable = append(unreadable, treeUnreadable...)
				total += bytes
			}
		}
		out = append(out, IdleEnvironment{
			SessionID: s.ID, Number: s.Number, Name: s.Name, Path: path, Archived: isArchived,
			IdleDays: int(since.Hours() / 24), Bytes: total, Unreadable: len(unreadable) - missed,
			Reclaim: "xwing env delete --session " + s.ID + " --dry-run",
		})
	}
	for _, s := range active {
		path := s.Path
		if path == "" {
			path = SessionPath(s.ID)
		}
		add(s, path, false)
	}
	for _, s := range archived {
		add(s, sessionStorageRoot(s), true)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Bytes > out[j].Bytes })
	return out, unreadable, nil
}

// Container is a Docker container an agent left behind.
type Container struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	State   string `json:"state"`
	Created string `json:"created"`
	Running bool   `json:"running"`
}

// LeftoverContainers lists containers whose name starts with one of prefixes,
// created more than minAge ago and, when stopped, stopped for at least minAge.
// A missing CLI or stopped daemon reports nothing rather than failing
// maintenance.
func LeftoverContainers(ctx context.Context, now time.Time, minAge time.Duration, prefixes []string) ([]Container, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "ps", "-a", "--no-trunc",
		"--format", "{{.ID}}\t{{.Names}}\t{{.State}}\t{{.CreatedAt}}").Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			err = errors.New(strings.SplitN(strings.TrimSpace(string(exit.Stderr)), "\n", 2)[0])
		}
		return nil, fmt.Errorf("docker unavailable: %w", err)
	}
	var found []Container
	for _, c := range parseContainers(out, now, minAge, prefixes) {
		// safety: a container created long ago may have stopped moments ago, and
		// only one stopped for minAge is left over.
		if !c.Running {
			stopped, err := exec.CommandContext(ctx, "docker", "inspect", "-f", "{{.State.FinishedAt}}", c.ID).Output()
			if err != nil {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(string(stopped)))
			if err != nil || now.Sub(at) < minAge {
				continue
			}
		}
		found = append(found, c)
	}
	return found, nil
}

func parseContainers(out []byte, now time.Time, minAge time.Duration, prefixes []string) []Container {
	var found []Container
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		fields := strings.SplitN(scanner.Text(), "\t", 4)
		if len(fields) != 4 || !hasAnyPrefix(fields[1], prefixes) {
			continue
		}
		// hack: Docker appends a zone name the numeric offset already carries.
		parts := strings.Fields(fields[3])
		if len(parts) < 3 {
			continue
		}
		created, err := time.Parse("2006-01-02 15:04:05 -0700", strings.Join(parts[:3], " "))
		if err != nil || now.Sub(created) < minAge {
			continue
		}
		found = append(found, Container{ID: fields[0], Name: fields[1], State: fields[2], Created: created.UTC().Format(time.RFC3339), Running: fields[2] == "running"})
	}
	return found
}

func hasAnyPrefix(name string, prefixes []string) bool {
	for _, p := range prefixes {
		if p != "" && strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// RemoveContainer removes a stopped container; a running one is left for its
// owner.
func RemoveContainer(ctx context.Context, c Container) error {
	if c.Running {
		return fmt.Errorf("%s is running", c.Name)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "docker", "rm", "--volumes", c.ID).CombinedOutput(); err != nil {
		return fmt.Errorf("docker rm %s: %w: %s", c.Name, err, strings.TrimSpace(string(out)))
	}
	return nil
}
