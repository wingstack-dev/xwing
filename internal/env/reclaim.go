package env

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// Kinds of storage a reclaim pass recovers.
const (
	ReclaimBuildOutput = "build-output"
	// ReclaimScratch marks exchange entries outside the durable handoff directories.
	ReclaimScratch      = "scratch"
	ReclaimDependencies = "dependencies"
	ReclaimOrphanTool   = "orphan-candidate"
)

// reclaimScanDepth bounds how far below a worktree root the scan looks, so a
// large checkout stays cheap to assess.
const reclaimScanDepth = 3

// DefaultReclaimIdle is the environment inactivity window for a manual reclaim.
const DefaultReclaimIdle = 7 * 24 * time.Hour

// scratchDirs and outputDirs are the ignored directory names Xwing may lose.
// Maintenance removes scratch on its own; output waits for reclaim or deletion.
// Git must ignore the directory either way, so a tracked directory sharing a
// name is never a candidate.
var scratchDirs = map[string]bool{
	".claude-scratch": true,
	".golangci-cache": true,
	".lint-cache":     true,
	".lintcache":      true,
	".tmp":            true,
}

var outputDirs = map[string]bool{
	".build-state": true,
	".next":        true,
	".terraform":   true,
	"build":        true,
	"coverage":     true,
	"dist":         true,
	"next-out":     true,
	"out":          true,
	"target":       true,
}

// disposableName classifies one path from Git's ignored listing, where a
// trailing slash marks a directory.
func disposableName(path string) bool {
	if strings.HasSuffix(path, "/") {
		name := filepath.Base(strings.TrimSuffix(path, "/"))
		if scratchDirs[name] || outputDirs[name] {
			return true
		}
	} else {
		name := filepath.Base(path)
		if name == ".terraform.lock.hcl" || name == "next-env.d.ts" || name == ".resolved.mod" || strings.HasSuffix(name, ".tsbuildinfo") {
			return true
		}
	}
	// safety: a repository that ignores an output directory's contents rather than
	// the directory lists each entry, so an entry inherits its ancestor's verdict.
	for dir := filepath.Dir(strings.TrimSuffix(path, "/")); dir != "." && dir != "/"; dir = filepath.Dir(dir) {
		if outputDirs[filepath.Base(dir)] {
			return true
		}
	}
	return false
}

// Reclaimable is rebuildable output or scratch that a reclaim pass may remove.
type Reclaimable struct {
	SessionID string `json:"session_id"`
	Number    int    `json:"number,omitempty"`
	Name      string `json:"name,omitempty"`
	Repo      string `json:"repo,omitempty"`
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Bytes     int64  `json:"bytes"`
	IdleDays  int    `json:"idle_days"`
	// Modified is the newest modification time anywhere in the item, so a
	// caller can keep storage a build touched recently.
	Modified string `json:"modified,omitempty"`
	stats    treeStats
	// repo is the worktree a dependencies, build output or junk item belongs
	// to, which removal rechecks it against.
	repo RepositoryState
}

// ReclaimOptions selects which environments a pass considers.
type ReclaimOptions struct {
	Now  time.Time
	Idle time.Duration
	// Dependencies includes installs a declared lockfile can rebuild.
	Dependencies bool
	// OlderThan keeps storage whose newest file is younger than this, which is
	// what separates an artifact a build still depends on from a stale one.
	OlderThan time.Duration
}

// ReclaimReport is what a pass found, newest environments last. Skipped lists
// the dependency trees a dependency pass found but cannot prove rebuildable,
// and Unreadable the entries it could not read and so left alone.
type ReclaimReport struct {
	Scanned    int
	Items      []Reclaimable
	Bytes      int64
	Skipped    []SkippedInstall
	Unreadable []Unreadable
}

