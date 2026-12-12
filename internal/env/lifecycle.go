package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/candidate"
	"github.com/wingstack-dev/xwing/internal/config"
)

// AutoArchiveAfter is how long an active environment may go without activity
// before it is archived automatically: maintenance.archive_after_days, 14 days
// by default. A config that exists but cannot be read is an error, so a broken
// file never shortens the window.
func AutoArchiveAfter() (time.Duration, error) {
	cfg, err := config.Load()
	if err != nil {
		return 0, fmt.Errorf("read maintenance.archive_after_days: %w", err)
	}
	return time.Duration(cfg.Maintenance.WithDefaults().ArchiveAfterDays) * 24 * time.Hour, nil
}

// AutoDeleteAfter is the default duration an environment stays archived before
// it is deleted automatically, provided deletion loses no work.
const AutoDeleteAfter = 30 * 24 * time.Hour

// AutoDeleteAfterDuration returns maintenance.delete_archive_after_days (30
// days by default), failing closed when the config cannot be read.
func AutoDeleteAfterDuration() (time.Duration, error) {
	cfg, err := config.Load()
	if err != nil {
		return 0, fmt.Errorf("read maintenance.delete_archive_after_days: %w", err)
	}
	return time.Duration(cfg.Maintenance.WithDefaults().DeleteArchiveAfterDays) * 24 * time.Hour, nil
}

// InterruptedAddAge is how long git's own add lock must stand before the
// worktree counts as an interrupted add rather than one still checking out.
const InterruptedAddAge = 10 * time.Minute

// Automatic lifecycle steps. Reclaim removes an active environment whose
// creation was interrupted.
const (
	LifecycleArchive = "archive"
	LifecycleDelete  = "delete"
	LifecycleReclaim = "reclaim"
)

// Blocked codes name the first reason an automatic step cannot run. They are
// short enough for a health column.
const (
	BlockedHeld     = "held"
	BlockedRunning  = "running"
	BlockedDirty    = "dirty"
	BlockedUnpushed = "unpushed"
	BlockedOrphaned = "orphaned"
	BlockedOther    = "blocked"
)

// Lifecycle is an environment's next automatic step: archiving an active
// environment after AutoArchiveAfter without activity, or deleting an archive
// AutoDeleteAfter after it was archived.
type Lifecycle struct {
	Action string `json:"action"`
	// Since is the latest activity before archiving, or the archive time before deletion.
	Since string `json:"since,omitempty"`
	DueAt string `json:"due_at,omitempty"`
	Due   bool   `json:"due"`
	// Blocked is the code of the first blocker.
	Blocked  string   `json:"blocked,omitempty"`
	Blockers []string `json:"blockers,omitempty"`
	// Orphaned lists the worktrees whose repository is gone and what deleting
	// each loses, when the pass may discard them instead of being blocked.
	Orphaned []OrphanedWorktree `json:"orphaned,omitempty"`
	// Unreadable names the part of a due archive that blocks its deletion
	// because it cannot be read.
	Unreadable []Unreadable `json:"unreadable,omitempty"`
}

// OrphanedWorktree is a worktree whose repository is gone, what deleting it
// loses, and the fingerprint of its contents that approving that loss covers.
type OrphanedWorktree struct {
	Path        string `json:"path"`
	Loss        string `json:"loss"`
	Fingerprint string `json:"fingerprint,omitempty"`
}

// Eligible reports whether the step is due and nothing blocks it.
func (l Lifecycle) Eligible() bool { return l.Due && len(l.Blockers) == 0 }

func (l *Lifecycle) block(code, reason string) {
	if l.Blocked == "" {
		l.Blocked = code
	}
	l.Blockers = append(l.Blockers, reason)
}

