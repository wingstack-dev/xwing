package env

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func sessionWorktrees(s Session) []RepositoryState {
	return append(append([]RepositoryState(nil), s.Repositories...), s.References...)
}

// AddReference creates a detached worktree at the default branch tip without
// copying files or installing dependencies. Existing memberships are unchanged.
func AddReference(ref, repoArg, base string) (Session, error) {
	s, release, err := lockLoadedSession(ref)
	if err != nil {
		return Session{}, err
	}
	defer release()
	source, name, err := ResolveRepo(repoArg)
	if err != nil {
		return s, err
	}
	for _, repo := range sessionWorktrees(s) {
		if samePath(repo.Source, source) {
			return s, nil
		}
	}
	if base == "" {
		base = defaultBranch(source)
	}
	repo := RepositoryState{Name: name, Source: source, Base: base}
	fetchRepository(&repo)
	repo.RemoteBase = resolveReferenceBase(source, base)
	if _, err := git(source, "rev-parse", "--verify", repo.RemoteBase+"^{commit}"); err != nil {
		return s, fmt.Errorf("reference %s default branch: %w", name, err)
	}
	repo.Path = filepath.Join(SessionPath(s.ID), repositorySlotName(s, name, source))
	if _, err := os.Lstat(repo.Path); err == nil {
		return s, fmt.Errorf("reference path %s already exists", repo.Path)
	} else if !os.IsNotExist(err) {
		return s, err
	}
	if _, err := git(source, "worktree", "add", "--detach", repo.Path, repo.RemoteBase); err != nil {
		return s, err
	}
	repo = inspectReference(repo)
	repo.ReferenceRevision = repo.HeadRevision
	repo.RefreshResult = "created"
	if repo.Stale {
		repo.RefreshResult = "offline"
	}
	s.References = append(s.References, repo)
	sortRepositories(s.References)
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(s); err != nil {
		if cleanErr := referenceDisposable(repo); cleanErr != nil {
			return s, fmt.Errorf("save reference: %w; preserve unrecorded worktree %s: %w", err, repo.Path, cleanErr)
		}
		if _, removeErr := git(source, "worktree", "remove", repo.Path); removeErr != nil {
			return s, fmt.Errorf("save reference: %w; cleanup: %w", err, removeErr)
		}
		return s, err
	}
	return s, nil
}

func inspectReference(repo RepositoryState) RepositoryState {
	repo, st, statusErr := inspectRepositoryWithStatus(repo)
	var err error
	if statusErr == nil {
		err = checkReferenceDisposableFromStatus(repo, st)
	} else {
		err = referenceDisposable(repo)
	}
	if err != nil {
		repo.Dirty = true
		repo.RefreshReason = err.Error()
	} else if repo.RefreshResult == "local-work" {
		repo.RefreshResult = "current"
		repo.RefreshReason = ""
	}
	return repo
}

func checkReferenceDisposableFromStatus(repo RepositoryState, st porcelainStatus) error {
	if info, err := os.Lstat(repo.Path); err != nil {
		return err
	} else if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("reference path %s is a symlink", repo.Path)
	}
	if !st.detached && st.branch != "" {
		return fmt.Errorf("reference %s has branch %q checked out; attach it before cleanup", repo.Name, st.branch)
	}
	if st.dirty {
		return fmt.Errorf("reference %s has uncommitted changes; attach it to preserve the work", repo.Name)
	}
	if err := archiveDisposableFiles(repo); err != nil {
		return err
	}
	if st.headOID == "" {
		head, err := git(repo.Path, "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		st.headOID = head
	}
	if repo.ReferenceRevision != "" && st.headOID != repo.ReferenceRevision {
		return fmt.Errorf("reference %s HEAD changed; attach it to preserve the work", repo.Name)
	}
	return nil
}

func referenceDisposable(repo RepositoryState) error {
	return checkReferenceDisposable(repo, false)
}

func checkReferenceDisposable(repo RepositoryState, removing bool) error {
	if info, err := os.Lstat(repo.Path); err != nil {
		return err
	} else if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("reference path %s is a symlink", repo.Path)
	}
	mergedBranch := false
	if branch := currentBranch(repo.Path); branch != "" {
		if removing {
			_, err := git(repo.Path, "merge-base", "--is-ancestor", "HEAD", "refs/remotes/origin/"+defaultBranch(repo.Source))
			mergedBranch = err == nil
		}
		if !mergedBranch {
			return fmt.Errorf("reference %s has branch %q checked out; attach it before cleanup", repo.Name, branch)
		}
	}
	clean, err := worktreeClean(repo.Path)
	if err != nil {
		return err
	}
	if !clean {
		return fmt.Errorf("reference %s has uncommitted changes; attach it to preserve the work", repo.Name)
	}
	if err := archiveDisposableFiles(repo); err != nil {
		return err
	}
	head, err := git(repo.Path, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if !mergedBranch && repo.ReferenceRevision != "" && head != repo.ReferenceRevision {
		return fmt.Errorf("reference %s HEAD changed; attach it to preserve the work", repo.Name)
	}
	return nil
}

