package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestInstallHooksPointsRepoAtItsOwnHooksDir(t *testing.T) {
	requireTools(t)
	r := newHookRepo(t)

	if _, err := r.install(""); err != nil {
		t.Fatalf("install-hooks failed: %v", err)
	}

	got := trimNLstr(r.git("config", "--local", "core.hooksPath"))
	if !samePath(t, got, filepath.Join(r.dir, ".git", "hooks")) {
		t.Fatalf("core.hooksPath = %q, want the repo's .git/hooks", got)
	}

	fwd := filepath.Join(r.dir, ".git", "hooks", "prepare-commit-msg")
	info, err := os.Stat(fwd)
	if err != nil {
		t.Fatalf("forwarder not installed: %v", err)
	}
	if info.Mode()&0o111 == 0 {
		t.Fatal("forwarder is not executable")
	}
	data, err := os.ReadFile(fwd)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Installed by bin/install-hooks.sh") {
		t.Fatal("forwarder lacks the management marker")
	}
}

func TestInstallHooksCommitRunsGlobalHookThroughForwarder(t *testing.T) {
	requireTools(t)
	r := newHookRepo(t)

	if _, err := r.install(""); err != nil {
		t.Fatalf("install-hooks failed: %v", err)
	}
	r.write("f.txt", "x\n")
	r.git("add", "f.txt")
	r.git("commit", "-q", "-m", "change")

	body := r.git("log", "-1", "--format=%B")
	if !strings.Contains(body, "[JIRA-1]") {
		t.Fatalf("commit message %q missing the global hook's suffix", body)
	}
}

func TestInstallHooksCommitBlockedByFailingPreCommit(t *testing.T) {
	requireTools(t)
	r := newHookRepo(t)

	if _, err := r.install(""); err != nil {
		t.Fatalf("install-hooks failed: %v", err)
	}
	r.writeHook("pre-commit", "#!/bin/sh\n# Installed by sparkwing\nexit 1\n")

	before := trimNLstr(r.git("rev-parse", "HEAD"))
	r.write("f.txt", "x\n")
	r.git("add", "f.txt")
	if err := r.tryGit("commit", "-q", "-m", "blocked"); err == nil {
		t.Fatal("commit succeeded despite a failing pre-commit hook")
	}
	if after := trimNLstr(r.git("rev-parse", "HEAD")); after != before {
		t.Fatal("a commit landed despite the failing pre-commit hook")
	}

	r.writeHook("pre-commit", "#!/bin/sh\n# Installed by sparkwing\nexit 0\n")
	r.git("commit", "-q", "-m", "unblocked")
}

func TestInstallHooksIdempotent(t *testing.T) {
	requireTools(t)
	r := newHookRepo(t)

	if _, err := r.install(""); err != nil {
		t.Fatalf("first install failed: %v", err)
	}
	fwd := filepath.Join(r.dir, ".git", "hooks", "prepare-commit-msg")
	first, err := os.ReadFile(fwd)
	if err != nil {
		t.Fatal(err)
	}
	cfg1 := r.git("config", "--local", "core.hooksPath")

	if _, err := r.install(""); err != nil {
		t.Fatalf("second install failed: %v", err)
	}
	second, err := os.ReadFile(fwd)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Fatal("forwarder content changed on re-run")
	}
	if cfg2 := r.git("config", "--local", "core.hooksPath"); cfg1 != cfg2 {
		t.Fatalf("core.hooksPath changed on re-run: %q -> %q", cfg1, cfg2)
	}
}

