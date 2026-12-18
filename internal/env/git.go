package env

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// cancellation is process-wide rather than threaded through each call: "xwing
// stopped" means "git stopped" is a property of the process, not of any one call
// path. Reads are atomic so concurrent git calls are race-free.
var cancellation atomic.Pointer[context.Context]

// BindCancellation makes every subsequent git child die when ctx is done. It
// cannot help against SIGKILL; the children stay in xwing's process group so a
// group kill reaches them.
func BindCancellation(ctx context.Context) {
	if ctx == nil {
		return
	}
	cancellation.Store(&ctx)
}

func gitContext() context.Context {
	if ctx := cancellation.Load(); ctx != nil {
		return *ctx
	}
	return context.Background()
}

// gitWaitDelay bounds the wait for output pipes to close after the process is
// gone. A git command leaving a descendant holding stdout used to hang forever.
const gitWaitDelay = 10 * time.Second

// git runs `git -C dir args...` and returns trimmed combined output. The child
// stays in xwing's process group so a group kill aimed at xwing reaches it.
func git(dir string, args ...string) (string, error) {
	cmd := gitenv.CommandContext(gitContext(), dir, args...)
	cmd.WaitDelay = gitWaitDelay
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

// gitCleanup runs a bounded cleanup git command that survives cancellation of
// the parent operation context, so rollback completes after an interrupt.
func gitCleanup(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := gitenv.CommandContext(ctx, dir, args...)
	cmd.WaitDelay = gitWaitDelay
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w\n%s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func topLevel(path string) (string, error) {
	return git(path, "rev-parse", "--show-toplevel")
}

// mainCheckout returns the primary working tree owning the worktree at path --
// the safe cwd from which to remove any worktree.
func mainCheckout(path string) (string, error) {
	common, err := git(path, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return "", err
	}
	return filepath.Dir(common), nil
}

// orphanedCheckout reports whether path is a linked worktree whose repository
// is gone: its .git file names a gitdir that no longer exists. No git command
// can run inside such a checkout, and there is nothing left to unregister, so
// removal has to delete the directory itself. A full clone (.git is a
// directory) or a checkout whose gitdir still exists, however damaged, is never
// an orphan, so partial metadata loss and unrelated git failures keep surfacing
// as themselves.
func orphanedCheckout(path string) bool {
	gitdir, ok := linkedGitDir(path)
	if !ok {
		return false
	}
	_, statErr := os.Lstat(gitdir)
	return os.IsNotExist(statErr)
}

// linkedGitDir returns the per-worktree git directory a linked worktree's .git
// file names. A full clone or an unreadable checkout reports false.
func linkedGitDir(path string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		return "", false
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return "", false
	}
	gitdir = strings.TrimSpace(gitdir)
	if gitdir == "" {
		return "", false
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(path, gitdir)
	}
	return gitdir, true
}

// gitAddLock is the lock reason `git worktree add` writes before checkout and
// removes once checkout finishes. git translates it, so a non-English locale
// writes another word and the worktree reads as a person's lock.
const gitAddLock = "initializing"

// interruptedAdd reports whether the worktree at path still carries the lock
// git holds while `git worktree add` runs, and when git wrote it. A lock with
// any other reason is a person's and reports false.
func interruptedAdd(path string) (time.Time, bool) {
	gitdir, ok := linkedGitDir(path)
	if !ok {
		return time.Time{}, false
	}
	lock := filepath.Join(gitdir, "locked")
	data, err := os.ReadFile(lock)
	if err != nil || strings.TrimSpace(string(data)) != gitAddLock {
		return time.Time{}, false
	}
	info, err := os.Stat(lock)
	if err != nil {
		return time.Time{}, false
	}
	return info.ModTime(), true
}

// removeWorktree unregisters and deletes a worktree; force discards its
// changes. git refuses any locked worktree unless --force is doubled, and the
// second --force is passed only for an interrupted add, so a person's lock
// still stops removal.
func removeWorktree(source, path string, force bool) error {
	args := []string{"worktree", "remove", path}
	if force {
		args = append(args, "--force")
		if _, interrupted := interruptedAdd(path); interrupted {
			args = append(args, "--force")
		}
	}
	_, err := git(source, args...)
	return err
}

// orphanError is the refusal for an orphaned checkout without --force: the
// uncommitted-work guard cannot run, so the operator has to opt in.
func orphanError(path, source string) error {
	if source != "" {
		return fmt.Errorf("%s: its source repository %s is gone, so uncommitted work cannot be checked; pass --force to delete the orphaned checkout", path, source)
	}
	return fmt.Errorf("%s: its source repository is gone, so uncommitted work cannot be checked; pass --force to delete the orphaned checkout", path)
}

func branchExists(repoPath, branch string) bool {
	_, err := git(repoPath, "rev-parse", "--verify", "refs/heads/"+branch)
	return err == nil
}

// defaultBranch prefers origin's advertised default, then main, then master, then
// whatever HEAD names.
func defaultBranch(repoPath string) string {
	if out, err := git(repoPath, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if _, name, ok := strings.Cut(out, "/"); ok && name != "" {
			return name
		}
	}
	for _, b := range []string{"main", "master"} {
		if branchExists(repoPath, b) {
			return b
		}
	}
	if out, err := git(repoPath, "rev-parse", "--abbrev-ref", "HEAD"); err == nil && out != "" {
		return out
	}
	return "main"
}

// DefaultBranch returns the repository's default branch name.
func (r RepositoryState) DefaultBranch() string {
	return defaultBranch(r.Source)
}

// What removal did with a worktree's branch. Entry.BranchFate carries one of
// these, and the empty string when the worktree held no branch.
const (
	BranchDeleted      = "deleted"
	BranchUnmerged     = "unmerged"
	BranchKept         = "kept"
	BranchIsDefault    = "default-branch"
	BranchDeleteFailed = "delete-failed"
)

// releaseBranch deletes branch from source when source's merge target already
// contains it, so a landed environment does not leave its branch behind, and
// reports what it did. Containment is read from the last fetch, so a branch
// merged on the forge since then reads as unmerged.
func releaseBranch(source, branch string, keep bool) string {
	if source == "" || branch == "" {
		return ""
	}
	if keep {
		return BranchKept
	}
	if branch == defaultBranch(source) {
		return BranchIsDefault
	}
	if _, err := git(source, "merge-base", "--is-ancestor", "refs/heads/"+branch, mergeTarget(source)); err != nil {
		return BranchUnmerged
	}
	if _, err := git(source, "branch", "-D", branch); err != nil {
		return BranchDeleteFailed
	}
	return BranchDeleted
}

// ValidateTaskBranch reserves the repository's default branch for its primary checkout.
// The default branch remains valid as the base of a separate task branch.
func ValidateTaskBranch(repoPath, branch string) error {
	if defaultName := defaultBranch(repoPath); branch == defaultName {
		return fmt.Errorf("refusing default branch %q for an environment worktree; choose a task branch and keep %q as its base", branch, defaultName)
	}
	return nil
}

// worktreeClean excludes ignored files, so a worktree holding only wired-in
// environment artifacts still reads as clean.
func worktreeClean(path string) (bool, error) {
	out, err := git(path, "--no-optional-locks", "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) == "", nil
}

// currentBranch returns "" when the worktree is detached or unreadable.
func currentBranch(path string) string {
	out, err := git(path, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil || out == "HEAD" {
		return ""
	}
	return out
}

func shortHead(path string) string {
	if oid, ok := readHeadOID(path); ok && len(oid) >= 7 {
		return oid[:7]
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return ""
	}
	out, err := git(path, "rev-parse", "--short", "HEAD")
	if err != nil {
		return ""
	}
	return out
}

// mergeTarget is the ref a branch is compared against: origin's default branch
// when its remote-tracking ref exists, else the local default branch.
func mergeTarget(source string) string {
	name := defaultBranch(source)
	if _, err := git(source, "show-ref", "--verify", "refs/remotes/origin/"+name); err == nil {
		return "origin/" + name
	}
	return name
}

// orphanState describes what deleting an orphaned worktree loses: with its
// repository gone, its commits are unrecoverable and its files are the only
// remaining copy of the work. The loss is for people; the fingerprint, a digest
// of every entry's path, mode, size and modification time, each file's bytes
// and each symlink's target, is what approval compares, so any edit changes it.
// A tree that cannot be read in full has no fingerprint, so gc can never
// approve deleting it. Reading every file is costly, so only an approval path
// asks for the fingerprint; without fingerprint the walk reads metadata alone.
func orphanState(repo RepositoryState, fingerprint bool) (string, string) {
	gitdir, _ := linkedGitDir(repo.Path)
	files, bytes := 0, int64(0)
	digest := sha256.New()
	walkErr := filepath.WalkDir(repo.Path, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(repo.Path, path)
		fmt.Fprintf(digest, "%q %o %d %d\n", rel, info.Mode(), info.Size(), info.ModTime().UnixNano())
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(digest, "-> %q\n", target)
		case info.Mode().IsRegular():
			files++
			size, _, _ := fileUsage(info)
			bytes += size
			if !fingerprint {
				return nil
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			_, err = io.Copy(digest, file)
			file.Close()
			if err != nil {
				return err
			}
		}
		return nil
	})
	loss := fmt.Sprintf("%s's repository is gone (%s no longer exists), so its commits cannot be recovered and its %d files (%.1f MiB) in %s are the only remaining copy",
		repo.Name, gitdir, files, float64(bytes)/(1<<20), repo.Path)
	if walkErr != nil {
		return loss + fmt.Sprintf("; part of it cannot be read (%v), so gc cannot delete it", walkErr), ""
	}
	if !fingerprint {
		return loss, ""
	}
	return loss, hex.EncodeToString(digest.Sum(nil))
}