func refreshReference(s Session, repo RepositoryState) RepositoryState {
	if err := ownedArchiveWorktree(sessionStorageRoot(s), repo.Path); err != nil {
		repo.Stale = true
		repo.RefreshResult = "missing"
		repo.RefreshReason = err.Error()
		return repo
	}
	if _, err := os.Stat(repo.Path); err != nil {
		repo.Stale = true
		repo.RefreshResult = "missing"
		repo.RefreshReason = err.Error()
		return repo
	}
	if err := referenceDisposable(repo); err != nil {
		repo.Dirty = true
		repo.RefreshResult = "local-work"
		repo.RefreshReason = err.Error()
		return repo
	}
	if s.Freshness == FreshnessOff {
		repo.RefreshResult = "off"
		repo.RefreshReason = "freshness policy is off"
		return repo
	}
	fetchRepository(&repo)
	if repo.Stale {
		repo.RefreshResult = "offline"
		return repo
	}
	repo.RemoteBase = resolveReferenceBase(repo.Source, repo.Base)
	if _, err := git(repo.Path, "merge-base", "--is-ancestor", "HEAD", repo.RemoteBase); err != nil {
		repo.RefreshResult = "skipped"
		repo.RefreshReason = "reference default branch is not a fast-forward"
		return repo
	}
	// safety: checkout without force preserves edits made after the clean check.
	if _, err := git(repo.Path, "checkout", "--no-overwrite-ignore", "--detach", repo.RemoteBase); err != nil {
		repo.RefreshResult = "error"
		repo.RefreshReason = err.Error()
		return repo
	}
	repo = inspectRepository(repo)
	repo.ReferenceRevision = repo.HeadRevision
	repo.RefreshResult = "updated"
	repo.RefreshReason = ""
	return repo
}

func promoteReference(s Session, index int, branch, base string, dependencies []DependencySpec, configured, installDependencies bool) (Session, Result, error) {
	repo := s.References[index]
	if err := ownedArchiveWorktree(sessionStorageRoot(s), repo.Path); err != nil {
		return s, Result{}, err
	}
	if err := ValidateTaskBranch(repo.Source, branch); err != nil {
		return s, Result{}, err
	}
	if current := currentBranch(repo.Path); current != "" {
		return s, Result{}, fmt.Errorf("reference %s has branch %q checked out; expected detached HEAD", repo.Name, current)
	}
	if configured {
		states, err := normalizeDependencySpecs(dependencies)
		if err != nil {
			return s, Result{}, err
		}
		repo.Dependencies = states
	}
	repo.State = filepath.Join(SessionPath(s.ID), ".state", filepath.Base(repo.Path))
	if err := os.MkdirAll(repo.State, 0o755); err != nil {
		return s, Result{}, err
	}
	oldHead, err := git(repo.Path, "rev-parse", "HEAD")
	if err != nil {
		return s, Result{}, err
	}
	existing := branchExists(repo.Source, branch)
	target := "HEAD"
	explicitBase := base != "" && base != repo.Base && base != repo.RemoteBase
	if existing && !explicitBase {
		branchHead, err := git(repo.Source, "rev-parse", "refs/heads/"+branch)
		if err != nil {
			return s, Result{}, err
		}
		if branchHead != oldHead {
			return s, Result{}, fmt.Errorf("branch %s differs from reference HEAD; choose another branch or adopt its explicit base", branch)
		}
	}
	unpushed := 0
	if existing {
		target = branch
	} else if explicitBase {
		target = base
	} else {
		chosen := base
		if chosen == "" {
			chosen = repo.Base
		}
		start, count, err := newBranchStart(repo.Source, repo.Name, chosen, repo.RemoteBase)
		if err != nil {
			return s, Result{}, err
		}
		// safety: only a local tip moves the checkout; a reference HEAD may hold work the remote tip lacks.
		if count > 0 {
			target, unpushed = start, count
		}
	}
	if repo.ReferenceRevision != "" && oldHead != repo.ReferenceRevision {
		if _, err := git(repo.Path, "merge-base", "--is-ancestor", "HEAD", target); err != nil {
			return s, Result{}, fmt.Errorf("reference %s contains detached commits outside %s; attach from HEAD to preserve them", repo.Name, target)
		}
	}
	args := []string{"checkout", "--no-overwrite-ignore", branch}
	if !existing {
		args = []string{"checkout", "--no-overwrite-ignore", "-b", branch, target}
	}
	if _, err := git(repo.Path, args...); err != nil {
		return s, Result{}, err
	}
	repo.Branch = branch
	repo.ReferenceRevision = ""
	repo = inspectRepository(repo)
	repo.RefreshResult = "promoted"
	repo.RefreshReason = ""
	if unpushed > 0 {
		repo.RefreshReason = unpushedNote(repo.Base, unpushed, repo.RemoteBase)
	}
	if !installDependencies {
		repo = inspectDependencies(repo)
	}
	s.Repositories = append(s.Repositories, repo)
	s.References = append(s.References[:index:index], s.References[index+1:]...)
	sortRepositories(s.Repositories)
	s.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	// safety: persist membership before setup so retrying failed setup cannot lose edits.
	if err := saveSession(s); err != nil {
		if _, undoErr := git(repo.Path, "checkout", "--no-overwrite-ignore", "--detach", oldHead); undoErr != nil {
			return s, Result{}, fmt.Errorf("save promotion: %w; detach rollback: %w", err, undoErr)
		}
		if !existing {
			_, _ = git(repo.Source, "branch", "-D", branch)
		}
		return s, Result{}, err
	}
	if installDependencies {
		_ = refreshDependenciesAndInspect(&repo)
		for i := range s.Repositories {
			if samePath(s.Repositories[i].Path, repo.Path) {
				s.Repositories[i] = repo
			}
		}
		if err := saveSession(s); err != nil {
			return s, Result{}, err
		}
	}
	return s, resultFromRepository(s, repo, false, nil, installDependencies), nil
}

