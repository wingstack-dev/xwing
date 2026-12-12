package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArchiveWhoseRepositoryIsGoneReportsLossAndDeletesOnlyWithDiscard(t *testing.T) {
	removals := map[string]func(t *testing.T, source string){
		"repository deleted": func(t *testing.T, source string) {
			if err := os.RemoveAll(source); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, remove := range removals {
		t.Run(name, func(t *testing.T) { orphanedArchiveDeletion(t, remove) })
	}
}

func orphanedArchiveDeletion(t *testing.T, remove func(t *testing.T, source string)) {
	s := remoteArchiveFixture(t, "orphaned")
	s = archiveFullTreeForTest(t, s.ID)
	worktree := s.Repositories[0].Path
	writeFile(t, filepath.Join(worktree, "notes.md"), "only copy\n")
	remove(t, s.Repositories[0].Source)
	archivedAt, err := time.Parse(time.RFC3339Nano, s.ArchivedAt)
	if err != nil {
		t.Fatal(err)
	}
	l := AssessLifecycle(s, archivedAt.Add(AutoDeleteAfter))
	if l.Eligible() || l.Blocked != BlockedOrphaned || len(l.Blockers) != 1 {
		t.Fatalf("orphaned archive lifecycle = %+v, want one orphaned blocker", l)
	}
	for _, want := range []string{"repository is gone", "cannot be recovered", "only remaining copy", "--discard-work"} {
		if !strings.Contains(l.Blockers[0], want) {
			t.Errorf("blocker %q does not say %q", l.Blockers[0], want)
		}
	}
	preview, err := PreviewDelete("id:"+s.ID, false)
	if err != nil || len(preview.Blockers) != 1 || len(preview.Worktrees) != 1 || preview.Worktrees[0].Orphaned == "" {
		t.Fatalf("preview = %+v, %v; want only the orphan loss", preview, err)
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil {
		t.Fatal("deletion without --discard-work removed an orphaned worktree")
	}
	if _, err := os.Stat(filepath.Join(worktree, "notes.md")); err != nil {
		t.Fatalf("refused deletion removed work: %v", err)
	}
	report, err := DeleteSession("id:"+s.ID, s.ID, true)
	if err != nil || !report.Deleted {
		t.Fatalf("discarding delete = %+v, %v", report, err)
	}
	if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
		t.Fatalf("archive survived deletion: %v", err)
	}
}

func TestDetachedHeadInAnExistingRepositoryStillBlocksDeletion(t *testing.T) {
	s := remoteArchiveFixture(t, "detached")
	mustGit(t, s.Repositories[0].Path, "checkout", "--detach")
	s, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := PreviewDelete("id:"+s.ID, true)
	if err != nil || !strings.Contains(strings.Join(preview.Blockers, "\n"), "detached HEAD") {
		t.Fatalf("preview = %+v, %v; want the detached HEAD guard", preview, err)
	}
}

func TestWorktreeWithPartialGitMetadataIsNotOrphaned(t *testing.T) {
	damage := map[string]func(t *testing.T, worktree, gitdir, source string){
		"missing HEAD": func(t *testing.T, _, gitdir, _ string) {
			if err := os.Remove(filepath.Join(gitdir, "HEAD")); err != nil {
				t.Fatal(err)
			}
		},
		"missing HEAD and locked": func(t *testing.T, worktree, gitdir, _ string) {
			mustGit(t, worktree, "worktree", "lock", "--reason", "keep", worktree)
			if err := os.Remove(filepath.Join(gitdir, "HEAD")); err != nil {
				t.Fatal(err)
			}
		},
		"every file emptied from the repository": func(t *testing.T, _, _, source string) {
			err := filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
				if err == nil && !entry.IsDir() {
					err = os.Remove(path)
				}
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, apply := range damage {
		t.Run(name, func(t *testing.T) {
			s := archiveFullTreeForTest(t, remoteArchiveFixture(t, "partial").ID)
			worktree := s.Repositories[0].Path
			gitdir, _ := linkedGitDir(worktree)
			writeFile(t, filepath.Join(worktree, "keep.md"), "work\n")
			apply(t, worktree, gitdir, s.Repositories[0].Source)
			archivedAt, err := time.Parse(time.RFC3339Nano, s.ArchivedAt)
			if err != nil {
				t.Fatal(err)
			}
			if l := assessLifecycle(s, archivedAt.Add(AutoDeleteAfter), true); l.Eligible() || len(l.Orphaned) != 0 {
				t.Fatalf("partial metadata loss = %+v, want blocked and not orphaned", l)
			}
			if _, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil {
				t.Fatal("deletion removed a worktree with surviving git metadata")
			}
			if _, err := os.Stat(filepath.Join(worktree, "keep.md")); err != nil {
				t.Fatalf("worktree files removed: %v", err)
			}
		})
	}
}

func TestAutoDeleteRechecksAStaleGCDecision(t *testing.T) {
	changes := map[string]func(t *testing.T, s Session, due time.Time){
		"orphan loss grew": func(t *testing.T, s Session, _ time.Time) {
			writeFile(t, filepath.Join(s.Repositories[0].Path, "later.md"), "written after the scan\n")
		},
		"orphan file edited at the same size and modification time": func(t *testing.T, s Session, _ time.Time) {
			draft := filepath.Join(s.Repositories[0].Path, "draft.md")
			info, err := os.Stat(draft)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, draft, "draft 1!!\n")
			if err := os.Chtimes(draft, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		},
		"orphan file edited in place at the same size": func(t *testing.T, s Session, _ time.Time) {
			draft := filepath.Join(s.Repositories[0].Path, "draft.md")
			writeFile(t, draft, "draft two\n")
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(draft, later, later); err != nil {
				t.Fatal(err)
			}
		},
		"archive no longer due": func(t *testing.T, s Session, due time.Time) {
			s.ArchivedAt = due.UTC().Format(time.RFC3339Nano)
			if err := writeSessionManifest(s, s.Path); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			s := remoteArchiveFixture(t, "stale")
			s = archiveFullTreeForTest(t, s.ID)
			writeFile(t, filepath.Join(s.Repositories[0].Path, "draft.md"), "draft one\n")
			if err := os.RemoveAll(s.Repositories[0].Source); err != nil {
				t.Fatal(err)
			}
			// A full window after the fixture's writes, so only the change below,
			// judged by the orphan recheck, can stale the decision.
			due := time.Now().Add(AutoDeleteAfter + time.Hour)
			scan := assessLifecycle(s, due, true)
			if !scan.Eligible() || len(scan.Orphaned) != 1 {
				t.Fatalf("scan = %+v, want an eligible orphan", scan)
			}
			change(t, s, due)
			retirement, err := BeginRetirement(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			_, err = retirement.AutoDelete(due, scan.Orphaned)
			retirement.Release()
			if err == nil {
				t.Fatal("automatic deletion acted on a stale decision")
			}
			if _, err := os.Stat(s.Repositories[0].Path); err != nil {
				t.Fatalf("worktree removed: %v", err)
			}
		})
	}
}

func TestAutoDeleteKeepsAWorktreeOrphanedAfterTheScan(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	first, _ := setupRemoteRepo(t)
	second, _ := setupRemoteRepo(t)
	s := archiveFixture(t, first, "two")
	s, _, err := AddRepository(s.ID, second, "two-second", "main")
	if err != nil {
		t.Fatal(err)
	}
	s = archiveFullTreeForTest(t, s.ID)
	byPath := map[string]RepositoryState{}
	for _, repo := range s.Repositories {
		byPath[repo.Source] = repo
	}
	if err := os.RemoveAll(first); err != nil {
		t.Fatal(err)
	}
	// A full window after the fixture's writes, so only the orphan recheck can
	// refuse the late orphan.
	due := time.Now().Add(AutoDeleteAfter + time.Hour)
	scan := assessLifecycle(s, due, true)
	if !scan.Eligible() || len(scan.Orphaned) != 1 {
		t.Fatalf("scan = %+v, want one approved orphan", scan)
	}
	late := byPath[second]
	writeFile(t, filepath.Join(late.Path, "draft.md"), "written after the scan\n")
	if err := os.RemoveAll(second); err != nil {
		t.Fatal(err)
	}
	retirement, err := BeginRetirement(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = retirement.AutoDelete(due, scan.Orphaned)
	retirement.Release()
	if err == nil {
		t.Fatal("automatic deletion removed a worktree orphaned after the scan")
	}
	if _, err := os.Stat(filepath.Join(late.Path, "draft.md")); err != nil {
		t.Fatalf("late orphan's work lost: %v", err)
	}
}

func TestOrphanOverviewReadsMetadataWhileApprovalReadsContents(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads files regardless of permissions")
	}
	s := remoteArchiveFixture(t, "unreadable")
	s = archiveFullTreeForTest(t, s.ID)
	secret := filepath.Join(s.Repositories[0].Path, "secret.md")
	writeFile(t, secret, "unreadable\n")
	if err := os.Chmod(secret, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(secret, 0o600) })
	if err := os.RemoveAll(s.Repositories[0].Source); err != nil {
		t.Fatal(err)
	}
	archivedAt, err := time.Parse(time.RFC3339Nano, s.ArchivedAt)
	if err != nil {
		t.Fatal(err)
	}
	due := archivedAt.Add(AutoDeleteAfter)
	overview := AssessLifecycle(s, due)
	if overview.Blocked != BlockedOrphaned || strings.Contains(strings.Join(overview.Blockers, ";"), "cannot be read") {
		t.Fatalf("overview = %+v, want an orphan summary from metadata alone", overview)
	}
	approval := assessLifecycle(s, due, true)
	if approval.Eligible() || len(approval.Orphaned) != 0 || !strings.Contains(strings.Join(approval.Blockers, ";"), "cannot be read") {
		t.Fatalf("approval = %+v, want the unreadable orphan blocked", approval)
	}
}
