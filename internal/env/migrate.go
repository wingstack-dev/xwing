package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// MigrationAction describes one storage item migrated or skipped by MigrateStorage.
type MigrationAction struct {
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to,omitempty"`
	Note string `json:"note,omitempty"`
}

// MigrationReport summarizes one pass of MigrateStorage.
type MigrationReport struct {
	DryRun   bool              `json:"dry_run"`
	Actions  []MigrationAction `json:"actions"`
	Skipped  []MigrationAction `json:"skipped,omitempty"`
	Warnings []string          `json:"warnings,omitempty"`
	Migrated int               `json:"migrated"`
}

type plannedArchive struct {
	session    Session
	archiveDir string
	dest       string
	number     int
}

func legacyArchivesDir() string { return filepath.Join(Home(), "archives") }

// MigrateStorage migrates legacy Xwing storage layouts in one idempotent pass:
// ~/.xwing/archives/<id> into in-place ~/.xwing/envs/<number>, flat
// ~/.xwing/evidence/<id> into ~/.xwing/evidence/envs/<id>, ~/evidence/<project>
// into ~/.xwing/evidence/projects/<project> when XWING_HOME is ~/.xwing, and
// legacy .scratch symlinks into real <env>/.scratch directories.
func MigrateStorage(dryRun bool) (MigrationReport, error) {
	report := MigrationReport{DryRun: dryRun, Actions: []MigrationAction{}}
	if dryRun {
		if err := planLegacyWorktrees(&report); err != nil {
			return report, err
		}
	} else {
		if err := migrateLegacy(); err != nil {
			return report, err
		}
		release, err := acquireLock("sessions.index")
		if err != nil {
			return report, err
		}
		defer release()
	}

	plannedArchives, err := migrateLegacyArchives(&report, dryRun)
	if err != nil {
		return report, err
	}
	skippedEvidence, err := migrateFlatEnvEvidence(&report, dryRun)
	if err != nil {
		return report, err
	}
	if err := migrateHomeProjectEvidence(&report, dryRun); err != nil {
		return report, err
	}
	if err := migrateEnvLinksAndScratch(&report, dryRun, plannedArchives, skippedEvidence); err != nil {
		return report, err
	}
	return report, nil
}

func planLegacyWorktrees(report *MigrationReport) error {
	active, archived, _, err := scanEnvRoots()
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, s := range append(active, archived...) {
		for _, repo := range sessionWorktrees(s) {
			known[canonicalPath(repo.Path)] = true
		}
	}
	entries, err := scanLegacyEntries()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if known[canonicalPath(entry.Path)] {
			continue
		}
		report.Actions = append(report.Actions, MigrationAction{Kind: "legacy-worktree", From: entry.Path})
	}
	return nil
}

func ensureManagedDir(dir string) error {
	if _, err := mkdirContained(Home(), relParts(Home(), dir), 0o755); err != nil {
		return err
	}
	return nil
}

func validateManagedParent(dir string) error {
	if _, err := os.Lstat(dir); os.IsNotExist(err) {
		return validatePlainExistingPath(Home(), filepath.Dir(dir))
	}
	return validatePlainExistingPath(Home(), dir)
}

func relParts(base, target string) []string {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return nil
	}
	return strings.Split(rel, string(filepath.Separator))
}