// ReclaimableItems reports rebuildable output and scratch. It reads and
// measures; nothing is removed until the caller passes an item to Reclaim.
func ReclaimableItems(opts ReclaimOptions) (ReclaimReport, error) {
	sessions, archived, unreadable, err := ScanEnvironments()
	if err != nil {
		return ReclaimReport{}, err
	}
	sessions = append(sessions, archived...)
	report := ReclaimReport{Scanned: len(sessions)}
	scan := newStorageScan()
	scan.unreadable = unreadable
	before := opts.Now.Add(-opts.OlderThan)
	live, ownersKnown, indexProblems := liveIDs(sessions, unreadable)
	scan.unreadable = append(scan.unreadable, indexProblems...)
	for _, s := range sessions {
		idle := opts.Now.Sub(LastActivity(s))
		if idle < opts.Idle {
			continue
		}
		days := int(idle.Hours() / 24)
		for _, repo := range sessionWorktrees(s) {
			items, skipped := repoReclaimables(s, repo, days, opts.Dependencies, before, scan)
			report.Items = append(report.Items, items...)
			report.Skipped = append(report.Skipped, skipped...)
		}
		report.Items = append(report.Items, exchangeReclaimables(s, days, before, scan)...)
	}
	if ownersKnown {
		report.Items = append(report.Items, orphanCandidates(live, before, scan)...)
	}
	report.Items = append(report.Items, commandScratchItems(scan)...)
	report.Unreadable = MergeUnreadable(scan.unreadable)
	for _, item := range report.Items {
		report.Bytes += item.Bytes
	}
	sort.Slice(report.Items, func(i, j int) bool {
		if report.Items[i].Bytes != report.Items[j].Bytes {
			return report.Items[i].Bytes > report.Items[j].Bytes
		}
		return report.Items[i].Path < report.Items[j].Path
	})
	return report, nil
}

// Only the handoff-owned names hold durable data; other exchange entries are scratch.
func exchangeReclaimables(s Session, idleDays int, before time.Time, scan *storageScan) []Reclaimable {
	root := filepath.Join(sessionStorageRoot(s), ".exchange")
	entries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			scan.unreadable = append(scan.unreadable, unreadableEntry(root, err))
		}
		return nil
	}
	var items []Reclaimable
	for _, entry := range entries {
		if slices.Contains(SessionExchangeDirectories(), entry.Name()) {
			continue
		}
		path := filepath.Join(root, entry.Name())
		var stats treeStats
		if entry.IsDir() {
			var ok bool
			if stats, ok = scan.stats(path); !ok {
				continue
			}
		} else {
			info, err := entry.Info()
			if err != nil {
				continue
			}
			stats.newest = info.ModTime()
			stats.addFile(info)
		}
		if !stats.newest.After(before) {
			items = append(items, Reclaimable{
				SessionID: s.ID, Number: s.Number, Name: s.Name,
				Kind: ReclaimScratch, Path: path, Bytes: stats.bytes + scan.links.claim(stats.linked), IdleDays: idleDays,
				Modified: stats.newest.UTC().Format(time.RFC3339), stats: stats,
			})
		}
	}
	return items
}

// repoReclaimables reports one worktree's rebuildable storage. A dependency
// install counts only while the lockfile a declared dependency or the
// repository's install command rebuilds it from remains; other installs are
// returned as skipped. Install paths are never matched as build output. An
// install inside reported build output is left to that item, so no file is
// measured twice.
func repoReclaimables(s Session, repo RepositoryState, idleDays int, withDeps bool, before time.Time, scan *storageScan) ([]Reclaimable, []SkippedInstall) {
	root := repo.Path
	if info, err := os.Stat(root); err != nil || !info.IsDir() {
		return nil, nil
	}
	var items []Reclaimable
	declared := map[string]bool{}
	for _, dep := range repo.Dependencies {
		declared[filepath.Join(root, dep.Path, "node_modules")] = true
	}
	names := maps.Clone(outputDirs)
	maps.Copy(names, scratchDirs)
	for _, path := range removableOutputDirs(repo, ignoredDirs(root, names, declared, scan)) {
		if stats, ok := scan.stats(path); ok && !stats.newest.After(before) {
			items = append(items, Reclaimable{
				SessionID: s.ID, Number: s.Number, Name: s.Name, Repo: repo.Name,
				Kind: ReclaimBuildOutput, Path: path, Bytes: stats.bytes + scan.links.claim(stats.linked), IdleDays: idleDays,
				Modified: stats.newest.UTC().Format(time.RFC3339), stats: stats, repo: repo,
			})
		}
	}
	if !withDeps {
		return items, nil
	}
	installs, skippedPaths := rebuildableInstalls(repo)
	for _, modules := range installs {
		if insideAny(modules, items) {
			continue
		}
		if stats, ok := scan.stats(modules); ok && !stats.newest.After(before) {
			items = append(items, Reclaimable{
				SessionID: s.ID, Number: s.Number, Name: s.Name, Repo: repo.Name,
				Kind: ReclaimDependencies, Path: modules, Bytes: stats.bytes + scan.links.claim(stats.linked), IdleDays: idleDays,
				Modified: stats.newest.UTC().Format(time.RFC3339), stats: stats, repo: repo,
			})
		}
	}
	var skipped []SkippedInstall
	for path, reason := range skippedPaths {
		if !insideAny(path, items) {
			skipped = append(skipped, SkippedInstall{SessionID: s.ID, Number: s.Number, Name: s.Name, Repo: repo.Name, Path: path, Reason: reason})
		}
	}
	sort.Slice(skipped, func(i, j int) bool { return skipped[i].Path < skipped[j].Path })
	return items, skipped
}

