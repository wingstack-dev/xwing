package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DeleteWorktree describes local work that permanent deletion would remove.
type DeleteWorktree struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Dirty     bool   `json:"dirty"`
	Untracked bool   `json:"untracked"`
	Ignored   bool   `json:"ignored"`
	// Orphaned describes what deletion loses when the worktree's repository is
	// gone, so no git check can run in it.
	Orphaned string `json:"orphaned,omitempty"`
	// fingerprint identifies the orphaned worktree's contents for approval.
	fingerprint string
}

// DeleteReport records the deletion preview and completed filesystem steps.
type DeleteReport struct {
	ID               string           `json:"id"`
	Number           int              `json:"number"`
	Name             string           `json:"name"`
	Status           string           `json:"status"`
	Root             string           `json:"root"`
	Worktrees        []DeleteWorktree `json:"worktrees"`
	Blockers         []string         `json:"blockers"`
	Holds            []Hold           `json:"holds"`
	RetainedPaths    []string         `json:"retained_paths"`
	RemovedWorktrees []string         `json:"removed_worktrees"`
	Deleted          bool             `json:"deleted"`
}

// InspectDeleteSession resolves active and archived identities without
// migration. An unreadable manifest fails a name, ticket or number lookup,
// which it could make ambiguous, and an exact id: lookup only when it could
// be that ID.
func InspectDeleteSession(ref string) (Session, error) {
	active, err := InspectSessions()
	var archived []Session
	if err == nil {
		archived, err = ListArchived()
	}
	if id, exact := strings.CutPrefix(strings.TrimSpace(ref), "id:"); err != nil && exact {
		var unreadable []Unreadable
		active, archived, unreadable, err = ScanEnvironments()
		for _, entry := range unreadable {
			return Session{}, fmt.Errorf("cannot tell whether %s is environment %s: %s", entry.Path, id, entry.Reason)
		}
	}
	if err != nil {
		return Session{}, err
	}
	ref = strings.TrimSpace(ref)
	id, exact := strings.CutPrefix(ref, "id:")
	var matches []Session
	for _, s := range append(active, archived...) {
		if exact && id == s.ID || !exact && ref != "" && (ref == s.ID || ref == s.Name || ref == s.Ticket || strings.TrimPrefix(ref, "#") == strconv.Itoa(s.Number)) {
			matches = append(matches, s)
		}
	}
	if len(matches) != 1 {
		return Session{}, fmt.Errorf("environment reference %q matched %d environments; use id:<immutable-id>", ref, len(matches))
	}
	return matches[0], nil
}

// deleteScope names what a deletion may lose. work is uncommitted, untracked
// and unrecognized ignored data, and with it every worktree whose repository is
// gone; orphans maps each orphaned worktree a caller approved to the
// fingerprint of the contents it was shown, which must still match when it is
// removed.
type deleteScope struct {
	work    bool
	orphans map[string]string
}

func discardScope(work bool) deleteScope { return deleteScope{work: work} }

func (s deleteScope) allowsOrphan(path, fingerprint string) bool {
	approved, ok := s.orphans[path]
	return s.work || ok && fingerprint != "" && approved == fingerprint
}

func approvedOrphans(orphans []OrphanedWorktree) deleteScope {
	scope := deleteScope{orphans: map[string]string{}}
	for _, o := range orphans {
		scope.orphans[o.Path] = o.Fingerprint
	}
	return scope
}

// PreviewDelete inspects work and containment without changing environment state.
func PreviewDelete(ref string, discardWork bool) (DeleteReport, error) {
	return previewDeleteRef(ref, discardScope(discardWork))
}

// PreviewOrphanedDelete previews a deletion that discards the approved
// worktrees whose repository is gone, while their loss is unchanged, and keeps
// every other guard.
func PreviewOrphanedDelete(ref string, approved []OrphanedWorktree) (DeleteReport, error) {
	return previewDeleteRef(ref, approvedOrphans(approved))
}

func previewDeleteRef(ref string, scope deleteScope) (DeleteReport, error) {
	s, err := InspectDeleteSession(ref)
	if err != nil {
		return DeleteReport{}, err
	}
	return previewHeldDelete(s, scope), nil
}

// previewHeldDelete adds external holds to the deletion preview. Automatic
// lifecycle assessment reports holds itself under their own blocker code.
func previewHeldDelete(s Session, scope deleteScope) DeleteReport {
	r := previewDelete(s, scope)
	holds, blockers := holdBlockers(s.ID)
	r.Holds = append(r.Holds, holds...)
	r.Blockers = append(blockers, r.Blockers...)
	return r
}