func persistSequenceAtLeast(minVal int) error {
	if minVal <= 0 {
		return nil
	}
	sequencePath := filepath.Join(Home(), "environment-sequence")
	current := 0
	if data, err := os.ReadFile(sequencePath); err == nil {
		if parsed, parseErr := strconv.Atoi(strings.TrimSpace(string(data))); parseErr == nil {
			current = parsed
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if current >= minVal {
		return nil
	}
	if err := os.MkdirAll(Home(), 0o755); err != nil {
		return err
	}
	return os.WriteFile(sequencePath, []byte(strconv.Itoa(minVal)+"\n"), 0o644)
}

func migrateLegacyArchives(report *MigrationReport, dryRun bool) ([]plannedArchive, error) {
	root := legacyArchivesDir()
	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		report.Skipped = append(report.Skipped, MigrationAction{Kind: "archive", From: root, Note: "archives root is not a plain directory"})
		return nil, nil
	}
	if err := validateManagedParent(SessionsRoot()); err != nil {
		return nil, fmt.Errorf("validate environments root: %w", err)
	}
	if err := validateManagedParent(sessionIDsRoot()); err != nil {
		return nil, fmt.Errorf("validate identity index root: %w", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	active, inPlaceArchived, _, err := scanEnvRoots()
	if err != nil {
		return nil, err
	}
	existingIDs := map[string]string{}
	usedNumbers := map[int]bool{}
	maxNumber := 0
	for _, s := range append(active, inPlaceArchived...) {
		existingIDs[s.ID] = SessionStoragePath(s)
		if s.Number > 0 {
			usedNumbers[s.Number] = true
			if s.Number > maxNumber {
				maxNumber = s.Number
			}
		}
	}
	if seqData, seqErr := os.ReadFile(filepath.Join(Home(), "environment-sequence")); seqErr == nil {
		if stored, parseErr := strconv.Atoi(strings.TrimSpace(string(seqData))); parseErr == nil && stored > maxNumber {
			maxNumber = stored
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var planned []plannedArchive
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		archiveDir := filepath.Join(root, entry.Name())
		entryInfo, lstatErr := os.Lstat(archiveDir)
		if lstatErr != nil || entryInfo.Mode()&os.ModeSymlink != 0 {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "archive", From: archiveDir, Note: "entry is a symlink or unreadable"})
			continue
		}
		s, loadErr := loadSessionAt(archiveDir)
		if loadErr != nil {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "archive", From: archiveDir, Note: loadErr.Error()})
			continue
		}
		if s.ID != entry.Name() {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "archive", From: archiveDir, Note: fmt.Sprintf("manifest ID %q does not match directory", s.ID)})
			continue
		}
		if existing, ok := existingIDs[s.ID]; ok {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "archive", From: archiveDir, To: existing, Note: "environment already exists under envs"})
			continue
		}
		if err := validateLegacyArchiveWorktrees(archiveDir, s); err != nil {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "archive", From: archiveDir, Note: err.Error()})
			continue
		}
		number := s.Number
		if number <= 0 || usedNumbers[number] {
			maxNumber++
			number = maxNumber
		} else if number > maxNumber {
			maxNumber = number
		}
		dest := filepath.Join(SessionsRoot(), strconv.Itoa(number))
		if _, statErr := os.Lstat(dest); statErr == nil {
			for {
				maxNumber++
				number = maxNumber
				dest = filepath.Join(SessionsRoot(), strconv.Itoa(number))
				if _, probeErr := os.Lstat(dest); os.IsNotExist(probeErr) {
					break
				}
			}
		} else if !os.IsNotExist(statErr) {
			return nil, statErr
		}
		usedNumbers[number] = true
		existingIDs[s.ID] = dest
		action := MigrationAction{Kind: "archive", From: archiveDir, To: dest}
		if dryRun {
			report.Actions = append(report.Actions, action)
			planned = append(planned, plannedArchive{session: s, archiveDir: archiveDir, dest: dest, number: number})
			continue
		}
		releaseSession, lockErr := acquireSessionLock(s.ID)
		if lockErr != nil {
			return nil, lockErr
		}
		moveErr := moveLegacyArchiveInPlace(archiveDir, dest, number, s)
		releaseSession()
		if moveErr != nil {
			return nil, moveErr
		}
		report.Actions = append(report.Actions, action)
		report.Migrated++
	}
	if !dryRun {
		if rmErr := os.Remove(root); rmErr != nil && !os.IsNotExist(rmErr) {
			if remaining, readErr := os.ReadDir(root); readErr == nil && len(remaining) > 0 {
				report.Warnings = append(report.Warnings, fmt.Sprintf("retained non-empty %s (%d entries)", root, len(remaining)))
			}
		}
	}
	return planned, nil
}