func TestInstallHooksLeavesUnmanagedHookAlone(t *testing.T) {
	requireTools(t)
	r := newHookRepo(t)
	custom := "#!/bin/sh\necho hand-written\n"
	r.writeHook("prepare-commit-msg", custom)

	out, err := r.install("")
	if err != nil {
		t.Fatalf("install-hooks failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, "skipped forwarder prepare-commit-msg") {
		t.Fatalf("output missing the skip warning:\n%s", out)
	}
	data, err := os.ReadFile(filepath.Join(r.dir, ".git", "hooks", "prepare-commit-msg"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != custom {
		t.Fatal("hand-written hook was overwritten")
	}
}

func TestInstallHooksInvokesSparkwingInstaller(t *testing.T) {
	requireTools(t)
	r := newHookRepo(t)
	r.write(".sparkwing/sparkwing.yaml", "pipelines:\n  - name: gate\n    entrypoint: Gate\n    on:\n      pre_commit: {}\n")

	stubDir := t.TempDir()
	stub := "#!/bin/sh\necho \"$@\" >\"$(dirname \"$0\")/args\"\n"
	if err := os.WriteFile(filepath.Join(stubDir, "sparkwing"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}

	out, err := r.install(stubDir)
	if err != nil {
		t.Fatalf("install-hooks failed: %v\n%s", err, out)
	}
	args, err := os.ReadFile(filepath.Join(stubDir, "args"))
	if err != nil {
		t.Fatalf("sparkwing installer was not invoked: %v", err)
	}
	got := trimNLstr(string(args))
	if !strings.HasPrefix(got, "pipeline hooks install --repo ") {
		t.Fatalf("sparkwing invoked with %q, want pipeline hooks install --repo <main checkout>", got)
	}
	if !samePath(t, strings.TrimPrefix(got, "pipeline hooks install --repo "), r.dir) {
		t.Fatalf("sparkwing --repo target %q, want the main checkout %q", got, r.dir)
	}
}

func TestInstallHooksFromLinkedWorktreeWiresSharedGitDir(t *testing.T) {
	requireTools(t)
	r := newHookRepo(t)
	wt := filepath.Join(filepath.Dir(r.dir), "wt")
	r.git("worktree", "add", "-q", "-b", "wt-branch", wt)

	cmd := exec.Command("bash", "bin/install-hooks.sh")
	cmd.Dir = wt
	cmd.Env = r.env("")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("install-hooks in worktree failed: %v\n%s", err, out)
	}

	if _, err := os.Stat(filepath.Join(r.dir, ".git", "hooks", "prepare-commit-msg")); err != nil {
		t.Fatalf("forwarder missing from the shared .git/hooks: %v", err)
	}
	got := trimNLstr(r.git("config", "--local", "core.hooksPath"))
	if !samePath(t, got, filepath.Join(r.dir, ".git", "hooks")) {
		t.Fatalf("core.hooksPath = %q, want the shared .git/hooks", got)
	}
}

// hookRepo mirrors the shared Git hook layout the script works around: global
// core.hooksPath pointing at a dir holding an executable prepare-commit-msg.
type hookRepo struct {
	t         *testing.T
	dir       string
	globalCfg string
}

func newHookRepo(t *testing.T) *hookRepo {
	t.Helper()
	script := readScript(t, "install-hooks.sh")
	base := t.TempDir()

	globalHooks := filepath.Join(base, "global-hooks")
	if err := os.MkdirAll(globalHooks, 0o755); err != nil {
		t.Fatal(err)
	}
	// safety: the fake global hook appends a visible suffix so tests can observe it firing.
	pcm := "#!/bin/sh\nprintf ' [JIRA-1]' >>\"$1\"\n"
	if err := os.WriteFile(filepath.Join(globalHooks, "prepare-commit-msg"), []byte(pcm), 0o755); err != nil {
		t.Fatal(err)
	}

	r := &hookRepo{t: t, dir: filepath.Join(base, "repo"), globalCfg: filepath.Join(base, "gitconfig")}
	cfg := "[user]\n\tname = t\n\temail = t@t\n" +
		"[commit]\n\tgpgsign = false\n" +
		"[init]\n\tdefaultBranch = main\n" +
		"[core]\n\thooksPath = " + globalHooks + "\n"
	if err := os.WriteFile(r.globalCfg, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	r.git("init", "-q")
	r.write("bin/install-hooks.sh", string(script))
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "base")
	return r
}

func (r *hookRepo) env(pathPrefix string) []string {
	env := append(gitenv.Environ(),
		"GIT_CONFIG_GLOBAL="+r.globalCfg,
		"GIT_CONFIG_SYSTEM=/dev/null",
	)
	if pathPrefix != "" {
		env = append(env, "PATH="+pathPrefix+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	return env
}

func (r *hookRepo) install(pathPrefix string) (string, error) {
	cmd := exec.Command("bash", "bin/install-hooks.sh")
	cmd.Dir = r.dir
	cmd.Env = r.env(pathPrefix)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *hookRepo) git(args ...string) string {
	r.t.Helper()
	out, err := r.gitOutput(args...)
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return out
}

func (r *hookRepo) tryGit(args ...string) error {
	_, err := r.gitOutput(args...)
	return err
}

func (r *hookRepo) gitOutput(args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", r.dir}, args...)...)
	cmd.Env = r.env("")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *hookRepo) write(rel, content string) {
	r.t.Helper()
	p := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *hookRepo) writeHook(name, content string) {
	r.t.Helper()
	p := filepath.Join(r.dir, ".git", "hooks", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		r.t.Fatal(err)
	}
}

// macOS temp dirs live behind /var -> /private/var, so raw string equality
// misfires.
func samePath(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		return false
	}
	return ra == rb
}
