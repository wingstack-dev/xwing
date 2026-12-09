package env

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// forceFailureAfterWorktreeAdd opens the window between git worktree add and the
// manifest write, the only window in which the session and git can disagree.
func forceFailureAfterWorktreeAdd(t *testing.T, cause error) {
	t.Helper()
	addRepositoryAfterWorktreeForTest = func() error { return cause }
	t.Cleanup(func() { addRepositoryAfterWorktreeForTest = nil })
}

// A worktree git created but the manifest never named holds its branch checked out,
// so no later session can use that branch until the registration is gone.
func TestAddRepositoryRollsBackAWorktreeItCouldNotRecord(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("halfway", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	forceFailureAfterWorktreeAdd(t, errors.New("manifest write failed"))

	if _, _, err := AddRepository(session.ID, source, "halfway-work", ""); err == nil ||
		!strings.Contains(err.Error(), "manifest write failed") {
		t.Fatalf("AddRepository = %v, want the forced failure", err)
	}
	addRepositoryAfterWorktreeForTest = nil

	list := mustGit(t, source, "worktree", "list", "--porcelain")
	if strings.Contains(list, "halfway-work") || strings.Contains(list, session.ID) {
		t.Fatalf("the failed addition left a registered worktree:\n%s", list)
	}
	if _, statErr := os.Stat(filepath.Join(SessionPath(session.ID), "worktrees", "repo")); !os.IsNotExist(statErr) {
		t.Fatalf("the failed addition left its worktree directory: %v", statErr)
	}
	reloaded, err := loadSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.Repositories) != 0 {
		t.Fatalf("manifest recorded %+v, want no repository", reloaded.Repositories)
	}
	// safety: the branch this call forked goes too; otherwise a caller deriving the next free
	// name would step past a name nothing is using.
	if branchExists(source, "halfway-work") {
		t.Fatal("the failed addition kept the branch it forked")
	}
	retried, result, err := AddRepository(session.ID, source, "halfway-work", "")
	if err != nil {
		t.Fatalf("retry after rollback: %v", err)
	}
	if len(retried.Repositories) != 1 || result.Path == "" {
		t.Fatalf("retry produced %+v / %+v", retried.Repositories, result)
	}
	if branch := currentBranch(retried.Repositories[0].Path); branch != "halfway-work" {
		t.Fatalf("retry checked out %q, want halfway-work", branch)
	}
}

// The rollback cannot cover a process that dies, so removal must also find a
// worktree the manifest never learned about.
func TestRemoveSessionUnregistersAWorktreeTheManifestNeverNamed(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("crashed", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepository(session.ID, source, "crashed-work", "")
	if err != nil {
		t.Fatal(err)
	}
	orphan := session.Repositories[0].Path
	// safety: exactly the state a crash between worktree add and the manifest write leaves.
	session.Repositories = nil
	if err := saveSession(session); err != nil {
		t.Fatal(err)
	}

	_, worktrees, err := RemoveSession(session.ID, false, false)
	if err != nil {
		t.Fatalf("RemoveSession: %v", err)
	}
	if len(worktrees) != 0 {
		t.Fatalf("removed repositories = %+v, want none reported: the session never recorded one", worktrees)
	}
	if _, statErr := os.Stat(orphan); !os.IsNotExist(statErr) {
		t.Fatalf("orphan worktree directory survived removal: %v", statErr)
	}
	list := mustGit(t, source, "worktree", "list", "--porcelain")
	if strings.Contains(list, "crashed-work") || strings.Contains(list, session.ID) {
		t.Fatalf("orphan worktree is still registered after removal:\n%s", list)
	}
	replacement, _, err := CreateSession("replacement", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddRepository(replacement.ID, source, "crashed-work", ""); err != nil {
		t.Fatalf("branch crashed-work could not be checked out again: %v", err)
	}
}

// A refused removal must remove nothing, including when the dirty work sits in a
// worktree the manifest never named.
func TestRemoveSessionRefusesDirtyWorkInAnUnrecordedWorktree(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("dirty-orphan", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepository(session.ID, source, "dirty-orphan-work", "")
	if err != nil {
		t.Fatal(err)
	}
	orphan := session.Repositories[0].Path
	session.Repositories = nil
	if err := saveSession(session); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(orphan, "uncommitted.txt"), "work in progress\n")

	if _, _, err := RemoveSession(session.ID, false, false); err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("RemoveSession = %v, want a refusal", err)
	}
	if _, statErr := os.Stat(orphan); statErr != nil {
		t.Fatalf("refused removal still deleted the orphan worktree: %v", statErr)
	}
	if _, _, err := RemoveSession(session.ID, true, false); err != nil {
		t.Fatalf("forced RemoveSession: %v", err)
	}
	list := mustGit(t, source, "worktree", "list", "--porcelain")
	if strings.Contains(list, "dirty-orphan-work") {
		t.Fatalf("forced removal left the worktree registered:\n%s", list)
	}
}