func previewDelete(s Session, scope deleteScope) DeleteReport {
	discard := scope.work
	root := sessionStorageRoot(s)
	r := DeleteReport{ID: s.ID, Number: s.Number, Name: s.Name, Status: s.Status, Root: root, Worktrees: []DeleteWorktree{}, Blockers: []string{}, Holds: []Hold{}, RetainedPaths: []string{}, RemovedWorktrees: []string{}}
	block := func(err error) {
		if err != nil {
			r.Blockers = append(r.Blockers, err.Error())
		}
	}
	if err := validateDeleteRoot(s, root); err != nil {
		block(err)
		return r
	}
	// safety: an unmigrated archive directory under archives/<id> alongside another root
	// is a second copy, so the ID does not name one environment.
	if legacyArchive := filepath.Join(legacyArchivesDir(), s.ID); legacyArchive != root {
		if _, err := os.Lstat(legacyArchive); !os.IsNotExist(err) {
			block(fmt.Errorf("environment %s also has an unmigrated archive directory %s; resolve or migrate it first", s.ID, legacyArchive))
		}
	}
	r.RetainedPaths = append(r.RetainedPaths, filepath.Join(ApplicationRunsRoot(), s.ID), filepath.Join(Home(), "candidates", s.ID))
	_, linkErr := deleteIDLink(s, root)
	block(linkErr)
	_, contentsErr := guardDeleteContents(s, root)
	block(contentsErr)
	for _, repo := range sessionWorktrees(s) {
		w := DeleteWorktree{Name: repo.Name, Path: repo.Path}
		r.RetainedPaths = append(r.RetainedPaths, repo.Source)
		if err := deleteContained(root, repo.Path, true); err != nil {
			block(err)
			r.Worktrees = append(r.Worktrees, w)
			continue
		}
		if repo.State != "" {
			block(deleteContained(root, repo.State, true))
			if filepath.Dir(repo.State) != filepath.Join(root, ".state") && filepath.Dir(repo.State) != filepath.Join(root, "state") {
				block(fmt.Errorf("%s has an unrecognized state directory", repo.Name))
			}
			for _, worktree := range sessionWorktrees(s) {
				if samePath(repo.State, worktree.Path) || pathInside(repo.State, worktree.Path) || pathInside(worktree.Path, repo.State) {
					block(fmt.Errorf("%s state overlaps a worktree", repo.Name))
				}
			}
		}
		if !filepath.IsAbs(repo.Source) || pathInside(repo.Source, root) || samePath(repo.Source, root) {
			block(fmt.Errorf("%s has unsafe source path", repo.Name))
			r.Worktrees = append(r.Worktrees, w)
			continue
		}
		if repo.ArchiveSnapshot {
			w.Dirty = repo.ArchiveDirty
			if _, err := os.Stat(repo.Source); os.IsNotExist(err) {
				w.Orphaned, w.fingerprint = orphanSnapshotState(root, repo, scope.orphans != nil)
				if !scope.allowsOrphan(repo.Path, w.fingerprint) {
					block(fmt.Errorf("%s; preserve them or use --discard-work to discard them", w.Orphaned))
				}
			} else if err != nil {
				// safety: an uninspectable source can be neither checked for the
				// archived commits nor told apart from a missing one.
				block(fmt.Errorf("inspect %s source %s: %w", repo.Name, repo.Source, err))
			}
			if !discard && repo.ArchiveDirty {
				block(fmt.Errorf("%s has uncommitted or untracked work in its archive snapshot; restore it or use --discard-work to discard it", repo.Name))
			}
			r.Worktrees = append(r.Worktrees, w)
			continue
		}
		if _, err := os.Lstat(repo.Path); os.IsNotExist(err) {
			r.Worktrees = append(r.Worktrees, w)
			continue
		}
		if orphanedCheckout(repo.Path) {
			w.Orphaned, w.fingerprint = orphanState(repo, scope.orphans != nil)
			if !scope.allowsOrphan(repo.Path, w.fingerprint) {
				block(fmt.Errorf("%s; preserve them or use --discard-work to discard them", w.Orphaned))
			}
			r.Worktrees = append(r.Worktrees, w)
			continue
		}
		source, err := mainCheckout(repo.Path)
		if err != nil {
			block(fmt.Errorf("inspect %s ownership: %w", repo.Name, err))
			r.Worktrees = append(r.Worktrees, w)
			continue
		}
		if samePath(source, repo.Path) || !samePath(source, repo.Source) || pathInside(source, root) {
			block(fmt.Errorf("%s has unsafe source ownership", repo.Name))
			r.Worktrees = append(r.Worktrees, w)
			continue
		}
		status, err := git(repo.Path, "--no-optional-locks", "status", "--porcelain", "--untracked-files=all")
		block(err)
		for _, line := range strings.Split(status, "\n") {
			if strings.HasPrefix(line, "??") {
				w.Untracked = true
			} else if line != "" {
				w.Dirty = true
			}
		}
		ignored, err := git(repo.Path, "ls-files", "--others", "--ignored", "--exclude-standard")
		block(err)
		w.Ignored = ignored != ""
		if !discard {
			if w.Dirty || w.Untracked {
				block(fmt.Errorf("%s has uncommitted or untracked work: %s; preserve it or use --discard-work to discard it", repo.Name, strings.ReplaceAll(status, "\n", ", ")))
			}
			block(archiveDisposableFiles(repo))
		}
		r.Worktrees = append(r.Worktrees, w)
	}
	for _, repo := range s.Repositories {
		if repo.ArchiveSnapshot {
			if repo.ArchiveRef != "" {
				if _, err := os.Stat(repo.Source); err == nil {
					if repo.Branch == "" {
						block(fmt.Errorf("%s has a detached HEAD; attach its commits to a branch before deletion", repo.Name))
					} else if _, err := git(repo.Source, "merge-base", "--is-ancestor", repo.ArchiveRef, "refs/heads/"+repo.Branch); err != nil {
						block(fmt.Errorf("%s has archived commits no longer reachable from branch %s; restore and attach them to a branch before deletion", repo.Name, repo.Branch))
					}
				}
			}
			continue
		}
		if _, err := os.Lstat(repo.Path); os.IsNotExist(err) {
			continue
		}
		if err := deleteContained(root, repo.Path, false); err != nil || orphanedCheckout(repo.Path) {
			continue
		}
		if _, err := git(repo.Path, "symbolic-ref", "--quiet", "HEAD"); err != nil {
			block(fmt.Errorf("%s has a detached HEAD; attach its commits to a branch before deletion", repo.Name))
		}
	}
	block(guardReferenceRemoval(s))
	return r
}

