package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

// SkippedInstall is a dependency tree a reclaim pass found but left alone,
// because nothing Xwing knows of can prove it rebuildable.
type SkippedInstall struct {
	SessionID string `json:"session_id"`
	Number    int    `json:"number,omitempty"`
	Name      string `json:"name,omitempty"`
	Repo      string `json:"repo,omitempty"`
	Path      string `json:"path"`
	Reason    string `json:"reason"`
}

// rebuildableInstalls splits a worktree's node_modules trees into those a
// declared dependency or the repository's install command rebuilds from a
// lockfile, and those neither does, each with the reason. Workspace packages'
// own node_modules hold only links into the root install, so only install
// roots are listed.
func rebuildableInstalls(repo RepositoryState) (installs []string, skipped map[string]string) {
	skipped = map[string]string{}
	for _, dep := range repo.Dependencies {
		modules := filepath.Join(repo.Path, dep.Path, "node_modules")
		if !installDirectory(modules) {
			continue
		}
		if _, err := os.Stat(filepath.Join(repo.Path, dep.Path, dep.Lockfile)); err != nil {
			skipped[modules] = fmt.Sprintf("its declared lockfile %s is missing", filepath.Join(dep.Path, dep.Lockfile))
			continue
		}
		if err := disposableInstall(repo.Path, modules); err != nil {
			skipped[modules] = err.Error()
			continue
		}
		installs = append(installs, modules)
	}
	roots := UnconfiguredDependencyRoots(repo.Path, repo.Dependencies)
	if len(roots) == 0 {
		return installs, skipped
	}
	tracked, trackedErr := trackedFiles(repo)
	managed := map[string]bool{}
	if trackedErr == nil {
		managed, _ = appDisposablePaths(repo, tracked)
	}
	for _, root := range roots {
		relative := filepath.Join(root.Path, "node_modules")
		modules := filepath.Join(repo.Path, relative)
		switch {
		case !installDirectory(modules):
		case trackedErr != nil:
			skipped[modules] = fmt.Sprintf("Xwing cannot read the repository's tracked files: %v", trackedErr)
		case root.AppInstall && managed[filepath.ToSlash(relative)]:
			if err := disposableInstall(repo.Path, modules); err != nil {
				skipped[modules] = err.Error()
				continue
			}
			installs = append(installs, modules)
		case root.AppInstall:
			skipped[modules] = "the install command owns it, but its lockfile is untracked or its workspace patterns are unsupported"
		default:
			skipped[modules] = "no config.yaml dependency or .xwing-env.yaml install command rebuilds it"
		}
	}
	return installs, skipped
}

// disposableInstall proves that removing modules loses only what an install
// rebuilds: the worktree root is a real directory, modules lies inside it with
// no symlink on the way and no other repository in between, and Git ignores
// the whole directory and tracks nothing in it under any letter case. Git
// cannot re-include a file below an ignored directory, so every file in it is
// ignored.
func disposableInstall(root, modules string) error {
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("its worktree %s is not a real directory", root)
	}
	rel, err := filepath.Rel(root, modules)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("it lies outside its worktree")
	}
	current := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err != nil {
			return fmt.Errorf("inspect it: %w", err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("a symlink or file leads to it")
		}
		if repositoryAt(current) {
			return fmt.Errorf("another repository lies between it and its worktree")
		}
	}
	top, err := git(modules, "rev-parse", "--show-toplevel")
	canonical, rootErr := filepath.EvalSymlinks(root)
	if err != nil || rootErr != nil || filepath.Clean(top) != canonical {
		return fmt.Errorf("another repository lies between it and its worktree")
	}
	if !gitIgnores(root, modules) {
		return fmt.Errorf("Git does not ignore the whole directory, so it may hold authored files")
	}
	tracked, err := git(root, "ls-files", "-z", "--", ":(icase,literal)"+filepath.ToSlash(rel))
	if err != nil {
		return fmt.Errorf("list its tracked files: %w", err)
	}
	if tracked != "" {
		return fmt.Errorf("it holds tracked files")
	}
	return nil
}