// ScheduleLifecycle reports an environment's next automatic step and when it
// comes due, without checking what would block it. An active environment's
// activity is the latest of its manifest timestamps, its newest event other
// than agent presence, and the newest commit on each attached repository's HEAD.
// An interrupted creation is reclaimed InterruptedAddAge after its newest add.
func ScheduleLifecycle(s Session, now time.Time) Lifecycle {
	if s.Status != "archived" {
		if since, interrupted := interruptedCreation(s); interrupted {
			return Lifecycle{Action: LifecycleReclaim}.dueAfter(since, InterruptedAddAge, now)
		}
	}
	if s.Status == "archived" {
		l := Lifecycle{Action: LifecycleDelete}
		archived, err := time.Parse(time.RFC3339Nano, s.ArchivedAt)
		if err != nil {
			l.block(BlockedOther, "archive time is not recorded")
			return l
		}
		deleteAfter, err := AutoDeleteAfterDuration()
		if err != nil {
			l.block(BlockedOther, err.Error())
			return l
		}
		return l.dueAfter(archived, deleteAfter, now)
	}
	l := Lifecycle{Action: LifecycleArchive}
	archiveAfter, err := AutoArchiveAfter()
	if err != nil {
		l.block(BlockedOther, err.Error())
		return l
	}
	return l.dueAfter(LastActivity(s), archiveAfter, now)
}

func (l Lifecycle) dueAfter(since time.Time, wait time.Duration, now time.Time) Lifecycle {
	if since.IsZero() {
		l.block(BlockedOther, "no activity time is recorded")
		return l
	}
	due := since.Add(wait)
	l.Since = since.UTC().Format(time.RFC3339)
	l.DueAt = due.UTC().Format(time.RFC3339)
	l.Due = !now.Before(due)
	return l
}

// LastActivity is the latest time anything happened to an environment. Agent
// presence events are excluded because presence records that an agent looked,
// not that anything changed.
func LastActivity(s Session) time.Time {
	latest := ManifestActivity(s)
	if events, err := ReadEvents(s.ID, latest, 0); err == nil {
		for _, event := range events {
			if event.Type == agentSessionEvent {
				continue
			}
			if at, err := time.Parse(time.RFC3339Nano, event.At); err == nil && at.After(latest) {
				latest = at
			}
			break
		}
	}
	stamps := make([]time.Time, len(s.Repositories))
	runBounded(len(s.Repositories), func(i int) {
		stamp, err := git(s.Repositories[i].Path, "log", "-1", "--format=%cI", "HEAD")
		if err != nil {
			return
		}
		if at, err := time.Parse(time.RFC3339, stamp); err == nil {
			stamps[i] = at
		}
	})
	for _, at := range stamps {
		if at.After(latest) {
			latest = at
		}
	}
	return latest
}

// ManifestActivity is the latest of an environment's creation, update and
// entry times. It never exceeds LastActivity, so it bounds when the next
// automatic archive can come due without reading events or Git.
func ManifestActivity(s Session) time.Time {
	var latest time.Time
	for _, stamp := range []string{s.CreatedAt, s.UpdatedAt, s.LastEnteredAt} {
		if at, err := time.Parse(time.RFC3339Nano, stamp); err == nil && at.After(latest) {
			latest = at
		}
	}
	return latest
}

// AssessLifecycle reports blockers for archiving, which preserves extras, or
// deletion, which applies the deletion rules. External holds block both.
func AssessLifecycle(s Session, now time.Time) Lifecycle {
	return assessLifecycle(s, now, false)
}

func assessLifecycle(s Session, now time.Time, discardOrphans bool) Lifecycle {
	return assessScheduled(s, ScheduleLifecycle(s, now), discardOrphans)
}

// AssessStorageDelete reports what keeps an archive from deletion when storage
// is over budget: every guard automatic deletion applies, without waiting for
// maintenance.delete_archive_after_days, and an archive made or used within
// protect of now. Archives whose repository is gone stay blocked.
func AssessStorageDelete(s Session, now time.Time, protect time.Duration) Lifecycle {
	l := Lifecycle{Action: LifecycleDelete, Due: true}
	switch {
	case s.Status != "archived":
		l.block(BlockedOther, "environment is not archived")
	case storageProtected(s, now.Add(-protect)):
		l.block(BlockedOther, "environment was archived or used within maintenance.storage_protect_hours")
	}
	if len(l.Blockers) > 0 {
		return l
	}
	return assessScheduled(s, l, false)
}