// ignoredDirs skips matched trees so nested output is never counted twice. A
// directory it cannot list is recorded on scan when one is given.
func ignoredDirs(root string, names, skip map[string]bool, scan *storageScan) []string {
	var found []string
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if scan != nil && !os.IsNotExist(err) {
				scan.unreadable = append(scan.unreadable, unreadableEntry(dir, err))
			}
			return
		}
		for _, entry := range entries {
			if !entry.IsDir() || entry.Name() == ".git" || entry.Name() == "node_modules" {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			// safety: another repository's files are its own work, whatever the
			// outer repository ignores.
			if skip[path] || repositoryAt(path) {
				continue
			}
			if names[entry.Name()] && gitIgnores(root, path) {
				found = append(found, path)
				continue
			}
			if depth < reclaimScanDepth {
				walk(path, depth+1)
			}
		}
	}
	walk(root, 0)
	return found
}

// removableOutputDirs keeps the ignored output directories that hold no
// tracked file under any letter case and no repository. A worktree whose
// tracked files cannot be read keeps them all.
func removableOutputDirs(repo RepositoryState, dirs []string) []string {
	if len(dirs) == 0 {
		return nil
	}
	tracked, err := trackedFiles(repo)
	if err != nil {
		return nil
	}
	var removable []string
	for _, dir := range dirs {
		if outputDirectoryKeptWith(repo.Path, dir, tracked, true) == nil {
			removable = append(removable, dir)
		}
	}
	return removable
}

// outputDirectoryKept reports, from the worktree as it is now, why removing
// the ignored output directory dir could lose work.
func outputDirectoryKept(repo RepositoryState, dir string) error {
	tracked, err := trackedFiles(repo)
	if err != nil {
		return err
	}
	return outputDirectoryKeptWith(repo.Path, dir, tracked, gitIgnores(repo.Path, dir))
}

func outputDirectoryKeptWith(root, dir string, tracked map[string]bool, ignored bool) error {
	relative, err := filepath.Rel(root, dir)
	switch {
	case err != nil || !filepath.IsLocal(relative):
		return fmt.Errorf("it lies outside its worktree")
	case !ignored:
		return fmt.Errorf("Git no longer ignores it")
	case holdsTrackedFile(filepath.ToSlash(relative), tracked):
		return fmt.Errorf("it holds tracked files")
	case holdsNestedRepo(dir):
		return fmt.Errorf("it holds a repository")
	case repositoryBetween(root, dir):
		return fmt.Errorf("it lies inside another repository")
	}
	return nil
}

// holdsTrackedFile reports whether Git tracks relative or anything under it,
// under any letter case.
func holdsTrackedFile(relative string, tracked map[string]bool) bool {
	prefix := strings.ToLower(relative)
	for file := range tracked {
		if lower := strings.ToLower(file); lower == prefix || strings.HasPrefix(lower, prefix+"/") {
			return true
		}
	}
	return false
}

func insideAny(path string, items []Reclaimable) bool {
	for _, item := range items {
		if pathInside(path, item.Path) {
			return true
		}
	}
	return false
}