func validateLegacyArchiveWorktrees(archiveDir string, s Session) error {
	oldCanonical := canonicalPath(archiveDir)
	for _, repo := range sessionWorktrees(s) {
		if repo.ArchiveSnapshot {
			continue
		}
		rel, ok := relUnderBase(archiveDir, oldCanonical, repo.Path)
		if !ok {
			continue
		}
		candidate := filepath.Join(archiveDir, rel)
		if err := deleteContained(archiveDir, candidate, true); err != nil {
			return fmt.Errorf("unsafe worktree path %s: %w", repo.Name, err)
		}
		info, err := os.Lstat(candidate)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("worktree %s at %s is not a plain directory", repo.Name, candidate)
		}
		if !orphanedCheckout(candidate) {
			source, err := mainCheckout(candidate)
			if err != nil {
				return fmt.Errorf("inspect worktree %s ownership: %w", repo.Name, err)
			}
			if samePath(source, candidate) || !samePath(source, repo.Source) {
				return fmt.Errorf("worktree %s ownership mismatch", repo.Name)
			}
		}
	}
	return nil
}

func relUnderBase(base, canonicalBase, target string) (string, bool) {
	if rel, err := filepath.Rel(base, target); err == nil && filepath.IsLocal(rel) && rel != "." {
		return rel, true
	}
	if rel, err := filepath.Rel(canonicalBase, target); err == nil && filepath.IsLocal(rel) && rel != "." {
		return rel, true
	}
	return "", false
}

func replaceSymlinkAtomic(linkPath, target string) error {
	parent := filepath.Dir(linkPath)
	tmp := filepath.Join(parent, "."+filepath.Base(linkPath)+".migrate.tmp")
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, linkPath); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func moveLegacyArchiveInPlace(archiveDir, dest string, number int, s Session) error {
	if err := ensureManagedDir(SessionsRoot()); err != nil {
		return err
	}
	if err := ensureManagedDir(sessionIDsRoot()); err != nil {
		return err
	}
	idLink := filepath.Join(sessionIDsRoot(), s.ID)
	var hadPrevLink bool
	var prevLinkTarget string
	if info, statErr := os.Lstat(idLink); statErr == nil {
		if info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("identity index entry %s is not a symlink", idLink)
		}
		cur, readErr := os.Readlink(idLink)
		if readErr != nil {
			return readErr
		}
		hadPrevLink = true
		prevLinkTarget = cur
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	// safety: reserve the number on disk before publishing dest so an interrupted
	// batch cannot let a later env create allocate the same directory and overwrite it.
	if err := persistSequenceAtLeast(number); err != nil {
		return fmt.Errorf("reserve environment number %d: %w", number, err)
	}
	oldCanonical := canonicalPath(archiveDir)
	if err := os.Rename(archiveDir, dest); err != nil {
		return fmt.Errorf("migrate archive %s to %s: %w", archiveDir, dest, err)
	}
	type repairedWorktree struct {
		source string
		oldLoc string
	}
	var repaired []repairedWorktree
	rollback := func(cause error) error {
		failures := []error{cause}
		if hadPrevLink {
			if err := replaceSymlinkAtomic(idLink, prevLinkTarget); err != nil {
				failures = append(failures, fmt.Errorf("restore identity link %s: %w", idLink, err))
			}
		} else if err := os.Remove(idLink); err != nil && !os.IsNotExist(err) {
			failures = append(failures, fmt.Errorf("remove identity link %s: %w", idLink, err))
		}
		if err := os.Rename(dest, archiveDir); err != nil {
			failures = append(failures, fmt.Errorf("rollback archive move %s -> %s: %w", dest, archiveDir, err))
			return errors.Join(failures...)
		}
		for i := len(repaired) - 1; i >= 0; i-- {
			if _, err := git(repaired[i].source, "worktree", "repair", repaired[i].oldLoc); err != nil {
				failures = append(failures, fmt.Errorf("rollback worktree repair %s: %w", repaired[i].oldLoc, err))
			}
		}
		return errors.Join(failures...)
	}

	relLink, err := filepath.Rel(sessionIDsRoot(), dest)
	if err != nil {
		return rollback(err)
	}
	if err := replaceSymlinkAtomic(idLink, relLink); err != nil {
		return rollback(fmt.Errorf("update identity link for migrated archive %s: %w", s.ID, err))
	}
	rewriteRepo := func(repo *RepositoryState) error {
		if rel, ok := relUnderBase(archiveDir, oldCanonical, repo.Path); ok {
			oldLoc := filepath.Join(archiveDir, rel)
			repo.Path = filepath.Join(dest, rel)
			if !repo.ArchiveSnapshot {
				info, statErr := os.Lstat(repo.Path)
				if statErr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 && !orphanedCheckout(repo.Path) {
					if _, repairErr := git(repo.Source, "worktree", "repair", repo.Path); repairErr != nil {
						return fmt.Errorf("repair migrated worktree %s: %w", repo.Path, repairErr)
					}
					repaired = append(repaired, repairedWorktree{source: repo.Source, oldLoc: oldLoc})
				}
			}
		}
		if repo.State != "" {
			if rel, ok := relUnderBase(archiveDir, oldCanonical, repo.State); ok {
				repo.State = filepath.Join(dest, rel)
			}
		}
		return nil
	}
	for i := range s.Repositories {
		if err := rewriteRepo(&s.Repositories[i]); err != nil {
			return rollback(err)
		}
	}
	for i := range s.References {
		if err := rewriteRepo(&s.References[i]); err != nil {
			return rollback(err)
		}
	}
	s.Number = number
	s.Status = "archived"
	s.Path = dest
	s.ExchangePath = filepath.Join(dest, ".exchange")
	s.EvidencePath = SessionEvidencePath(s.ID)
	s.ScratchPath = filepath.Join(dest, EnvScratchDirName)
	defaultLastEntered(&s)
	defaultArchivedAt(&s)
	if err := writeSessionManifest(s, dest); err != nil {
		return rollback(fmt.Errorf("write migrated manifest %s: %w", dest, err))
	}
	return nil
}