// storageProtected reports whether s was archived or active after before, or
// records no readable archive time.
func storageProtected(s Session, before time.Time) bool {
	archivedAt, err := time.Parse(time.RFC3339Nano, s.ArchivedAt)
	return err != nil || archivedAt.After(before) || LastActivity(s).After(before)
}

func assessScheduled(s Session, l Lifecycle, discardOrphans bool) Lifecycle {
	if len(l.Blockers) > 0 {
		return l
	}
	_, held := holdBlockers(s.ID)
	for _, blocker := range held {
		l.block(BlockedHeld, blocker)
	}
	if l.Due {
		if err := lifecycleActivity(s); err != nil {
			l.block(BlockedRunning, err.Error())
		}
	}
	if s.Status == "archived" {
		deleteBlockers(s, &l, discardOrphans)
	} else if l.Due && l.Action == LifecycleArchive {
		if _, err := archiveExtraEntries(s, SessionPath(s.ID)); err != nil {
			l.block(BlockedOther, err.Error())
		}
	}
	return l
}

// lifecycleActivity reports a foreground command or running managed app. The
// candidate lock is taken and released at once because commands hold it for
// their whole run.
func lifecycleActivity(s Session) error {
	if s.Number > 0 {
		store := candidate.Store{Root: filepath.Join(Home(), "candidates")}
		release, err := store.Lock(candidate.Session{ID: s.ID, Number: s.Number, Root: sessionStorageRoot(s)}, true)
		if err != nil {
			return fmt.Errorf("active commands hold the environment: %w", err)
		}
		release()
	}
	runs, err := (apprun.Store{Root: ApplicationRunsRoot()}).List(s.ID)
	if err != nil {
		return fmt.Errorf("inspect managed runs: %w", err)
	}
	for _, run := range runs {
		if run.Active() {
			return fmt.Errorf("managed run %s is %s", run.Name, run.Status)
		}
	}
	return nil
}

