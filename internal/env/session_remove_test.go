package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A session whose first repository addition failed owns no worktree, so no path
// names it and env remove cannot reclaim it.
func TestRemoveSessionReclaimsARepositorylessSession(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	session, created, err := CreateSession("stranded", "", FreshnessFetch, PublishedDeny)
	if err != nil || !created {
		t.Fatalf("CreateSession: created=%v err=%v", created, err)
	}
	if _, statErr := os.Stat(SessionPath(session.ID)); statErr != nil {
		t.Fatalf("session directory missing before removal: %v", statErr)
	}
	removed, worktrees, err := RemoveSession(session.ID, false, false)
	if err != nil {
		t.Fatalf("RemoveSession: %v", err)
	}
	if removed.ID != session.ID || len(worktrees) != 0 {
		t.Fatalf("RemoveSession = %+v, worktrees %+v", removed, worktrees)
	}
	if _, statErr := os.Stat(SessionPath(session.ID)); !os.IsNotExist(statErr) {
		t.Fatalf("session directory survived removal: %v", statErr)
	}
	sessions, err := ListSessions("")
	if err != nil || len(sessions) != 0 {
		t.Fatalf("sessions after removal = %+v, %v", sessions, err)
	}
	if _, err := FindSession(session.ID); err == nil {
		t.Fatal("removed session is still discoverable")
	}
}

