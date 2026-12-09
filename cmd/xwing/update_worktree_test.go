package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestAddWorktreeBuildsRevWithoutMovingHead(t *testing.T) {
	for _, tool := range []string{"git", "go"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}

	repo := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		full := append([]string{
			"-C", repo,
			"-c", "user.name=t", "-c", "user.email=t@t",
			"-c", "commit.gpgsign=false",
		}, args...)
		cmd := exec.Command("git", full...)
		cmd.Env = gitenv.Environ()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	writeMain := func(version string) {
		t.Helper()
		p := filepath.Join(repo, "cmd", "xwing", "main.go")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		src := "package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"" + version + "\") }\n"
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	git("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module buildtarget\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeMain("v1-old")
	git("add", "-A")
	git("commit", "-q", "-m", "v1")
	oldRev := git("rev-parse", "HEAD")

	writeMain("v2-new")
	git("add", "-A")
	git("commit", "-q", "-m", "v2")
	headBefore := git("rev-parse", "HEAD")
	if oldRev == headBefore {
		t.Fatal("test setup: the two commits share a hash")
	}

	wt, cleanup, err := addWorktree(repo, oldRev)
	if err != nil {
		t.Fatalf("addWorktree: %v", err)
	}

	// safety: the checkout's HEAD must not have moved to build the older rev.
	if got := git("rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("source HEAD moved: %s != %s", got, headBefore)
	}
	if got := gitOutOrFail(t, wt, "rev-parse", "HEAD"); got != oldRev {
		t.Fatalf("worktree HEAD = %s, want the old rev %s", got, oldRev)
	}

	gobin := t.TempDir()
	install := exec.Command("go", "install", "./cmd/xwing")
	install.Dir = wt
	install.Env = append(gitenv.Environ(), "GOBIN="+gobin)
	if out, err := install.CombinedOutput(); err != nil {
		t.Fatalf("go install from worktree: %v\n%s", err, out)
	}
	out, err := exec.Command(filepath.Join(gobin, "xwing")).Output()
	if err != nil {
		t.Fatalf("running installed binary: %v", err)
	}
	if got := strings.TrimSpace(string(out)); got != "v1-old" {
		t.Fatalf("installed binary printed %q, want the built rev's %q", got, "v1-old")
	}

	cleanup()

	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree dir survived cleanup: %v", err)
	}
	if list := git("worktree", "list"); strings.Contains(list, wt) {
		t.Errorf("worktree still registered after cleanup:\n%s", list)
	}
	if got := git("rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("source HEAD moved after cleanup: %s != %s", got, headBefore)
	}
}

func gitOutOrFail(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitenv.Environ()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git -C %s %v: %v", dir, args, err)
	}
	return strings.TrimSpace(string(out))
}