func deleteBlockers(s Session, l *Lifecycle, discardOrphans bool) {
	var unreadable notReadableError
	if l.Due && errors.As(requireReadable(sessionStorageRoot(s)), &unreadable) {
		l.Unreadable = []Unreadable{unreadable.entry}
		l.block(BlockedOther, unreadable.Error())
	}
	scope := discardScope(true)
	if discardOrphans {
		scope.orphans = map[string]string{}
	}
	report := previewDelete(s, scope)
	for _, w := range report.Worktrees {
		if w.Orphaned != "" && discardOrphans && w.fingerprint != "" {
			l.Orphaned = append(l.Orphaned, OrphanedWorktree{Path: w.Path, Loss: w.Orphaned, Fingerprint: w.fingerprint})
		} else if w.Orphaned != "" {
			l.block(BlockedOrphaned, fmt.Sprintf("%s; xwing env delete --session id:%s --discard-work --confirm %s discards them", w.Orphaned, s.ID, s.ID))
		}
		if w.Dirty || w.Untracked {
			l.block(BlockedDirty, w.Name+" has uncommitted or untracked changes")
		}
	}
	for _, repo := range s.Repositories {
		if repo.ArchiveSnapshot {
			ref := archiveSnapshotCommitRef(repo)
			if ref == "" {
				l.block(BlockedOther, fmt.Sprintf("inspect %s commits: missing archived commit reference", repo.Name))
				continue
			}
			if _, err := os.Stat(repo.Source); os.IsNotExist(err) {
				continue
			}
			count, err := git(repo.Source, "rev-list", "--count", ref, "--not", "--remotes")
			switch {
			case err != nil:
				l.block(BlockedOther, fmt.Sprintf("inspect %s commits: %s", repo.Name, firstLine(err.Error())))
			case count != "0":
				l.block(BlockedUnpushed, fmt.Sprintf("%s has %s commit(s) on no remote-tracking branch", repo.Name, count))
			}
			continue
		}
		if _, err := os.Lstat(repo.Path); err != nil || orphanedCheckout(repo.Path) {
			continue
		}
		count, err := git(repo.Path, "rev-list", "--count", "HEAD", "--not", "--remotes")
		switch {
		case err != nil:
			l.block(BlockedOther, fmt.Sprintf("inspect %s commits: %s", repo.Name, firstLine(err.Error())))
		case count != "0":
			l.block(BlockedUnpushed, fmt.Sprintf("%s has %s commit(s) on no remote-tracking branch", repo.Name, count))
		}
	}
	for _, repo := range s.References {
		if !repo.ArchiveSnapshot {
			continue
		}
		if _, err := os.Stat(repo.Source); os.IsNotExist(err) {
			continue
		}
		ref := archiveSnapshotCommitRef(repo)
		if ref == "" {
			l.block(BlockedOther, fmt.Sprintf("inspect reference %s commits: missing archived commit reference", repo.Name))
			continue
		}
		count, err := git(repo.Source, "rev-list", "--count", ref, "--not", "--branches", "--remotes")
		switch {
		case err != nil:
			l.block(BlockedOther, fmt.Sprintf("inspect reference %s commits: %s", repo.Name, firstLine(err.Error())))
		case count != "0":
			l.block(BlockedUnpushed, fmt.Sprintf("reference %s has %s detached commit(s) not on any branch or remote", repo.Name, count))
		}
	}
	for _, blocker := range report.Blockers {
		l.block(BlockedOther, blocker)
	}
	// perf: classifying ignored data is the costliest check, and any other
	// blocker already keeps the archive, so it runs only when none does.
	if len(l.Blockers) > 0 {
		return
	}
	for _, repo := range sessionWorktrees(s) {
		if _, err := os.Lstat(repo.Path); err != nil || orphanedCheckout(repo.Path) {
			continue
		}
		if err := archiveDisposableFiles(repo); err != nil {
			l.block(BlockedDirty, err.Error())
			return
		}
	}
}

// LifecycleCandidate is an environment whose automatic step is due.
type LifecycleCandidate struct {
	SessionID string `json:"session_id"`
	Number    int    `json:"number,omitempty"`
	Name      string `json:"name,omitempty"`
	Path      string `json:"path"`
	Lifecycle
	Applied bool   `json:"applied,omitempty"`
	Error   string `json:"error,omitempty"`
}

// LifecycleOptions bounds one lifecycle pass.
type LifecycleOptions struct {
	// Now is the clock due times are measured against; zero uses the wall clock.
	Now time.Time
	// ArchiveLimit bounds the due archives assessed for deletion; zero assesses all.
	ArchiveLimit int
	// AfterID resumes archive assessment after this archive ID.
	AfterID string
	// DiscardOrphaned lets due archives whose repository is gone become
	// eligible, reporting what their deletion loses instead of blocking.
	DiscardOrphaned bool
}

// LifecycleReport lists due environments and the environments whose manifest
// could not be read, which no step touches. NextCursor is empty once every
// archive has been assessed.
type LifecycleReport struct {
	Scanned    int
	Candidates []LifecycleCandidate
	Unreadable []Unreadable
	NextCursor string
}

// DueLifecycles assesses every active environment due for automatic archiving
// and the archives due for automatic deletion. It changes nothing.
func DueLifecycles(opts LifecycleOptions) (LifecycleReport, error) {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	active, archived, unreadable, err := ScanEnvironments()
	if err != nil {
		return LifecycleReport{}, err
	}
	report := LifecycleReport{Unreadable: unreadable}
	archiveAfter, err := AutoArchiveAfter()
	if err != nil {
		return LifecycleReport{}, err
	}
	for _, s := range active {
		report.Scanned++
		if len(sessionWorktrees(s)) > 0 && now.Before(ManifestActivity(s).Add(archiveAfter)) {
			continue
		}
		if l := AssessLifecycle(s, now); l.Due {
			report.Candidates = append(report.Candidates, lifecycleCandidate(s, SessionPath(s.ID), l))
		}
	}
	sort.Slice(archived, func(i, j int) bool { return archived[i].ID < archived[j].ID })
	due := 0
	for i, s := range archived {
		if s.ID <= opts.AfterID {
			continue
		}
		report.Scanned++
		if !ScheduleLifecycle(s, now).Due {
			continue
		}
		report.Candidates = append(report.Candidates, lifecycleCandidate(s, sessionStorageRoot(s), assessLifecycle(s, now, opts.DiscardOrphaned)))
		due++
		if opts.ArchiveLimit > 0 && due >= opts.ArchiveLimit && i < len(archived)-1 {
			report.NextCursor = s.ID
			break
		}
	}
	return report, nil
}