func TestRemoveSessionRemovesEveryWorktreeAndFreesItsBranch(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	first, _ := setupRemoteRepo(t)
	second, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("multi", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddRepository(session.ID, first, "multi-one", ""); err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepository(session.ID, second, "multi-two", "")
	if err != nil {
		t.Fatal(err)
	}
	paths := []string{session.Repositories[0].Path, session.Repositories[1].Path}

	_, worktrees, err := RemoveSession("multi", false, false)
	if err != nil {
		t.Fatalf("RemoveSession: %v", err)
	}
	if len(worktrees) != 2 {
		t.Fatalf("removed worktrees = %+v, want 2", worktrees)
	}
	for _, path := range paths {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("worktree %s survived removal: %v", path, statErr)
		}
	}
	// safety: git refuses a second checkout of a branch, so a worktree only deleted from disk
	// keeps its branch locked.
	list := mustGit(t, first, "worktree", "list", "--porcelain")
	if strings.Contains(list, "multi-one") {
		t.Fatalf("branch is still checked out after removal:\n%s", list)
	}
	replacement, _, err := CreateSession("replacement", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddRepository(replacement.ID, first, "multi-one", ""); err != nil {
		t.Fatalf("branch multi-one could not be checked out again: %v", err)
	}
}

func TestRemoveSessionRefusesDirtyWorkAndRemovesNothing(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	clean, _ := setupRemoteRepo(t)
	dirty, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("guarded", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddRepository(session.ID, clean, "guarded-clean", ""); err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepository(session.ID, dirty, "guarded-dirty", "")
	if err != nil {
		t.Fatal(err)
	}
	var dirtyPath string
	for _, repo := range session.Repositories {
		if repo.Branch == "guarded-dirty" {
			dirtyPath = repo.Path
		}
	}
	writeFile(t, filepath.Join(dirtyPath, "uncommitted.txt"), "work in progress\n")

	if _, _, err := RemoveSession(session.ID, false, false); err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("RemoveSession on dirty work = %v, want a refusal", err)
	}
	for _, repo := range session.Repositories {
		if _, statErr := os.Stat(repo.Path); statErr != nil {
			t.Fatalf("refused removal still deleted %s: %v", repo.Path, statErr)
		}
	}
	if _, err := FindSession(session.ID); err != nil {
		t.Fatalf("refused removal lost the session: %v", err)
	}

	if _, worktrees, err := RemoveSession(session.ID, true, false); err != nil || len(worktrees) != 2 {
		t.Fatalf("forced RemoveSession = %+v, %v", worktrees, err)
	}
	if _, statErr := os.Stat(SessionPath(session.ID)); !os.IsNotExist(statErr) {
		t.Fatalf("forced removal left the session directory: %v", statErr)
	}
}

// A checkout whose source repository was deleted out from under it: git cannot
// open it, so neither the cleanliness guard nor worktree remove can run.
func orphanedSession(t *testing.T, name string) (Session, string, string) {
	t.Helper()
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	session, _, err := CreateSession(name, "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	session, added, err := AddRepository(session.ID, source, name+"-branch", "main")
	if err != nil {
		t.Fatalf("AddRepository: %v", err)
	}
	if err := os.RemoveAll(filepath.Dir(source)); err != nil {
		t.Fatalf("delete source: %v", err)
	}
	if !orphanedCheckout(added.Path) {
		t.Fatalf("%s should read as orphaned once its source is gone", added.Path)
	}
	return session, added.Path, source
}

func TestRemoveRefusesAnOrphanedCheckoutUnlessForced(t *testing.T) {
	session, path, source := orphanedSession(t, "orphan")

	_, err := Remove(path, false, false)
	if err == nil || !strings.Contains(err.Error(), source) || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("unforced Remove: got %v, want a refusal naming %s and --force", err, source)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatal("a refused removal must leave the checkout in place")
	}

	entry, err := Remove(path, true, false)
	if err != nil {
		t.Fatalf("forced Remove: %v", err)
	}
	if entry.Repo != "repo" || entry.Branch != "orphan-branch" {
		t.Fatalf("entry = %+v, want the manifest's repo and branch", entry)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatal("forced removal must delete the orphaned checkout")
	}
	if sessionRecordsPath(t, session.ID, path) {
		t.Fatal("session manifest still records the deleted checkout")
	}
}

func TestRemoveSessionDeletesOrphanedCheckoutsWhenForced(t *testing.T) {
	session, orphanPath, source := orphanedSession(t, "mixed")
	survivor, _ := setupRemoteRepo(t)
	session, added, err := AddRepository(session.ID, survivor, "mixed-two", "main")
	if err != nil {
		t.Fatalf("AddRepository: %v", err)
	}

	_, _, err = RemoveSession("mixed", false, false)
	if err == nil || !strings.Contains(err.Error(), source) || !strings.Contains(err.Error(), "--force") {
		t.Fatalf("unforced RemoveSession: got %v, want a refusal naming %s and --force", err, source)
	}
	for _, path := range []string{orphanPath, added.Path} {
		if _, statErr := os.Stat(path); statErr != nil {
			t.Fatalf("a refused removal must leave %s in place", path)
		}
	}

	_, removed, err := RemoveSession("mixed", true, false)
	if err != nil {
		t.Fatalf("forced RemoveSession: %v", err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed = %+v, want both worktrees", removed)
	}
	for _, path := range []string{orphanPath, added.Path} {
		if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
			t.Fatalf("%s survived forced removal", path)
		}
	}
	if _, statErr := os.Stat(SessionPath(session.ID)); !os.IsNotExist(statErr) {
		t.Fatal("session directory survived forced removal")
	}
	// safety: the survivor's branch must be freed the normal way; the orphan has no repository
	// left to hold one.
	if list := mustGit(t, survivor, "worktree", "list", "--porcelain"); strings.Contains(list, "mixed-two") {
		t.Fatalf("survivor branch is still checked out after removal:\n%s", list)
	}
}

func TestOrphanedCheckoutIgnoresCloneAndLiveWorktree(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	if orphanedCheckout(source) {
		t.Fatal("a full clone is never an orphan")
	}
	session, _, err := CreateSession("live", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, added, err := AddRepository(session.ID, source, "live-branch", "main")
	if err != nil {
		t.Fatal(err)
	}
	if orphanedCheckout(added.Path) {
		t.Fatal("a worktree whose repository exists is never an orphan")
	}
	if orphanedCheckout(filepath.Join(t.TempDir(), "missing")) {
		t.Fatal("a missing directory is not an orphan; the callers skip it first")
	}
}

// commitInWorktree puts a commit on the worktree's branch so it stops being an
// ancestor of the default branch.
func commitInWorktree(t *testing.T, path string) {
	t.Helper()
	mustGit(t, path, "config", "user.email", "t@example.com")
	mustGit(t, path, "config", "user.name", "Tester")
	mustGit(t, path, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(path, "work.txt"), "work\n")
	mustGit(t, path, "add", "work.txt")
	mustGit(t, path, "commit", "-m", "work")
}

func TestRemoveDeletesAMergedBranchAndKeepsAnUnmergedOne(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	other, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("cleanup", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, landed, err := AddRepository(session.ID, source, "cleanup-landed", "")
	if err != nil {
		t.Fatal(err)
	}
	_, open, err := AddRepository(session.ID, other, "cleanup-open", "")
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, open.Path)

	entry, err := Remove(landed.Path, false, false)
	if err != nil {
		t.Fatalf("Remove(merged): %v", err)
	}
	if entry.BranchFate != BranchDeleted {
		t.Fatalf("entry = %+v, want the merged branch reported as deleted", entry)
	}
	if branchExists(source, "cleanup-landed") {
		t.Fatal("a branch already contained in the default branch survived removal")
	}

	entry, err = Remove(open.Path, false, false)
	if err != nil {
		t.Fatalf("Remove(unmerged): %v", err)
	}
	if entry.BranchFate != BranchUnmerged {
		t.Fatalf("entry = %+v, want the unmerged branch kept and named as such", entry)
	}
	if !branchExists(other, "cleanup-open") {
		t.Fatal("removal deleted a branch holding unmerged commits")
	}
}

func TestRemoveKeepsAMergedBranchWhenAsked(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("keeper", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, added, err := AddRepository(session.ID, source, "keeper-one", "")
	if err != nil {
		t.Fatal(err)
	}

	entry, err := Remove(added.Path, false, true)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if entry.BranchFate != BranchKept || !branchExists(source, "keeper-one") {
		t.Fatalf("entry = %+v, want the branch kept at the caller's request", entry)
	}
}

func TestRemoveSessionDeletesOnlyItsMergedBranches(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	other, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("sweep", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddRepository(session.ID, source, "sweep-landed", ""); err != nil {
		t.Fatal(err)
	}
	_, open, err := AddRepository(session.ID, other, "sweep-open", "")
	if err != nil {
		t.Fatal(err)
	}
	commitInWorktree(t, open.Path)

	_, removed, err := RemoveSession("sweep", false, false)
	if err != nil {
		t.Fatalf("RemoveSession: %v", err)
	}
	if len(removed) != 2 {
		t.Fatalf("removed = %+v, want both worktrees", removed)
	}
	if branchExists(source, "sweep-landed") {
		t.Fatal("a merged branch survived session removal")
	}
	if !branchExists(other, "sweep-open") {
		t.Fatal("session removal deleted a branch holding unmerged commits")
	}
}
