// Package landing verifies a candidate before fast-forwarding a local checkout.
// Its advisory lock coordinates Xwing callers, not unrelated Git or file writes.
package landing

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// Request binds verification to an expected target commit and two checked-out
// branches. Verify runs under the repository's cooperating-landing lock.
type Request struct {
	Source, Candidate, Branch, CandidateBranch, ExpectedTarget string
	Push, DryRun                                               bool
	Verify                                                     func(context.Context) error
}

// Result records completed stages even when a later stage returns an error.
type Result struct {
	Source          string `json:"source"`
	Candidate       string `json:"candidate"`
	Branch          string `json:"branch"`
	Before          string `json:"before"`
	CandidateCommit string `json:"candidate_commit"`
	Verified        bool   `json:"verified"`
	Merged          bool   `json:"merged"`
	Pushed          bool   `json:"pushed"`
}

type checkout struct {
	root, common, branch, head string
}

// Run leaves verification failures untouched and never rolls back a completed
// fast-forward. A push failure returns Merged=true so callers can report it.
// DryRun performs read-only Git checks without verification or hooks.
func Run(ctx context.Context, req Request) (result Result, err error) {
	result.Source, result.Candidate, result.Branch = req.Source, req.Candidate, req.Branch
	if req.Source == "" || req.Candidate == "" || req.Branch == "" || req.CandidateBranch == "" || req.ExpectedTarget == "" {
		return result, errors.New("source, candidate, both branches, and expected target commit are required")
	}
	if !req.DryRun && req.Verify == nil {
		return result, errors.New("verification is required")
	}
	source, candidate, err := inspectPair(ctx, req)
	if err != nil {
		return result, err
	}
	if !req.DryRun {
		unlock, err := lock(source.common)
		if err != nil {
			return result, err
		}
		defer unlock()
		source, candidate, err = inspectPair(ctx, req)
		if err != nil {
			return result, err
		}
	}
	result.Source, result.Candidate = source.root, candidate.root
	result.Before, result.CandidateCommit = source.head, candidate.head
	var destination, remoteBefore string
	if req.Push {
		destination, err = pushDestination(ctx, source.root)
		if err != nil {
			return result, err
		}
		remoteBefore, err = remoteHead(ctx, source.root, destination, req.Branch)
		if err != nil {
			return result, err
		}
		if _, err := git(ctx, source.root, "merge-base", "--is-ancestor", remoteBefore, source.head); err != nil {
			return result, fmt.Errorf("origin target must be a known ancestor of the source commit: %w", err)
		}
	}
	if req.DryRun {
		return result, nil
	}
	if err := req.Verify(ctx); err != nil {
		return result, fmt.Errorf("verify candidate: %w", err)
	}
	currentSource, currentCandidate, err := inspectPair(ctx, req)
	if err != nil {
		return result, fmt.Errorf("recheck after verification: %w", err)
	}
	if currentSource != source || currentCandidate != candidate {
		return result, errors.New("checkout identity or commit changed during verification")
	}
	if req.Push {
		if err := checkRemote(ctx, source.root, destination, req.Branch, remoteBefore); err != nil {
			return result, fmt.Errorf("recheck after verification: %w", err)
		}
	}
	result.Verified = true
	_, mergeErr := git(ctx, source.root, "merge", "--ff-only", "--no-overwrite-ignore", "--", candidate.head)
	if mergeErr != nil {
		if head, err := git(context.WithoutCancel(ctx), source.root, "rev-parse", "HEAD"); err == nil && head == candidate.head && head != source.head {
			result.Merged = true
		}
		return result, fmt.Errorf("fast-forward: %w", mergeErr)
	}
	result.Merged = true
	landed, err := inspect(ctx, source.root)
	if err != nil {
		return result, fmt.Errorf("recheck source after fast-forward: %w", err)
	}
	if landed.branch != req.Branch || landed.head != candidate.head || landed.common != source.common {
		return result, errors.New("source changed while fast-forwarding")
	}
	if req.Push {
		if err := checkRemote(ctx, source.root, destination, req.Branch, remoteBefore); err != nil {
			return result, fmt.Errorf("recheck before push: %w", err)
		}
		if _, err := git(ctx, source.root, "push", "--no-follow-tags", "origin", candidate.head+":refs/heads/"+req.Branch); err != nil {
			return result, fmt.Errorf("push verified commit: %w", err)
		}
		result.Pushed = true
	}
	return result, nil
}

