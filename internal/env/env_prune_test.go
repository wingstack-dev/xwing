package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func prunableSession(t *testing.T, name string) (string, string) {
	t.Helper()
	source, _ := setupRemoteRepo(t)
	session, _, err := CreateSession(name, "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	_, added, err := AddRepository(session.ID, source, "feature-x", "main")
	if err != nil {
		t.Fatalf("AddRepository: %v", err)
	}
	return session.ID, added.Path
}

func sessionRecordsPath(t *testing.T, id, path string) bool {
	t.Helper()
	session, err := loadSession(id)
	if err != nil {
		t.Fatalf("loadSession: %v", err)
	}
	for _, repo := range session.Repositories {
		if samePath(repo.Path, path) {
			return true
		}
	}
	return false
}

// The state a removal interrupted between deleting the checkout and updating the
// manifest leaves behind.
func TestPruneForgetsAWorktreeWhoseCheckoutIsAlreadyGone(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	id, worktree := prunableSession(t, "interrupted")

	if err := os.RemoveAll(worktree); err != nil {
		t.Fatal(err)
	}
	if !sessionRecordsPath(t, id, worktree) {
		t.Fatal("precondition: the manifest should still list the removed checkout")
	}
	// safety: the behavior that makes prune necessary, pinned so the two verbs cannot swap
	// roles.
	if _, err := Remove(worktree, false, false); err == nil {
		t.Fatal("Remove reported success for a checkout that is already gone")
	}
	if !sessionRecordsPath(t, id, worktree) {
		t.Fatal("Remove edited the manifest on a path it refused")
	}

	entry, pruned, err := Prune(worktree)
	if err != nil {
		t.Fatalf("Prune: %v", err)
	}
	if !pruned || entry.SessionID != id {
		t.Fatalf("Prune = %+v pruned=%v, want the recorded entry of session %s", entry, pruned, id)
	}
	if sessionRecordsPath(t, id, worktree) {
		t.Fatal("the manifest still lists a checkout that is gone")
	}
}

// A caller retrying after a crash cannot know whether it did the cleanup.
func TestPruneIsIdempotentAndReportsWhetherAnythingWasRecorded(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	id, worktree := prunableSession(t, "retry")
	if err := os.RemoveAll(worktree); err != nil {
		t.Fatal(err)
	}
	if _, pruned, err := Prune(worktree); err != nil || !pruned {
		t.Fatalf("first Prune = pruned %v, err %v", pruned, err)
	}
	entry, pruned, err := Prune(worktree)
	if err != nil {
		t.Fatalf("second Prune: %v", err)
	}
	if pruned {
		t.Fatal("the second prune claimed to forget something that was already forgotten")
	}
	if entry.Path == "" {
		t.Fatalf("Prune = %+v, want the path it was asked about", entry)
	}
	// safety: a path no session ever recorded is the same success: nothing to do.
	unknown := filepath.Join(t.TempDir(), "never-existed")
	if _, pruned, err := Prune(unknown); err != nil || pruned {
		t.Fatalf("Prune of an unknown path = pruned %v, err %v", pruned, err)
	}
	if sessionRecordsPath(t, id, worktree) {
		t.Fatal("repeated prunes reinstated the entry")
	}
}

// Forgetting a worktree that is still there would strand it: present on disk,
// invisible to discovery, and holding its branch.
func TestPruneRefusesACheckoutThatStillExists(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	id, worktree := prunableSession(t, "still-here")

	_, _, err := Prune(worktree)
	if err == nil {
		t.Fatal("Prune forgot a worktree that is still on disk")
	}
	if !strings.Contains(err.Error(), "env remove") {
		t.Fatalf("the refusal does not name the verb that does this: %v", err)
	}
	if !sessionRecordsPath(t, id, worktree) {
		t.Fatal("a refused prune still edited the manifest")
	}
}

func TestPruneFreesTheBranchTheMissingWorktreeHeld(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("frees", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, added, err := AddRepository(session.ID, source, "feature-x", "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(added.Path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Prune(added.Path); err != nil {
		t.Fatalf("Prune: %v", err)
	}
	reclaimed := filepath.Join(t.TempDir(), "reclaimed")
	if _, err := git(source, "worktree", "add", reclaimed, "feature-x"); err != nil {
		t.Fatalf("the branch is still held by a worktree nothing can reach: %v", err)
	}
}