func validateDeleteRoot(s Session, root string) error {
	if s.ID == "" || s.ID == "." || s.ID == ".." || filepath.Base(s.ID) != s.ID || s.Number < 1 {
		return fmt.Errorf("invalid environment identity")
	}
	if filepath.Base(root) != s.ID && filepath.Base(root) != strconv.Itoa(s.Number) {
		return fmt.Errorf("environment root does not match its identity")
	}
	valid := false
	for _, base := range []string{SessionsRoot(), filepath.Join(Home(), "sessions")} {
		if filepath.Dir(root) == filepath.Clean(base) {
			valid = true
		}
	}
	if !valid {
		return fmt.Errorf("environment root %s is outside managed storage", root)
	}
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if canonical != abs {
		return fmt.Errorf("environment root %s traverses a symlink", root)
	}
	persisted, err := loadSessionAt(root)
	if err != nil {
		return err
	}
	if persisted.ID != s.ID || persisted.Number != s.Number {
		return fmt.Errorf("environment root identity mismatch")
	}
	return nil
}

func deleteContained(root, path string, missing bool) error {
	if !filepath.IsAbs(path) || path == root || !pathInside(path, root) {
		return fmt.Errorf("path %s is outside its environment", path)
	}
	probe := filepath.Clean(path)
	for {
		info, err := os.Lstat(probe)
		if os.IsNotExist(err) && missing {
			probe = filepath.Dir(probe)
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("path %s traverses a symlink", path)
		}
		if probe == root {
			break
		}
		probe = filepath.Dir(probe)
	}
	return nil
}

// DeleteSession permanently removes a guarded workspace and its archive record.
// Git branches and state outside the environment root remain available.
func DeleteSession(ref, confirmID string, discardWork bool) (DeleteReport, error) {
	s, err := InspectDeleteSession(ref)
	if err != nil {
		return DeleteReport{}, err
	}
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		return DeleteReport{}, err
	}
	defer release()
	return deleteSessionLocked(s.ID, confirmID, discardScope(discardWork))
}