// orphanCandidates reports candidate trees whose environment is gone, which no
// command can resolve a launcher from any more.
func orphanCandidates(live map[string]bool, before time.Time, scan *storageScan) []Reclaimable {
	root := filepath.Join(Home(), "candidates")
	entries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			scan.unreadable = append(scan.unreadable, unreadableEntry(root, err))
		}
		return nil
	}
	var items []Reclaimable
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || live[entry.Name()] {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if stats, ok := scan.stats(path); ok && !stats.newest.After(before) {
			items = append(items, Reclaimable{
				SessionID: entry.Name(), Kind: ReclaimOrphanTool, Path: path, Bytes: stats.bytes + scan.links.claim(stats.linked),
				Modified: stats.newest.UTC().Format(time.RFC3339), stats: stats,
			})
		}
	}
	return items
}

// gitIgnores reports whether the repository ignores path, which is what proves a
// directory holds generated rather than authored content. A check Git cannot
// answer reports false, so a caller asking it to permit removal keeps the path.
func gitIgnores(repo, path string) bool {
	ignored, err := gitIgnoreCheck(repo, path)
	return err == nil && ignored
}

// gitIgnoreCheck asks Git whether it ignores path. Exit status 1 means it does
// not; any other failure is an error, never an answer.
func gitIgnoreCheck(repo, path string) (bool, error) {
	command := gitenv.CommandContext(gitContext(), repo, "check-ignore", "-q", "--", path)
	command.WaitDelay = gitWaitDelay
	err := command.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit) && exit.ExitCode() == 1:
		return false, nil
	default:
		return false, fmt.Errorf("check whether Git ignores %s: %w", path, err)
	}
}

// treeStats is what one walk measured: bytes held only by this tree, files
// with further links elsewhere, the newest modification time, and the entries
// it could not read, which make bytes and newest a lower bound.
type treeStats struct {
	bytes      int64
	linked     []linkedFile
	newest     time.Time
	unreadable []Unreadable
}

func (t *treeStats) addFile(info os.FileInfo) {
	if !info.Mode().IsRegular() {
		return
	}
	bytes, key, links := fileUsage(info)
	if links > 1 {
		t.linked = append(t.linked, linkedFile{key: key, size: bytes, links: links})
		return
	}
	t.bytes += bytes
}

type inodeKey struct{ dev, ino uint64 }

type linkedFile struct {
	key   inodeKey
	size  int64
	links uint64
}

// hardlinks counts the links a pass has seen per inode. Removing a linked
// file frees its bytes only once the last link goes, and a pnpm install links
// nearly every file from a store the pass never removes.
type hardlinks map[inodeKey]uint64

// claim returns the bytes of the files whose every link now lies in reported
// storage, crediting each inode to the item that holds its last link.
func (h hardlinks) claim(files []linkedFile) int64 {
	var total int64
	for _, f := range files {
		h[f.key]++
		if h[f.key] == f.links {
			total += f.size
		}
	}
	return total
}

// The budget counts each inode once, even when links remain outside its roots.
func (h hardlinks) measure(files []linkedFile) int64 {
	var total int64
	for _, f := range files {
		if h[f.key] == 0 {
			total += f.size
		}
		h[f.key]++
	}
	return total
}

// Retained links inside the measured roots still consume the budget.
func (h hardlinks) release(files []linkedFile) int64 {
	var total int64
	for _, f := range files {
		if h[f.key] > 0 {
			h[f.key]--
			if h[f.key] == 0 {
				total += f.size
			}
		}
	}
	return total
}

// directoryStats measures a tree and reports the newest modification time in it,
// which is what tells a stale artifact from one a recent build produced. Files
// in a pnpm virtual store that shares its store's device count toward that time
// but not toward the bytes, an estimate that undercounts a same-device store
// pnpm copied into. A tree with any unreadable part is not measured.
func directoryStats(path string) (treeStats, bool) {
	stats, err := measureDirectory(path)
	return stats, err == nil && len(stats.unreadable) == 0
}

var errNotStorageDirectory = errors.New("not a storage directory")