func migrateFlatEnvEvidence(report *MigrationReport, dryRun bool) (map[string]bool, error) {
	skipped := map[string]bool{}
	root := EvidenceRoot()
	info, err := os.Lstat(root)
	if os.IsNotExist(err) {
		return skipped, nil
	}
	if err != nil {
		return skipped, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		report.Skipped = append(report.Skipped, MigrationAction{Kind: "env-evidence", From: root, Note: "evidence root is not a plain directory"})
		return skipped, nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return skipped, err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		name := entry.Name()
		if name == "envs" || name == "projects" {
			continue
		}
		from := filepath.Join(root, name)
		entryInfo, lstatErr := os.Lstat(from)
		if lstatErr != nil || entryInfo.Mode()&os.ModeSymlink != 0 || !entryInfo.IsDir() {
			continue
		}
		if validEvidenceSessionID(name) != nil {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "env-evidence", From: from, Note: "invalid environment evidence ID"})
			skipped[name] = true
			continue
		}
		to := SessionEvidencePath(name)
		if _, statErr := os.Lstat(to); statErr == nil {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "env-evidence", From: from, To: to, Note: "destination already exists"})
			skipped[name] = true
			continue
		} else if !os.IsNotExist(statErr) {
			return skipped, statErr
		}
		action := MigrationAction{Kind: "env-evidence", From: from, To: to}
		if dryRun {
			report.Actions = append(report.Actions, action)
			continue
		}
		if _, err := mkdirContained(EnvEvidenceRoot(), nil, 0o755); err != nil {
			return skipped, err
		}
		if err := os.Rename(from, to); err != nil {
			return skipped, fmt.Errorf("migrate evidence %s to %s: %w", from, to, err)
		}
		report.Actions = append(report.Actions, action)
		report.Migrated++
	}
	return skipped, nil
}

