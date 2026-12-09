package env

import (
	"path/filepath"
	"testing"
)

func TestReleaseBranchCheckoutAndAdoptExistingBranch(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, _ := setupRemoteRepo(t)
	mustGit(t, repo, "switch", "-c", "feature/review-me")

	checkout, err := BranchCheckout(repo, "feature/review-me")
	if err != nil || !samePath(checkout, repo) {
		t.Fatalf("BranchCheckout = %q, %v", checkout, err)
	}
	if err := ReleaseBranchCheckout(repo, "feature/review-me"); err != nil {
		t.Fatal(err)
	}
	if got := currentBranch(repo); got != "main" {
		t.Fatalf("primary branch = %q, want main", got)
	}

	session, err := CreateWorkspace("xwing env adopt feature/review-me", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepository("id:"+session.ID, repo, "feature/review-me", "feature/review-me")
	if err != nil {
		t.Fatal(err)
	}
	if result.Branch != "feature/review-me" || len(session.Repositories) != 1 {
		t.Fatalf("adopted result = %+v session = %+v", result, session)
	}
	if got, _ := BranchCheckout(repo, "feature/review-me"); !samePath(got, result.Path) {
		t.Fatalf("adopted checkout = %q, want %q", got, result.Path)
	}
	if copyName, err := NextCopyBranch(repo, "feature/review-me"); err != nil || copyName != "feature/review-me-cp" {
		t.Fatalf("NextCopyBranch = %q, %v", copyName, err)
	}
}

func TestReleaseBranchCheckoutRefusesDirtyWork(t *testing.T) {
	repo, _ := setupRemoteRepo(t)
	mustGit(t, repo, "switch", "-c", "feature/dirty")
	writeFile(t, filepath.Join(repo, "dirty.txt"), "dirty\n")
	if err := ReleaseBranchCheckout(repo, "feature/dirty"); err == nil {
		t.Fatal("ReleaseBranchCheckout accepted dirty worktree")
	}
	if got := currentBranch(repo); got != "feature/dirty" {
		t.Fatalf("dirty checkout moved to %q", got)
	}
}

func TestFetchPullRequestCreatesReviewBranch(t *testing.T) {
	repo, remote := setupRemoteRepo(t)
	head := mustGit(t, repo, "rev-parse", "HEAD")
	mustGit(t, remote, "update-ref", "refs/pull/12/head", head)
	if err := FetchPullRequest(repo, 12, "review/pr-12"); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, repo, "rev-parse", "review/pr-12"); got != head {
		t.Fatalf("review head = %q, want %q", got, head)
	}
}
