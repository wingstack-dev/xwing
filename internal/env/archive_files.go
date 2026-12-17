package env

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func hasMatchingSessionManifest(root, id string, archived bool) bool {
	if root == "" || id == "" {
		return false
	}
	s, err := loadSessionAt(root)
	if err != nil || s.ID != id {
		return false
	}
	if archived {
		return s.Status == "archived"
	}
	return s.Status != "archived"
}

// SessionStoragePath returns the directory storing s under ~/.xwing/envs.
func SessionStoragePath(s Session) string {
	archived := s.Status == "archived"
	if s.Path != "" && hasMatchingSessionManifest(s.Path, s.ID, archived) {
		return s.Path
	}
	if root := SessionPath(s.ID); hasMatchingSessionManifest(root, s.ID, archived) {
		return root
	}
	return SessionPath(s.ID)
}

func sessionStorageRoot(s Session) string {
	return SessionStoragePath(s)
}

func ownedArchiveWorktree(root, path string) error {
	canonicalRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	canonicalPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("inspect worktree %s: %w", path, err)
	}
	if canonicalRoot == canonicalPath || !pathInside(canonicalPath, canonicalRoot) {
		return fmt.Errorf("worktree %s is outside its environment", path)
	}
	return nil
}

// trackedFiles lists the repository's tracked paths, refusing a checkout that
// hides tracked paths from status, whose ignored data cannot be classified.
func trackedFiles(repo RepositoryState) (map[string]bool, error) {
	command := gitenv.CommandContext(gitContext(), repo.Path, "ls-files", "-v", "-z")
	command.WaitDelay = gitWaitDelay
	tracked, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("inspect tracked files in %s: %w", repo.Name, err)
	}
	paths := map[string]bool{}
	for _, entry := range strings.Split(string(tracked), "\x00") {
		if len(entry) > 2 {
			paths[entry[2:]] = true
		}
		if len(entry) > 2 && (entry[0] == 'S' || entry[0] >= 'a' && entry[0] <= 'z') {
			return nil, fmt.Errorf("%s has a tracked path hidden from ordinary status checks: %q", repo.Name, entry[2:])
		}
	}
	return paths, nil
}

func archiveDisposableFiles(repo RepositoryState) error {
	_, err := classifyIgnoredFiles(repo, false)
	return err
}