func migrateHomeProjectEvidence(report *MigrationReport, dryRun bool) error {
	userHome, err := os.UserHomeDir()
	if err != nil || userHome == "" {
		return nil
	}
	if filepath.Clean(Home()) != filepath.Clean(filepath.Join(userHome, ".xwing")) {
		return nil
	}
	legacyRoot := filepath.Join(userHome, "evidence")
	info, err := os.Lstat(legacyRoot)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		report.Skipped = append(report.Skipped, MigrationAction{Kind: "project-evidence", From: legacyRoot, Note: "legacy ~/evidence is a symlink or not a directory"})
		return nil
	}
	entries, err := os.ReadDir(legacyRoot)
	if err != nil {
		return err
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		name := entry.Name()
		from := filepath.Join(legacyRoot, name)
		entryInfo, lstatErr := os.Lstat(from)
		if lstatErr != nil || entryInfo.Mode()&os.ModeSymlink != 0 {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "project-evidence", From: from, Note: "entry is a symlink or unreadable"})
			continue
		}
		if err := validEvidenceSegment(name); err != nil {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "project-evidence", From: from, Note: err.Error()})
			continue
		}
		to := filepath.Join(ProjectEvidenceRoot(), name)
		if _, statErr := os.Lstat(to); statErr == nil {
			report.Skipped = append(report.Skipped, MigrationAction{Kind: "project-evidence", From: from, To: to, Note: "destination already exists"})
			continue
		} else if !os.IsNotExist(statErr) {
			return statErr
		}
		action := MigrationAction{Kind: "project-evidence", From: from, To: to}
		if dryRun {
			report.Actions = append(report.Actions, action)
			continue
		}
		if _, err := mkdirContained(ProjectEvidenceRoot(), nil, 0o755); err != nil {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return fmt.Errorf("migrate project evidence %s to %s: %w", from, to, err)
		}
		report.Actions = append(report.Actions, action)
		report.Migrated++
	}
	if !dryRun {
		if rmErr := os.Remove(legacyRoot); rmErr != nil && !os.IsNotExist(rmErr) {
			if remaining, readErr := os.ReadDir(legacyRoot); readErr == nil && len(remaining) > 0 {
				report.Warnings = append(report.Warnings, fmt.Sprintf("retained non-empty %s (%d entries)", legacyRoot, len(remaining)))
			}
		}
	}
	return nil
}

