package gitenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvironStripsRepositoryBindingVars(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere/.git")
	t.Setenv("GIT_INDEX_FILE", "/elsewhere/.git/index")
	t.Setenv("GIT_WORK_TREE", "/elsewhere")
	// safety: non-binding variables must survive the scrub.
	t.Setenv("GIT_CONFIG_GLOBAL", "/tmp/gitconfig")
	t.Setenv("XWING_GITENV_PROBE", "kept")

	got := Environ()
	for _, kv := range got {
		for _, banned := range []string{"GIT_DIR=", "GIT_INDEX_FILE=", "GIT_WORK_TREE="} {
			if strings.HasPrefix(kv, banned) {
				t.Errorf("binding variable leaked through: %s", kv)
			}
		}
	}
	want := map[string]bool{
		"GIT_CONFIG_GLOBAL=/tmp/gitconfig": false,
		"XWING_GITENV_PROBE=kept":          false,
	}
	for _, kv := range got {
		if _, ok := want[kv]; ok {
			want[kv] = true
		}
	}
	for kv, seen := range want {
		if !seen {
			t.Errorf("non-binding variable dropped: %s", kv)
		}
	}
}

// A hook exports GIT_DIR, and a caller that also exports GIT_WORK_TREE hands the
// pair to everything it launches. `git init` under that pair records the work tree
// it was pointed at as core.worktree, and the primary checkout then resolves there
// instead of to itself. Linked worktrees are unaffected: git ignores core.worktree
// whenever GIT_COMMON_DIR is set. The first subtest is the positive control -- if it
// stops reproducing, git changed and this package's scrub can be reconsidered.
func TestEnvironPreventsCoreWorktreePoisoning(t *testing.T) {
	t.Run("inherited", func(t *testing.T) {
		primary, worktree := repoWithLinkedWorktree(t)
		bindHookEnvironment(t, primary, worktree)
		gitInit(t, worktree, os.Environ())
		if coreWorktree(t, primary) == "" {
			t.Fatal("git no longer writes core.worktree from an inherited GIT_DIR/GIT_WORK_TREE pair")
		}
	})
	t.Run("scrubbed", func(t *testing.T) {
		primary, worktree := repoWithLinkedWorktree(t)
		bindHookEnvironment(t, primary, worktree)
		gitInit(t, worktree, Environ())
		if got := coreWorktree(t, primary); got != "" {
			t.Fatalf("core.worktree = %q, want unset", got)
		}
	})
}

func repoWithLinkedWorktree(t *testing.T) (primary, worktree string) {
	t.Helper()
	root := t.TempDir()
	primary = filepath.Join(root, "primary")
	worktree = filepath.Join(root, "ticket")
	setup := append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	git(t, root, setup, "init", "--quiet", primary)
	git(t, primary, setup, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"-c", "core.hooksPath=/dev/null", "commit", "--quiet", "--allow-empty", "-m", "fixture")
	git(t, primary, setup, "worktree", "add", "--quiet", "-b", "ticket", worktree)
	return primary, worktree
}

// bindHookEnvironment reproduces what a process launched from a git hook inherits.
func bindHookEnvironment(t *testing.T, primary, worktree string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_DIR", filepath.Join(primary, ".git"))
	t.Setenv("GIT_WORK_TREE", worktree)
}

func gitInit(t *testing.T, dir string, environ []string) {
	t.Helper()
	cmd := exec.Command("git", "init", "--quiet")
	cmd.Dir = dir
	cmd.Env = environ
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init in %s: %v\n%s", dir, err, out)
	}
}

// coreWorktree reads the file rather than the repository so that the ambient
// GIT_DIR cannot redirect the lookup being verified.
func coreWorktree(t *testing.T, primary string) string {
	t.Helper()
	out, _ := exec.Command("git", "config", "--file", filepath.Join(primary, ".git", "config"), "--get", "core.worktree").Output()
	return strings.TrimSpace(string(out))
}

func git(t *testing.T, dir string, environ []string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = environ
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