func deleteSessionLocked(id, confirmID string, scope deleteScope) (DeleteReport, error) {
	discardWork := scope.work
	s, err := InspectDeleteSession("id:" + id)
	if err != nil {
		return DeleteReport{}, err
	}
	report := previewHeldDelete(s, scope)
	if confirmID != s.ID {
		return report, fmt.Errorf("permanent deletion requires --confirm %s", s.ID)
	}
	if len(report.Blockers) > 0 {
		return report, fmt.Errorf("deletion blocked: %s", strings.Join(report.Blockers, "; "))
	}
	releaseCandidates, err := guardCandidateLifecycle(s)
	if err != nil {
		return report, err
	}
	defer releaseCandidates()
	for _, repo := range sessionWorktrees(s) {
		if _, err := os.Lstat(repo.Path); os.IsNotExist(err) {
			report.RemovedWorktrees = append(report.RemovedWorktrees, repo.Path)
			continue
		}
		if err := deleteContained(report.Root, repo.Path, false); err != nil {
			return report, err
		}
		if orphanedCheckout(repo.Path) {
			if _, fingerprint := orphanState(repo, !scope.work); !scope.allowsOrphan(repo.Path, fingerprint) {
				return report, fmt.Errorf("%s changed after its deletion was approved; preview again", repo.Name)
			}
			// safety: git has nothing left to unregister, so only the directory remains.
			if err := os.RemoveAll(repo.Path); err != nil {
				return report, fmt.Errorf("delete orphaned checkout %s: %w", repo.Path, err)
			}
			report.RemovedWorktrees = append(report.RemovedWorktrees, repo.Path)
			continue
		}
		if err := removeWorktree(repo.Source, repo.Path, discardWork); err != nil {
			return report, err
		}
		report.RemovedWorktrees = append(report.RemovedWorktrees, repo.Path)
	}
	if err := removeSessionEvidence(s.ID); err != nil {
		return report, fmt.Errorf("remove session evidence %s: %w", SessionEvidencePath(s.ID), err)
	}
	var refErrs []error
	for _, repo := range sessionWorktrees(s) {
		if err := deleteArchiveRef(repo.Source, repo.ArchiveRef); err != nil {
			refErrs = append(refErrs, fmt.Errorf("remove archive ref %s: %w", repo.ArchiveRef, err))
		}
	}
	if err := errors.Join(refErrs...); err != nil {
		return report, err
	}
	if err := removeDeleteRoot(s, report.Root); err != nil {
		return report, err
	}
	report.Deleted = true
	report.Status = "deleted"
	return report, nil
}

func removeDeleteRoot(s Session, root string) error {
	if err := validateDeleteRoot(s, root); err != nil {
		return err
	}
	extra, err := guardDeleteContents(s, root)
	if err != nil {
		return err
	}
	link, err := deleteIDLink(s, root)
	if err != nil {
		return err
	}
	if err := removeManagedEnvSymlink(root, EnvEvidenceLinkName, SessionEvidencePath(s.ID)); err != nil {
		return err
	}
	scratchRoot := filepath.Join(root, EnvScratchDirName)
	owned := []string{filepath.Join(root, generatedStateDir), filepath.Join(root, ".exchange"), scratchRoot}
	if hasOwnedArchiveSnapshots(s, root) {
		owned = append(owned, filepath.Join(root, archiveSnapshotsDir))
	}
	for _, name := range extra {
		owned = append(owned, filepath.Join(root, name))
	}
	for _, repo := range sessionWorktrees(s) {
		if repo.State != "" {
			owned = append(owned, repo.State)
		}
	}
	for _, path := range owned {
		if err := deleteContained(root, path, true); err != nil {
			return err
		}
		if path == scratchRoot {
			if err := removeScratchTree(path); err != nil {
				return err
			}
		} else if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	for _, name := range []string{".state", "worktrees"} {
		if err := os.Remove(filepath.Join(root, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if _, err := guardDeleteContents(s, root); err != nil {
		return err
	}
	// safety: keep identity available until every potentially nonempty directory is gone.
	for _, name := range []string{"environment.json", ".xwing"} {
		if err := os.Remove(filepath.Join(root, name)); err != nil && !os.IsNotExist(err) {
			return errors.Join(err, writeSessionManifest(s, root))
		}
	}
	if link != "" {
		current, err := deleteIDLink(s, root)
		if err != nil || current != link {
			return errors.Join(fmt.Errorf("environment identity link changed"), err, writeSessionManifest(s, root))
		}
		if err := os.Remove(link); err != nil {
			return errors.Join(err, writeSessionManifest(s, root))
		}
	}
	if err := os.Remove(root); err != nil {
		restoreErr := writeSessionManifest(s, root)
		if link != "" {
			restoreErr = errors.Join(restoreErr, ensureSessionIDLink(s.ID, root))
		}
		return errors.Join(err, restoreErr)
	}
	return nil
}

func deleteIDLink(s Session, root string) (string, error) {
	link := filepath.Join(sessionIDsRoot(), s.ID)
	target, err := os.Readlink(link)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	canonical, err := filepath.EvalSymlinks(sessionIDsRoot())
	if err != nil {
		return "", err
	}
	if canonical != sessionIDsRoot() {
		return "", fmt.Errorf("identity index traverses a symlink")
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(sessionIDsRoot(), target)
	}
	if filepath.Clean(target) != root {
		return "", fmt.Errorf("identity link points outside selected environment")
	}
	return link, nil
}