// interruptedCreation reports whether every worktree an environment holds is
// an unrecorded, interrupted `git worktree add`, and the newest add's lock
// time. Such an environment holds no work: checkout never finished.
func interruptedCreation(s Session) (time.Time, bool) {
	if len(sessionWorktrees(s)) > 0 {
		return time.Time{}, false
	}
	stray, err := strayWorktrees(s)
	if err != nil || len(stray) == 0 {
		return time.Time{}, false
	}
	var newest time.Time
	for _, w := range stray {
		since, interrupted := interruptedAdd(w.Path)
		if !interrupted {
			return time.Time{}, false
		}
		if since.After(newest) {
			newest = since
		}
	}
	return newest, true
}

// ReclaimInterruptedSession removes an environment whose creation was
// interrupted, rechecking under the session lock that it still holds only
// interrupted adds at least InterruptedAddAge old.
func ReclaimInterruptedSession(ref string, now time.Time) (Session, error) {
	s, release, err := lockLoadedSession(ref)
	if err != nil {
		return Session{}, err
	}
	defer release()
	since, interrupted := interruptedCreation(s)
	if !interrupted || now.Before(since.Add(InterruptedAddAge)) {
		return Session{}, fmt.Errorf("environment #%03d is not an interrupted creation", s.Number)
	}
	_, _, err = removeSessionLocked(s, true, false)
	return s, err
}

func lifecycleCandidate(s Session, path string, l Lifecycle) LifecycleCandidate {
	return LifecycleCandidate{SessionID: s.ID, Number: s.Number, Name: s.Name, Path: path, Lifecycle: l}
}

// AutoArchiveSession archives an active environment whose automatic archive is
// due, rechecking inactivity under the session lock. Archiving keeps modified
// and untracked files.
func AutoArchiveSession(ref string, now time.Time) (Session, error) {
	s, err := LookupSession(ref)
	if err != nil {
		return Session{}, err
	}
	r, err := BeginRetirement(s.ID)
	if err != nil {
		return Session{}, err
	}
	defer r.Release()
	return r.AutoArchive(now)
}

// StorageDeletionOrder lists archives the storage budget may consider for
// deletion, least recently active first, leaving out any archived or active
// within protect so an archive is never deleted in the pass that made it.
func StorageDeletionOrder(now time.Time, protect time.Duration) ([]Session, error) {
	_, archived, _, err := ScanEnvironments()
	if err != nil {
		return nil, err
	}
	before := now.Add(-protect)
	type aged struct {
		session  Session
		activity time.Time
	}
	var candidates []aged
	for _, s := range archived {
		if !storageProtected(s, before) {
			candidates = append(candidates, aged{s, LastActivity(s)})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].activity.Equal(candidates[j].activity) {
			return candidates[i].activity.Before(candidates[j].activity)
		}
		return candidates[i].session.ID < candidates[j].session.ID
	})
	order := make([]Session, len(candidates))
	for i, c := range candidates {
		order[i] = c.session
	}
	return order, nil
}

// ArchiveStorageBytes measures the bytes deleting an archive frees: files
// whose every hard link lies inside it.
func ArchiveStorageBytes(s Session) int64 {
	bytes, _, err := measureClaimedStorage(sessionStorageRoot(s), hardlinks{})
	if err != nil {
		return 0
	}
	return bytes
}