func guardReferenceRemoval(s Session) error {
	for _, repo := range s.References {
		if repo.ArchiveSnapshot {
			if repo.ArchiveDirty {
				return fmt.Errorf("preserve reference %s: archive snapshot has uncommitted or untracked changes", repo.Name)
			}
			if _, err := os.Stat(repo.Source); os.IsNotExist(err) {
				continue
			}
			ref := archiveSnapshotCommitRef(repo)
			if ref == "" {
				return fmt.Errorf("preserve reference %s: missing archived commit reference", repo.Name)
			}
			if repo.ReferenceRevision != "" && repo.HeadRevision != repo.ReferenceRevision {
				if _, err := git(repo.Source, "merge-base", "--is-ancestor", ref, mergeTarget(repo.Source)); err != nil {
					return fmt.Errorf("preserve reference %s: archived detached commit %s is not confirmed merged", repo.Name, shortCommit(repo.HeadRevision))
				}
			}
			if count, err := git(repo.Source, "rev-list", "--count", ref, "--not", "--branches", "--remotes"); err != nil || strings.TrimSpace(count) != "0" {
				return fmt.Errorf("preserve reference %s: archived detached commit is not reachable from any branch or remote", repo.Name)
			}
			continue
		}
		if _, err := os.Lstat(repo.Path); os.IsNotExist(err) {
			continue
		}
		if !pathInside(repo.Path, sessionStorageRoot(s)) || samePath(repo.Path, sessionStorageRoot(s)) {
			return fmt.Errorf("reference %s is outside its environment", repo.Path)
		}
		if err := checkReferenceDisposable(repo, true); err != nil {
			return fmt.Errorf("preserve reference %s: %w", strings.TrimSpace(repo.Path), err)
		}
	}
	return nil
}

func shortCommit(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func guardDetachedStray(orphan strayWorktree) error {
	// safety: an interrupted add never finished checkout, so it holds no work to preserve.
	if _, interrupted := interruptedAdd(orphan.Path); interrupted {
		return nil
	}
	branch, err := git(orphan.Path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err == nil && branch != "" {
		return nil
	}
	reference := RepositoryState{Name: filepath.Base(orphan.Path), Path: orphan.Path, Source: orphan.Source}
	if err := referenceDisposable(reference); err != nil {
		return fmt.Errorf("preserve detached unrecorded worktree: %w", err)
	}
	if _, err := git(orphan.Path, "merge-base", "--is-ancestor", "HEAD", mergeTarget(orphan.Source)); err != nil {
		return fmt.Errorf("preserve detached unrecorded worktree %s: HEAD is not confirmed merged", orphan.Path)
	}
	return nil
}

func resolveReferenceBase(source, base string) string {
	base = strings.TrimSpace(base)
	if base == "" {
		base = defaultBranch(source)
	}
	if strings.HasPrefix(base, "origin/") || strings.HasPrefix(base, "refs/") {
		return base
	}
	if _, err := git(source, "show-ref", "--verify", "refs/remotes/origin/"+base); err == nil {
		return "origin/" + base
	}
	return base
}
