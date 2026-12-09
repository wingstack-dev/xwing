package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestInspectHealthReportsCoreWorktreeOnTheSource(t *testing.T) {
	source, worktree := healthFixtureRepo(t)
	session := env.Session{ID: "fixture", Repositories: []env.RepositoryState{
		{Name: "fixture", Source: source, Path: worktree, Branch: "ticket"},
	}}

	if _, found := findCheck(inspectHealth(session), "source.core-worktree"); found {
		t.Fatal("a clean source reported a fault")
	}

	healthFixtureGit(t, source, "config", "--local", "core.worktree", worktree)

	report := inspectHealth(session)
	check, found := findCheck(report, "source.core-worktree")
	if !found {
		t.Fatal("a source whose checkout resolves elsewhere was not reported")
	}
	if check.Status != "error" || report.Status != "error" {
		t.Errorf("check=%s report=%s, want both error (%s)", check.Status, report.Status, check.Message)
	}
}

// An empty core.worktree makes git itself refuse to read the repository, so the
// check cannot answer; reporting nothing would call a broken checkout healthy.
func TestInspectHealthReportsAnUnreadableSourceConfig(t *testing.T) {
	source, worktree := healthFixtureRepo(t)
	healthFixtureGit(t, source, "config", "--local", "core.worktree", "")
	session := env.Session{ID: "fixture", Repositories: []env.RepositoryState{
		{Name: "fixture", Source: source, Path: worktree, Branch: "ticket"},
	}}

	check, found := findCheck(inspectHealth(session), "source.core-worktree")
	if !found {
		t.Fatal("a source config git refuses to read was reported as healthy")
	}
	if check.Status != "attention" {
		t.Errorf("status = %q, want attention (%s)", check.Status, check.Message)
	}
}

func findCheck(report healthReport, code string) (healthCheck, bool) {
	for _, check := range report.Checks {
		if check.Code == code {
			return check, true
		}
	}
	return healthCheck{}, false
}

func healthFixtureRepo(t *testing.T) (source, worktree string) {
	t.Helper()
	root := t.TempDir()
	source = filepath.Join(root, "source")
	worktree = filepath.Join(root, "ticket")
	healthFixtureGit(t, root, "init", "--quiet", source)
	healthFixtureGit(t, source, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"commit", "--quiet", "--allow-empty", "-m", "fixture")
	healthFixtureGit(t, source, "worktree", "add", "--quiet", "-b", "ticket", worktree)
	return source, worktree
}

// healthFixtureGit differs from the package's other git helpers by pinning the
// global and system config away: a machine that signs commits or installs hooks
// for every repository would otherwise decide whether this fixture builds.
func healthFixtureGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(gitenv.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestInspectHealthRecognizesAppOwnedDependencies(t *testing.T) {
	source, worktree := healthFixtureRepo(t)
	session := env.Session{ID: "fixture", Repositories: []env.RepositoryState{{Name: "fixture", Source: source, Path: worktree, Branch: "ticket"}}}
	for name, content := range map[string]string{"pnpm-lock.yaml": "lockfileVersion: 9\n", ".xwing-env.yaml": "project: fixture\ncommands:\n  install:\n    argv: [node, scripts/setup-worktree.ts]\n"} {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	report := inspectHealth(session)
	if _, found := findCheck(report, "dependencies.unconfigured"); found {
		t.Fatal("app-owned root requested a duplicate installer")
	}
	if _, found := findCheck(report, "dependencies.app-missing"); !found || report.DependencyIssues != 1 {
		t.Fatalf("missing setup not reported: %+v", report)
	}
	if err := os.Mkdir(filepath.Join(worktree, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	report = inspectHealth(session)
	if _, found := findCheck(report, "dependencies.app-managed"); !found || report.DependencyIssues != 0 {
		t.Fatalf("present setup not reported: %+v", report)
	}
}

func TestInspectHealthDetectsInterruptedOperationsWithoutGitSubprocess(t *testing.T) {
	source, worktree := healthFixtureRepo(t)
	gitDir, ok := env.GitDir(worktree)
	if !ok {
		t.Fatalf("env.GitDir(%s) returned false", worktree)
	}
	if err := os.WriteFile(filepath.Join(gitDir, "MERGE_HEAD"), []byte("0123456789abcdef0123456789abcdef01234567\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	session := env.Session{ID: "fixture", Repositories: []env.RepositoryState{
		{Name: "fixture", Source: source, Path: worktree, Branch: "ticket"},
	}}
	report := inspectHealth(session)
	check, found := findCheck(report, "git.operation-interrupted")
	if !found || report.InterruptedOperations != 1 || check.Message != "merge" {
		t.Fatalf("interrupted check = (%+v, %v), count=%d", check, found, report.InterruptedOperations)
	}
}