// measureDirectory walks a whole tree, recording each part it cannot read and
// skipping entries that vanish during the walk. It fails only when the root
// itself is missing or not a directory.
func measureDirectory(path string) (treeStats, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return treeStats{}, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return treeStats{}, fmt.Errorf("%w: %s", errNotStorageDirectory, path)
	}
	stats := treeStats{newest: info.ModTime()}
	shared := map[string]bool{}
	sharedRoot := ""
	err = filepath.WalkDir(path, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				stats.unreadable = append(stats.unreadable, unreadableEntry(current, err))
			}
			return nil
		}
		if sharedRoot != "" && !strings.HasPrefix(current, sharedRoot+string(filepath.Separator)) {
			sharedRoot = ""
		}
		stat, statErr := entry.Info()
		if errors.Is(statErr, fs.ErrNotExist) {
			return nil
		}
		if statErr != nil {
			stats.unreadable = append(stats.unreadable, unreadableEntry(current, statErr))
			return nil
		}
		if stat.ModTime().After(stats.newest) {
			stats.newest = stat.ModTime()
		}
		if entry.IsDir() {
			if sharedRoot == "" && shared[current] {
				sharedRoot = current
			}
			if entry.Name() == "node_modules" {
				if store := sharedPnpmVirtualStore(current); store != "" {
					shared[store] = true
				}
			}
			return nil
		}
		if sharedRoot == "" {
			stats.addFile(stat)
		}
		return nil
	})
	if err != nil {
		return treeStats{}, err
	}
	return stats, nil
}

// maxTrackedInodes bounds the hardlink deduplication table during whole-tree
// storage budget walks so pathological hardlink trees cannot exhaust memory.
const maxTrackedInodes = 250_000

// walkStorageTree walks a storage tree for budget and idle reporting, skipping
// same-device pnpm virtual stores outright with filepath.SkipDir.
func walkStorageTree(path string, onFile func(os.FileInfo)) ([]Unreadable, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%w: %s", errNotStorageDirectory, path)
	}
	var unreadable []Unreadable
	shared := map[string]bool{}
	err = filepath.WalkDir(path, func(current string, entry os.DirEntry, err error) error {
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				unreadable = append(unreadable, unreadableEntry(current, err))
			}
			return nil
		}
		if entry.IsDir() {
			if shared[current] {
				return filepath.SkipDir
			}
			if entry.Name() == "node_modules" {
				if store := sharedPnpmVirtualStore(current); store != "" {
					shared[store] = true
				}
			}
			return nil
		}
		stat, statErr := entry.Info()
		if errors.Is(statErr, fs.ErrNotExist) {
			return nil
		}
		if statErr != nil {
			unreadable = append(unreadable, unreadableEntry(current, statErr))
			return nil
		}
		if stat.Mode().IsRegular() {
			onFile(stat)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return unreadable, nil
}

// measureStorageBudget measures bytes held by a storage tree, counting each
// hard-linked inode once across the pass and bounding the inode table.
func measureStorageBudget(path string, links hardlinks) (int64, []Unreadable, error) {
	var total int64
	unreadable, err := walkStorageTree(path, func(stat os.FileInfo) {
		bytes, key, nlink := fileUsage(stat)
		if nlink <= 1 {
			total += bytes
			return
		}
		if count, seen := links[key]; seen {
			links[key] = count + 1
			return
		}
		if len(links) < maxTrackedInodes {
			links[key] = 1
			total += bytes
			return
		}
		// perf: once the inode table hits its cap, charge each link its share instead of growing memory.
		total += bytes / int64(nlink)
	})
	return total, unreadable, err
}

// measureClaimedStorage measures bytes whose every hardlink lies within the
// walked trees, bounding the inode table.
func measureClaimedStorage(path string, links hardlinks) (int64, []Unreadable, error) {
	var total int64
	unreadable, err := walkStorageTree(path, func(stat os.FileInfo) {
		bytes, key, nlink := fileUsage(stat)
		if nlink <= 1 {
			total += bytes
			return
		}
		if count, seen := links[key]; seen {
			links[key] = count + 1
			if count+1 == nlink {
				total += bytes
			}
			return
		}
		if len(links) < maxTrackedInodes {
			links[key] = 1
			if nlink == 1 {
				total += bytes
			}
		}
	})
	return total, unreadable, err
}