func inspectPair(ctx context.Context, req Request) (checkout, checkout, error) {
	source, err := inspect(ctx, req.Source)
	if err != nil {
		return source, checkout{}, fmt.Errorf("source: %w", err)
	}
	candidate, err := inspect(ctx, req.Candidate)
	if err != nil {
		return source, candidate, fmt.Errorf("candidate: %w", err)
	}
	if source.root == candidate.root || source.common != candidate.common {
		return source, candidate, errors.New("source and candidate must be distinct worktrees of the same repository")
	}
	if source.branch != req.Branch || candidate.branch != req.CandidateBranch {
		return source, candidate, errors.New("checked-out branch does not match the requested source or candidate branch")
	}
	if source.head != req.ExpectedTarget {
		return source, candidate, errors.New("source HEAD no longer matches the expected target commit")
	}
	if _, err := git(ctx, candidate.root, "merge-base", "--is-ancestor", source.head, candidate.head); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 {
			return source, candidate, fmt.Errorf("candidate does not contain the current %s tip %s; merge the updated %s into the candidate branch and retry", req.Branch, source.head, req.Branch)
		}
		return source, candidate, fmt.Errorf("check that the candidate contains the target commit: %w", err)
	}
	return source, candidate, nil
}

func inspect(ctx context.Context, path string) (checkout, error) {
	var state checkout
	abs, err := filepath.Abs(path)
	if err != nil {
		return state, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return state, err
	}
	root, err := git(ctx, abs, "rev-parse", "--show-toplevel")
	if err != nil {
		return state, err
	}
	state.root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return state, err
	}
	if state.root != abs {
		return state, errors.New("path must name the worktree root")
	}
	common, err := git(ctx, abs, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return state, err
	}
	state.common, err = filepath.EvalSymlinks(common)
	if err != nil {
		return state, err
	}
	state.branch, err = git(ctx, abs, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return state, fmt.Errorf("a checked-out branch is required: %w", err)
	}
	state.head, err = git(ctx, abs, "rev-parse", "HEAD")
	if err != nil {
		return state, err
	}
	status, err := git(ctx, abs, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return state, err
	}
	if status != "" {
		return state, errors.New("worktree has tracked or untracked changes")
	}
	tracked, err := git(ctx, abs, "ls-files", "-v", "-z")
	if err != nil {
		return state, err
	}
	for _, entry := range strings.Split(tracked, "\x00") {
		if len(entry) > 2 && (entry[0] == 'S' || entry[0] >= 'a' && entry[0] <= 'z') {
			return state, fmt.Errorf("tracked path is hidden from ordinary status checks: %q", entry[2:])
		}
	}
	for _, marker := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_LOG", "index.lock"} {
		name, err := git(ctx, abs, "rev-parse", "--path-format=absolute", "--git-path", marker)
		if err != nil {
			return state, err
		}
		if _, err := os.Lstat(name); err == nil {
			return state, fmt.Errorf("unfinished Git operation: %s", marker)
		} else if !os.IsNotExist(err) {
			return state, err
		}
	}
	return state, nil
}

func pushDestination(ctx context.Context, source string) (string, error) {
	out, err := git(ctx, source, "remote", "get-url", "--push", "--all", "origin")
	if err != nil {
		return "", err
	}
	if out == "" || strings.Contains(out, "\n") {
		return "", errors.New("origin must have exactly one push destination")
	}
	return out, nil
}

func checkRemote(ctx context.Context, source, destination, branch, expected string) error {
	head, err := remoteHead(ctx, source, destination, branch)
	if err != nil {
		return err
	}
	if head != expected {
		return errors.New("origin target branch changed during landing")
	}
	return nil
}

func remoteHead(ctx context.Context, source, destination, branch string) (string, error) {
	current, err := pushDestination(ctx, source)
	if err != nil {
		return "", err
	}
	if current != destination {
		return "", errors.New("origin push destination changed")
	}
	out, err := git(ctx, source, "ls-remote", "--exit-code", "--refs", "--", destination, "refs/heads/"+branch)
	if err != nil {
		return "", fmt.Errorf("read origin target branch: %w", err)
	}
	fields := strings.Fields(out)
	if len(fields) != 2 || fields[1] != "refs/heads/"+branch {
		return "", errors.New("origin target branch did not resolve to one commit")
	}
	return fields[0], nil
}

func lock(common string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(common, "xwing-landing.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("another Xwing landing holds this repository lock: %w", err)
	}
	return func() { _ = f.Close() }, nil
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := gitenv.CommandContext(ctx, dir, append([]string{"-c", "core.fsmonitor=false"}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("git %s: %s: %w", args[0], strings.TrimSpace(string(out)), err)
		}
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