func classifyIgnoredFiles(repo RepositoryState, retainIgnored bool) ([]string, error) {
	trackedPaths, err := trackedFiles(repo)
	if err != nil {
		return nil, err
	}
	command := gitenv.CommandContext(gitContext(), repo.Path, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	command.WaitDelay = gitWaitDelay
	ignored, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("inspect ignored files in %s: %w", repo.Name, err)
	}
	managed := map[string]bool{}
	for _, dependency := range repo.Dependencies {
		if _, adapted := packageManagers[dependency.Manager]; !adapted || !filepath.IsLocal(dependency.Path) {
			continue
		}
		dir := filepath.Join(repo.Path, dependency.Path, "node_modules")
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if err := ownedArchiveWorktree(repo.Path, dir); err == nil {
			rel, _ := filepath.Rel(repo.Path, dir)
			managed[filepath.ToSlash(rel)] = true
		}
	}
	appManaged, outputs := appDisposablePaths(repo, trackedPaths)
	for _, relative := range []string{".sparkwing/.tools", ".sparkwing/cache", ".sparkwing/jobs/.sparkwing/cache"} {
		outputs[relative] = plainGeneratedDirectory(repo.Path, relative, trackedPaths)
	}
	for _, relative := range []string{".sparkwing/.resolved.mod", ".sparkwing/.resolved.sum"} {
		full := filepath.Join(repo.Path, relative)
		info, err := os.Lstat(full)
		outputs[relative] = err == nil && info.Mode().IsRegular() && !trackedPaths[relative] && deleteContained(repo.Path, full, false) == nil && gitIgnores(repo.Path, full)
	}
	var retained, disposable []string
	paths := strings.Split(string(ignored), "\x00")
	for _, entry := range paths {
		if entry == "" {
			continue
		}
		// safety: a non-ignored container is only listed because its ignored children
		// are, and they appear on their own lines. The check takes an absolute path,
		// which Git never reads as pathspec magic, and a check Git cannot answer keeps
		// the data rather than skipping it.
		if strings.HasSuffix(entry, "/") {
			ignored, err := gitIgnoreCheck(repo.Path, filepath.Join(repo.Path, entry))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", repo.Name, err)
			}
			if !ignored {
				continue
			}
		}
		relative := strings.TrimSuffix(entry, "/")
		if retainIgnored && ignoredCacheAncestor(repo.Path, entry, archiveCacheDir) {
			disposable = append(disposable, relative)
			continue
		}
		if declaredOutputPath(relative, outputs) {
			if err := checkDeclaredOutput(repo, relative, outputs); err == nil {
				disposable = append(disposable, relative)
			} else if retainIgnored {
				retained = append(retained, relative)
			} else {
				return nil, err
			}
			continue
		}
		appGenerated := false
		for parent := relative; parent != "."; parent = filepath.Dir(parent) {
			if appManaged[parent] && gitIgnoresCache(repo.Path, parent) {
				appGenerated = true
				break
			}
		}
		if appGenerated || managed[relative] || disposableName(entry) ||
			!retainIgnored && ignoredCacheAncestor(repo.Path, entry, func(name string) bool { return outputDirs[name] }) {
			disposable = append(disposable, relative)
			continue
		}
		if retainIgnored {
			retained = append(retained, relative)
			continue
		}
		return nil, fmt.Errorf("%s contains unrecognized ignored data: %q; move or remove it before deletion", repo.Name, entry)
	}
	// safety: no rebuild recreates another repository, so every disposable path
	// is searched for one. perf: the walk runs last, after every cheaper check.
	for _, relative := range disposable {
		full := filepath.Join(repo.Path, relative)
		discardInstall := retainIgnored && filepath.Base(full) == "node_modules" && installDirectory(full)
		if repositoryBetween(repo.Path, full) || !discardInstall && holdsNestedRepo(full) {
			if !retainIgnored {
				return nil, fmt.Errorf("%s contains a repository inside ignored data: %q; move or remove it before deletion", repo.Name, relative)
			}
			retained = append(retained, relative)
		}
	}
	var entries []string
	for _, relative := range retained {
		start := filepath.Join(repo.Path, relative)
		err := filepath.WalkDir(start, func(full string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !entry.IsDir() && !entry.Type().IsRegular() && entry.Type()&os.ModeSymlink == 0 {
				return fmt.Errorf("unsupported ignored entry %q", full)
			}
			rel, _ := filepath.Rel(repo.Path, full)
			if full != start && entry.IsDir() && archiveCacheDir(entry.Name()) && !holdsTrackedFile(filepath.ToSlash(rel), trackedPaths) &&
				!repositoryBetween(repo.Path, full) && (entry.Name() == "node_modules" || !holdsNestedRepo(full)) {
				return filepath.SkipDir
			}
			entries = append(entries, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return entries, nil
}

func dropArchivedCaches(s Session) {
	for _, repo := range sessionWorktrees(s) {
		if !repo.ArchiveSnapshot && isRetainedOwnedWorktree(s.Path, repo) {
			pruneArchiveCaches(repo)
		}
	}
}

func pruneArchiveCaches(repo RepositoryState) {
	tracked, err := trackedFiles(repo)
	if err != nil {
		return
	}
	droppedInstall := false
	_ = filepath.WalkDir(repo.Path, func(full string, entry fs.DirEntry, err error) error {
		if err != nil || full == repo.Path || !entry.IsDir() {
			return nil
		}
		name := entry.Name()
		relative, _ := filepath.Rel(repo.Path, full)
		if archiveCacheDir(name) && !holdsTrackedFile(filepath.ToSlash(relative), tracked) && gitIgnores(repo.Path, full) {
			if (name == "node_modules" || !holdsNestedRepo(full)) && deleteContained(repo.Path, full, false) == nil {
				if os.RemoveAll(full) == nil && name == "node_modules" {
					droppedInstall = true
				}
			}
			return filepath.SkipDir
		}
		if name == ".git" || repositoryAt(full) {
			return filepath.SkipDir
		}
		return nil
	})
	if droppedInstall {
		removeInstallOutputs(repo)
	}
}

func ignoredCacheAncestor(root, entry string, cacheDir func(string) bool) bool {
	for dir := filepath.Dir(entry); dir != "."; dir = filepath.Dir(dir) {
		if cacheDir(filepath.Base(dir)) && gitIgnoresCache(root, dir) {
			return true
		}
	}
	return false
}

func gitIgnoresCache(root, dir string) bool {
	full := filepath.Join(root, dir)
	return gitIgnores(root, full) || gitIgnores(root, filepath.Join(full, ".xwing-cache-probe"))
}

func archiveCacheDir(name string) bool {
	switch name {
	case "node_modules", ".vite", ".turbo", ".expo", ".astro", ".parcel-cache":
		return true
	}
	return outputDirs[name] || scratchDirs[name]
}

func plainGeneratedDirectory(repoPath, relative string, tracked map[string]bool) bool {
	if !plainInstallDirectory(repoPath, relative, tracked) || !gitIgnores(repoPath, filepath.Join(repoPath, relative)) {
		return false
	}
	return filepath.WalkDir(filepath.Join(repoPath, relative), func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("generated directory contains a symlink")
		}
		return nil
	}) == nil
}

func declaredOutputPath(relative string, outputs map[string]bool) bool {
	for output := range outputs {
		parent := path.Dir(output)
		if relative == output || strings.HasPrefix(output, relative+"/") || parent != "." && strings.HasPrefix(relative, parent+"/") {
			return true
		}
	}
	return false
}

func checkDeclaredOutput(repo RepositoryState, relative string, outputs map[string]bool) error {
	for output, disposable := range outputs {
		if disposable && strings.HasPrefix(relative, output+"/") {
			return nil
		}
	}
	blocked := fmt.Errorf("%s contains unrecognized ignored data: %q; move or remove it before deletion", repo.Name, relative)
	if disposable, declared := outputs[relative]; declared {
		if disposable {
			return nil
		}
		return blocked
	}
	ancestor := false
	for output := range outputs {
		if strings.HasPrefix(output, relative+"/") {
			ancestor = true
			break
		}
	}
	full := filepath.Join(repo.Path, relative)
	if !ancestor || deleteContained(repo.Path, full, false) != nil {
		return blocked
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		return fmt.Errorf("inspect ignored output parent %s: %w", relative, err)
	}
	for _, entry := range entries {
		if err := checkDeclaredOutput(repo, relative+"/"+entry.Name(), outputs); err != nil {
			return err
		}
	}
	return nil
}

// holdsNestedRepo reports whether dir is or holds another repository,
// someone's work that no rebuild recreates. A tree it cannot fully read counts.
func holdsNestedRepo(dir string) bool {
	found := false
	_ = filepath.WalkDir(dir, func(current string, entry fs.DirEntry, err error) error {
		if err != nil || repositoryEntry(filepath.Dir(current), entry.Name(), entry.IsDir()) {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// repositoryMarkers name where version control systems keep a working copy's
// history or its link to one: a .git directory or worktree file, and the
// metadata of Mercurial, Jujutsu, Subversion, Bazaar, Darcs, Pijul and Fossil.
var repositoryMarkers = map[string]bool{
	".git": true, ".hg": true, ".jj": true, ".svn": true, ".bzr": true,
	"_darcs": true, ".pijul": true, ".fslckout": true, "_FOSSIL_": true,
}

// repositoryEntry reports whether the entry name inside parent is repository
// metadata: a marker, or the HEAD file of a bare Git repository, which sits
// beside its objects and refs directories.
func repositoryEntry(parent, name string, dir bool) bool {
	if repositoryMarkers[name] {
		return true
	}
	if name != "HEAD" || dir {
		return false
	}
	objects, objectsErr := os.Stat(filepath.Join(parent, "objects"))
	refs, refsErr := os.Stat(filepath.Join(parent, "refs"))
	return objectsErr == nil && objects.IsDir() && refsErr == nil && refs.IsDir()
}

// repositoryBetween reports whether a directory strictly between the worktree
// root and path is a repository, whose files are its own work even where the
// outer repository ignores them.
func repositoryBetween(root, path string) bool {
	for dir := filepath.Dir(path); dir != root && pathInside(dir, root); dir = filepath.Dir(dir) {
		if repositoryAt(dir) {
			return true
		}
	}
	return false
}

// repositoryAt reports whether dir itself is a working copy or a bare Git
// repository.
func repositoryAt(dir string) bool {
	for name := range repositoryMarkers {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			return true
		}
	}
	info, err := os.Lstat(filepath.Join(dir, "HEAD"))
	return err == nil && repositoryEntry(dir, "HEAD", info.IsDir())
}
