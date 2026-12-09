package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// interruptAdd leaves the worktree at path as a killed `git worktree add`
// does: still locked with git's reason, no index, and a stale index.lock.
func interruptAdd(t *testing.T, path, reason string, at time.Time) {
	t.Helper()
	gitdir, ok := linkedGitDir(path)
	if !ok {
		t.Fatalf("%s is not a linked worktree", path)
	}
	lock := filepath.Join(gitdir, "locked")
	writeFile(t, lock, reason+"\n")
	if err := os.Chtimes(lock, at, at); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(gitdir, "index")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(gitdir, "index.lock"), "")
}

// interruptedCreationFixture returns an environment whose only worktree is an
// add the manifest never recorded, locked with reason at lockedAt.
func interruptedCreationFixture(t *testing.T, reason string, lockedAt time.Time) (Session, string, string) {
	t.Helper()
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	s, _, err := CreateSession("interrupted", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err = AddRepository(s.ID, source, "interrupted-work", "main")
	if err != nil {
		t.Fatal(err)
	}
	path := s.Repositories[0].Path
	s.Repositories = nil
	if err := saveSession(s); err != nil {
		t.Fatal(err)
	}
	interruptAdd(t, path, reason, lockedAt)
	return s, source, path
}

func TestForcedRemovalUnregistersAnInterruptedAdd(t *testing.T) {
	s, source, path := interruptedCreationFixture(t, gitAddLock, time.Now())

	if _, _, err := RemoveSession(s.ID, false, false); err == nil {
		t.Fatal("unforced removal discarded an interrupted add")
	}
	if _, _, err := RemoveSession(s.ID, true, false); err != nil {
		t.Fatalf("forced RemoveSession: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("interrupted worktree directory survived: %v", err)
	}
	if list := mustGit(t, source, "worktree", "list", "--porcelain"); strings.Contains(list, path) {
		t.Fatalf("interrupted worktree is still registered:\n%s", list)
	}
	mustGit(t, source, "branch", "-D", "interrupted-work")
}

func TestForcedRemovalRespectsAPersonsWorktreeLock(t *testing.T) {
	s, source, path := interruptedCreationFixture(t, "keep: bisecting", time.Now().Add(-time.Hour))

	if _, _, err := RemoveSession(s.ID, true, false); err == nil || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("forced RemoveSession = %v, want git's locked refusal", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("locked worktree removed: %v", err)
	}
	if list := mustGit(t, source, "worktree", "list", "--porcelain"); !strings.Contains(list, "locked keep: bisecting") {
		t.Fatalf("locked worktree lost its registration:\n%s", list)
	}
	report, err := DueLifecycles(LifecycleOptions{Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range report.Candidates {
		if c.SessionID == s.ID {
			t.Fatalf("gc offered a person's locked worktree: %+v", c)
		}
	}
}

func TestGCReclaimsAnInterruptedCreationOnceGitHasStopped(t *testing.T) {
	lockedAt := time.Now().Add(-time.Minute)
	s, source, path := interruptedCreationFixture(t, gitAddLock, lockedAt)

	early := lockedAt.Add(InterruptedAddAge - time.Second)
	report, err := DueLifecycles(LifecycleOptions{Now: early})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Candidates) != 0 {
		t.Fatalf("an add that may still be checking out is due: %+v", report.Candidates)
	}
	if _, err := ReclaimInterruptedSession(s.ID, early); err == nil {
		t.Fatal("reclaimed an add that may still be checking out")
	}
	if l := AssessLifecycle(s, early); l.Action != LifecycleReclaim || l.Due {
		t.Fatalf("lifecycle before the add is stale = %+v, want a pending reclaim", l)
	}

	due := lockedAt.Add(InterruptedAddAge)
	report, err = DueLifecycles(LifecycleOptions{Now: due})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Candidates) != 1 || report.Candidates[0].Action != LifecycleReclaim || !report.Candidates[0].Eligible() {
		t.Fatalf("candidates = %+v, want one eligible reclaim", report.Candidates)
	}
	if l := AssessLifecycle(s, due); l.Action != LifecycleReclaim || !l.Eligible() {
		t.Fatalf("lifecycle = %+v, want an eligible reclaim", l)
	}
	if _, err := AutoArchiveSession(s.ID, due.Add(archiveWindow(t))); err == nil {
		t.Fatal("archived an interrupted creation instead of reclaiming it")
	}
	if _, err := ReclaimInterruptedSession(s.ID, due); err != nil {
		t.Fatalf("ReclaimInterruptedSession: %v", err)
	}
	if _, err := os.Stat(SessionPath(s.ID)); !os.IsNotExist(err) {
		t.Fatalf("environment directory survived: %v", err)
	}
	if list := mustGit(t, source, "worktree", "list", "--porcelain"); strings.Contains(list, path) {
		t.Fatalf("interrupted worktree is still registered:\n%s", list)
	}
}

func TestGCKeepsAnEnvironmentWithRecordedWork(t *testing.T) {
	s, source, _ := interruptedCreationFixture(t, gitAddLock, time.Now().Add(-time.Hour))
	s.Repositories = []RepositoryState{{Name: "recorded", Source: source, Path: source, Branch: "main"}}
	if err := saveSession(s); err != nil {
		t.Fatal(err)
	}
	if _, err := ReclaimInterruptedSession(s.ID, time.Now()); err == nil {
		t.Fatal("reclaimed an environment that also holds a recorded worktree")
	}
	if _, err := os.Stat(SessionPath(s.ID)); err != nil {
		t.Fatalf("environment removed: %v", err)
	}
}

func TestGCReclaimsAnInterruptedReferenceAdd(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	s, _, err := CreateSession("interrupted-reference", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if s, err = AddReference(s.ID, source, "main"); err != nil {
		t.Fatal(err)
	}
	path := s.References[0].Path
	s.References = nil
	if err := saveSession(s); err != nil {
		t.Fatal(err)
	}
	lockedAt := time.Now().Add(-time.Hour)
	interruptAdd(t, path, gitAddLock, lockedAt)

	if l := AssessLifecycle(s, time.Now()); l.Action != LifecycleReclaim || !l.Eligible() {
		t.Fatalf("lifecycle = %+v, want an eligible reclaim", l)
	}
	if _, err := ReclaimInterruptedSession(s.ID, time.Now()); err != nil {
		t.Fatalf("ReclaimInterruptedSession: %v", err)
	}
	if list := mustGit(t, source, "worktree", "list", "--porcelain"); strings.Contains(list, path) {
		t.Fatalf("interrupted reference is still registered:\n%s", list)
	}
}

// A failing `git worktree add` can still leave a registered worktree and a
// forked branch; both must be rolled back.
func TestAddRepositoryRollsBackAFailedWorktreeAdd(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	hooks := t.TempDir()
	writeFile(t, filepath.Join(hooks, "post-checkout"), "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(filepath.Join(hooks, "post-checkout"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, source, "config", "core.hooksPath", hooks)
	s, _, err := CreateSession("failed-add", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := AddRepository(s.ID, source, "failed-add-work", "main"); err == nil {
		t.Fatal("AddRepository succeeded despite the failing checkout hook")
	}
	path := filepath.Join(SessionPath(s.ID), "repo")
	if list := mustGit(t, source, "worktree", "list", "--porcelain"); strings.Contains(list, path) {
		t.Fatalf("the failed add left a registered worktree:\n%s", list)
	}
	if branchExists(source, "failed-add-work") {
		t.Fatal("the failed add kept the branch it forked")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the failed add left its directory: %v", err)
	}
}
