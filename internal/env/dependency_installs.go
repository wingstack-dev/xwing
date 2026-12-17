package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

// removeInstallOutputs deletes the empty marker files a repository's install
// command declares, which record that the install it just lost has run.
func removeInstallOutputs(repo RepositoryState) {
	tracked, err := trackedFiles(repo)
	if err != nil {
		return
	}
	disposable := appDisposableOutputs(repo, tracked)
	project, err := projectenv.Open(repo.Path, "", "")
	if err != nil {
		return
	}
	for _, output := range project.Manifest.Commands["install"].Outputs {
		path := filepath.Join(repo.Path, output)
		if disposable[output] && !holdsTrackedFile(output, tracked) && gitIgnores(repo.Path, path) && !repositoryBetween(repo.Path, path) {
			_ = os.Remove(path)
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
