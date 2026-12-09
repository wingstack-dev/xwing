package env

import (
	"fmt"
	"strconv"
	"strings"
)

func BranchCheckout(repoArg, branch string) (string, error) {
	repo, _, err := ResolveRepo(repoArg)
	if err != nil {
		return "", err
	}
	out, err := git(repo, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	var path string
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			path = strings.TrimPrefix(line, "worktree ")
		case line == "branch refs/heads/"+branch:
			return path, nil
		}
	}
	return "", nil
}

// ReleaseBranchCheckout safely frees a branch from a non-Xwing checkout.
// The primary checkout is switched to its default branch; linked worktrees are
// unregistered. Dirty checkouts are never modified.
func ReleaseBranchCheckout(repoArg, branch string) error {
	repo, _, err := ResolveRepo(repoArg)
	if err != nil {
		return err
	}
	checkout, err := BranchCheckout(repo, branch)
	if err != nil || checkout == "" {
		return err
	}
	clean, err := worktreeClean(checkout)
	if err != nil {
		return err
	}
	if !clean {
		return fmt.Errorf("%s has uncommitted changes; refusing to take over %q", checkout, branch)
	}
	primary, err := mainCheckout(repo)
	if err != nil {
		return err
	}
	if samePath(primary, checkout) {
		fallback := defaultBranch(repo)
		if fallback == branch {
			return fmt.Errorf("%q is the primary checkout's default branch; use --copy", branch)
		}
		_, err = git(checkout, "switch", fallback)
		return err
	}
	_, err = git(primary, "worktree", "remove", checkout)
	return err
}

// FetchPullRequest materializes GitHub's pull head as a local branch.
func FetchPullRequest(repoArg string, number int, branch string) error {
	repo, _, err := ResolveRepo(repoArg)
	if err != nil {
		return err
	}
	if number <= 0 {
		return fmt.Errorf("pull request number must be positive")
	}
	_, err = git(repo, "fetch", "origin", "+pull/"+strconv.Itoa(number)+"/head:refs/heads/"+branch)
	return err
}

// RemoteURL returns origin's configured URL for repository matching.
func RemoteURL(repoArg string) (string, error) {
	repo, _, err := ResolveRepo(repoArg)
	if err != nil {
		return "", err
	}
	return git(repo, "remote", "get-url", "origin")
}

// NextCopyBranch returns branch-cp, then branch-cp2, and so on.
func NextCopyBranch(repoArg, branch string) (string, error) {
	repo, _, err := ResolveRepo(repoArg)
	if err != nil {
		return "", err
	}
	for n := 1; ; n++ {
		candidate := branch + "-cp"
		if n > 1 {
			candidate += strconv.Itoa(n)
		}
		if !branchExists(repo, candidate) {
			return candidate, nil
		}
	}
}