// Reclaim removes one reported item after proving it still sits inside the
// storage the pass may touch, so a stale report cannot delete anything else.
func Reclaim(item Reclaimable) error {
	if item.Kind == ReclaimCommandScratch {
		if !commandScratchComplete(item.Path) {
			return fmt.Errorf("scratch cleanup is unverified: %s", item.Path)
		}
		if err := requireReadable(item.Path); err != nil {
			return err
		}
		return removeFinishedScratch(item.Path)
	}
	roots := []string{filepath.Join(Home(), "candidates")}
	if item.SessionID != "" {
		roots = append(roots, SessionPath(item.SessionID))
	}
	inspect := item.Path
	if item.Kind == ReclaimScratch {
		name := filepath.Base(item.Path)
		parent := filepath.Dir(item.Path)
		exchange := parent == SessionExchangePath(item.SessionID)
		if filepath.Clean(item.Path) != item.Path || name == "." || name == ".." ||
			!exchange || slices.Contains(SessionExchangeDirectories(), name) {
			return fmt.Errorf("%s is outside the storage reclaim may remove", item.Path)
		}
		// safety: resolve the parent, since removing a scratch symlink removes only the link.
		inspect = filepath.Dir(item.Path)
	}
	real, err := filepath.EvalSymlinks(inspect)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("inspect %s: %w", item.Path, err)
	}
	contained := false
	for _, root := range roots {
		canonical, err := filepath.EvalSymlinks(root)
		if err != nil {
			continue
		}
		if pathInside(real, canonical) {
			contained = true
			break
		}
	}
	if !contained {
		return fmt.Errorf("%s is outside the storage reclaim may remove", item.Path)
	}
	info, err := os.Lstat(item.Path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect %s: %w", item.Path, err)
	}
	if item.Kind != ReclaimScratch && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
		return fmt.Errorf("%s is no longer a plain directory", item.Path)
	}
	if info.IsDir() {
		if err := requireReadable(item.Path); err != nil {
			return err
		}
	}
	if item.Kind == ReclaimOrphanTool && environmentExists(item.SessionID) {
		return fmt.Errorf("%s belongs to environment %s again", item.Path, item.SessionID)
	}
	if err := unchangedSinceReport(item); err != nil {
		return fmt.Errorf("keep %s: %w", item.Path, err)
	}
	switch item.Kind {
	case ReclaimDependencies, ReclaimBuildOutput, ReclaimJunk:
		if item.repo.Path == "" {
			return fmt.Errorf("%s names no worktree to check it against", item.Path)
		}
	}
	switch item.Kind {
	case ReclaimDependencies:
		return removeInstall(item.repo, item.Path)
	case ReclaimBuildOutput, ReclaimJunk:
		if err := outputDirectoryKept(item.repo, item.Path); err != nil {
			return fmt.Errorf("keep %s: %w", item.Path, err)
		}
	}
	return os.RemoveAll(item.Path)
}

// unchangedSinceReport refuses an item whose newest modification is later than
// the report recorded, so storage written after the age check, such as an
// artifact a build just produced, is kept. An item that recorded no age is
// not rechecked, and one that can no longer be measured in full is kept.
func unchangedSinceReport(item Reclaimable) error {
	if item.Modified == "" {
		return nil
	}
	recorded := item.stats.newest
	if recorded.IsZero() {
		var err error
		if recorded, err = time.Parse(time.RFC3339, item.Modified); err != nil {
			return fmt.Errorf("its recorded age %q cannot be read", item.Modified)
		}
	}
	info, err := os.Lstat(item.Path)
	if err != nil {
		return fmt.Errorf("inspect it: %w", err)
	}
	newest := info.ModTime()
	if info.IsDir() {
		stats, err := measureDirectory(item.Path)
		if err != nil {
			return fmt.Errorf("measure it: %w", err)
		}
		if len(stats.unreadable) > 0 {
			return fmt.Errorf("part of it cannot be read: %s", stats.unreadable[0].Path)
		}
		newest = stats.newest
	}
	if newest.Truncate(time.Second).After(recorded.Truncate(time.Second)) {
		return fmt.Errorf("it changed at %s, after the report", newest.UTC().Format(time.RFC3339))
	}
	return nil
}