// removeInstall deletes an install after proving again, immediately before
// removal and against the worktree as it is now, that a declared dependency or
// the install command still rebuilds it and that it holds no repository.
func removeInstall(repo RepositoryState, modules string) error {
	installs, skipped := rebuildableInstalls(repo)
	if reason, ok := skipped[modules]; ok {
		return fmt.Errorf("keep %s: %s", modules, reason)
	}
	if !slices.Contains(installs, modules) {
		return fmt.Errorf("keep %s: no config.yaml dependency or .xwing-env.yaml install command rebuilds it any more", modules)
	}
	if holdsNestedRepo(modules) {
		return fmt.Errorf("keep %s: it holds a repository", modules)
	}
	return os.RemoveAll(modules)
}

func installDirectory(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

// dropArchivedInstalls removes the dependency installs an archived
// environment's worktrees can rebuild, together with the install command's
// declared outputs, so an archive keeps source and state but not installs.
// It is best effort: an install it cannot remove stays visible to reclaim
// --dependencies and to deletion.
func dropArchivedInstalls(s Session) {
	for _, repo := range sessionWorktrees(s) {
		if repo.ArchiveSnapshot {
			continue
		}
		installs, _ := rebuildableInstalls(repo)
		dropped := false
		for _, path := range installs {
			if Reclaim(Reclaimable{SessionID: s.ID, Kind: ReclaimDependencies, Path: path, repo: repo}) == nil {
				dropped = true
			}
		}
		if dropped {
			removeInstallOutputs(repo)
		}
	}
}

// removeInstallOutputs deletes the empty marker files a repository's install
// command declares, which record that the install it just lost has run.
func removeInstallOutputs(repo RepositoryState) {
	tracked, err := trackedFiles(repo)
	if err != nil {
		return
	}
	_, disposable := appDisposablePaths(repo, tracked)
	project, err := projectenv.Open(repo.Path, "", "")
	if err != nil {
		return
	}
	for _, output := range project.Manifest.Commands["install"].Outputs {
		if disposable[output] {
			_ = os.Remove(filepath.Join(repo.Path, output))
		}
	}
}

// MissingInstall is a dependency install a worktree lacks that Xwing can
// rebuild: a declared dependency through its package manager, or the
// repository's install command when AppInstall is set.
type MissingInstall struct {
	Repo       string
	Path       string
	AppInstall bool
}

// MissingInstalls lists the rebuildable installs an environment's worktrees
// lack, such as those archiving dropped.
func MissingInstalls(s Session) []MissingInstall {
	var missing []MissingInstall
	for _, repo := range s.Repositories {
		for _, dep := range repo.Dependencies {
			modules := filepath.Join(repo.Path, dep.Path, "node_modules")
			if _, err := os.Stat(filepath.Join(repo.Path, dep.Path, dep.Lockfile)); err == nil && !exists(modules) {
				missing = append(missing, MissingInstall{Repo: repo.Name, Path: modules})
			}
		}
		roots := UnconfiguredDependencyRoots(repo.Path, repo.Dependencies)
		if len(roots) == 0 {
			continue
		}
		tracked, err := trackedFiles(repo)
		if err != nil || !trackedInstallFile(repo.Path, projectenv.ManifestName, tracked) {
			continue
		}
		for _, root := range roots {
			lock := filepath.ToSlash(filepath.Join(root.Path, packageManagers[root.Manager].defaultLockfile))
			modules := filepath.Join(repo.Path, root.Path, "node_modules")
			if root.AppInstall && trackedInstallFile(repo.Path, lock, tracked) && !exists(modules) {
				missing = append(missing, MissingInstall{Repo: repo.Name, Path: modules, AppInstall: true})
			}
		}
	}
	return missing
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// ReinstallDependencies installs every declared dependency an environment's
// repositories lack, without the remote reconciliation refresh performs.
func ReinstallDependencies(ref string) (Session, error) {
	s, release, err := lockLoadedSession(ref)
	if err != nil {
		return Session{}, err
	}
	defer release()
	var failures []error
	for i := range s.Repositories {
		if err := refreshDependenciesAndInspect(&s.Repositories[i]); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", s.Repositories[i].Name, err))
		}
	}
	if err := saveSession(s); err != nil {
		failures = append(failures, err)
	}
	return s, errors.Join(failures...)
}