func migrateEnvLinksAndScratch(report *MigrationReport, dryRun bool, plannedArchives []plannedArchive, skippedEvidence map[string]bool) error {
	active, archived, _, err := scanEnvRoots()
	if err != nil {
		return err
	}
	type envTarget struct {
		id         string
		inspectDir string
		finalDir   string
	}
	var targets []envTarget
	for _, s := range append(active, archived...) {
		root := SessionStoragePath(s)
		targets = append(targets, envTarget{id: s.ID, inspectDir: root, finalDir: root})
	}
	if dryRun {
		for _, p := range plannedArchives {
			targets = append(targets, envTarget{id: p.session.ID, inspectDir: p.archiveDir, finalDir: p.dest})
		}
	}
	legacyScratchEnvs := filepath.Join(ScratchRoot(), "envs")
	for _, target := range targets {
		evLink := filepath.Join(target.inspectDir, EnvEvidenceLinkName)
		if info, statErr := os.Lstat(evLink); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
			if cur, readErr := os.Readlink(evLink); readErr == nil {
				resolved := resolveSymlinkTarget(target.inspectDir, cur)
				flatTarget := filepath.Join(EvidenceRoot(), target.id)
				wantTarget := SessionEvidencePath(target.id)
				if !matchesAllowedTarget(resolved, wantTarget) && matchesAllowedTarget(resolved, flatTarget) {
					_, flatExistsErr := os.Lstat(flatTarget)
					flatStillPresent := skippedEvidence[target.id] || (!dryRun && flatExistsErr == nil)
					if flatStillPresent {
						report.Skipped = append(report.Skipped, MigrationAction{Kind: "evidence-link", From: filepath.Join(target.finalDir, EnvEvidenceLinkName), To: wantTarget, Note: "legacy flat evidence directory still exists"})
					} else {
						action := MigrationAction{Kind: "evidence-link", From: filepath.Join(target.finalDir, EnvEvidenceLinkName), To: wantTarget}
						if dryRun {
							report.Actions = append(report.Actions, action)
						} else {
							releaseSession, lockErr := acquireSessionLock(target.id)
							if lockErr != nil {
								return lockErr
							}
							err := func() error {
								defer releaseSession()
								rel, relErr := filepath.Rel(target.inspectDir, wantTarget)
								if relErr != nil {
									return relErr
								}
								return replaceSymlinkAtomic(evLink, rel)
							}()
							if err != nil {
								return err
							}
							report.Actions = append(report.Actions, action)
							report.Migrated++
						}
					}
				}
			}
		}

		scratchPath := filepath.Join(target.inspectDir, EnvScratchDirName)
		scratchTmp := filepath.Join(target.inspectDir, "."+EnvScratchDirName+".migrate.tmp")
		legacyTarget := filepath.Join(legacyScratchEnvs, target.id)
		if tmpInfo, tmpErr := os.Lstat(scratchTmp); tmpErr == nil && tmpInfo.IsDir() && tmpInfo.Mode()&os.ModeSymlink == 0 {
			action := MigrationAction{Kind: "env-scratch", From: scratchTmp, To: filepath.Join(target.finalDir, EnvScratchDirName)}
			if dryRun {
				report.Actions = append(report.Actions, action)
			} else {
				releaseSession, lockErr := acquireSessionLock(target.id)
				if lockErr != nil {
					return lockErr
				}
				err := func() error {
					defer releaseSession()
					if info, statErr := os.Lstat(scratchPath); statErr == nil && info.Mode()&os.ModeSymlink != 0 {
						if err := os.Remove(scratchPath); err != nil {
							return err
						}
					}
					if err := os.Rename(scratchTmp, scratchPath); err != nil {
						return err
					}
					return os.Chmod(scratchPath, 0o700)
				}()
				if err != nil {
					return err
				}
				report.Actions = append(report.Actions, action)
				report.Migrated++
			}
			continue
		}

		scratchInfo, statErr := os.Lstat(scratchPath)
		needsLegacyScratch := false
		isSymlink := false
		if statErr == nil && scratchInfo.Mode()&os.ModeSymlink != 0 {
			if cur, readErr := os.Readlink(scratchPath); readErr == nil {
				resolved := resolveSymlinkTarget(target.inspectDir, cur)
				if matchesAllowedTarget(resolved, legacyTarget) {
					needsLegacyScratch = true
					isSymlink = true
				}
			}
		} else if os.IsNotExist(statErr) && isPlainDirPath(Home(), legacyTarget) {
			needsLegacyScratch = true
		}
		if needsLegacyScratch {
			action := MigrationAction{Kind: "env-scratch", From: legacyTarget, To: filepath.Join(target.finalDir, EnvScratchDirName)}
			if dryRun {
				report.Actions = append(report.Actions, action)
			} else {
				releaseSession, lockErr := acquireSessionLock(target.id)
				if lockErr != nil {
					return lockErr
				}
				err := func() error {
					defer releaseSession()
					if isPlainDirPath(Home(), legacyTarget) {
						if isSymlink {
							if err := os.Rename(legacyTarget, scratchTmp); err != nil {
								return err
							}
							if err := os.Remove(scratchPath); err != nil {
								_ = os.Rename(scratchTmp, legacyTarget)
								return err
							}
							if err := os.Rename(scratchTmp, scratchPath); err != nil {
								return err
							}
							return os.Chmod(scratchPath, 0o700)
						}
						if err := os.Rename(legacyTarget, scratchPath); err != nil {
							return err
						}
						return os.Chmod(scratchPath, 0o700)
					}
					if isSymlink {
						if err := os.Remove(scratchPath); err != nil {
							return err
						}
					}
					return ensureScratchRoot(target.inspectDir)
				}()
				if err != nil {
					return err
				}
				report.Actions = append(report.Actions, action)
				report.Migrated++
			}
		}
	}
	if !dryRun {
		if err := os.Remove(legacyScratchEnvs); err != nil && !errors.Is(err, os.ErrNotExist) {
			if remaining, readErr := os.ReadDir(legacyScratchEnvs); readErr == nil && len(remaining) > 0 {
				report.Warnings = append(report.Warnings, fmt.Sprintf("retained non-empty %s (%d entries)", legacyScratchEnvs, len(remaining)))
			}
		}
	}
	return nil
}
