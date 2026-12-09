package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// A session whose setup failed before its first worktree has no path that
// `env remove` can name.
func TestEnvRemoveSessionReclaimsWholeSession(t *testing.T) {
	bin := buildXwing(t)
	home := filepath.Join(t.TempDir(), "xwing-home")
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "init", "-b", "main")
	gitForEnvCLI(t, repo, "config", "user.email", "t@example.com")
	gitForEnvCLI(t, repo, "config", "user.name", "Tester")
	gitForEnvCLI(t, repo, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "add", "README.md")
	gitForEnvCLI(t, repo, "commit", "-m", "initial")

	run := func(args ...string) (string, string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+t.TempDir())
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}
	mustRun := func(args ...string) string {
		t.Helper()
		stdout, stderr, err := run(args...)
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, stderr)
		}
		return stdout
	}

	branchList := func(branch string) string {
		t.Helper()
		cmd := exec.Command("git", "-C", repo, "branch", "--list", branch)
		cmd.Env = gitenv.Environ()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git branch --list %s: %v\n%s", branch, err, out)
		}
		return strings.TrimSpace(string(out))
	}

	var empty struct {
		Session env.Session `json:"session"`
	}
	if err := json.Unmarshal([]byte(mustRun("env", "create", "--name", "no-repos", "-o", "json")), &empty); err != nil {
		t.Fatal(err)
	}
	var removedEmpty struct {
		Session   string   `json:"session"`
		Worktrees []string `json:"worktrees"`
		Removed   bool     `json:"removed"`
	}
	if err := json.Unmarshal([]byte(mustRun("env", "remove", "--session", "no-repos", "-o", "json")), &removedEmpty); err != nil {
		t.Fatal(err)
	}
	if !removedEmpty.Removed || removedEmpty.Session != empty.Session.ID || len(removedEmpty.Worktrees) != 0 {
		t.Fatalf("repository-less session removal = %+v", removedEmpty)
	}
	if _, statErr := os.Stat(filepath.Join(home, "sessions", empty.Session.ID)); !os.IsNotExist(statErr) {
		t.Fatalf("session directory survived removal: %v", statErr)
	}

	var withRepo struct {
		Session env.Session `json:"session"`
	}
	if err := json.Unmarshal([]byte(mustRun("env", "create", "--name", "held", "-o", "json")), &withRepo); err != nil {
		t.Fatal(err)
	}
	mustRun("env", "add", "--session", "held", "--repo", repo, "--branch", "held-work", "-o", "json")
	var removed struct {
		Worktrees       []string `json:"worktrees"`
		BranchesDeleted []string `json:"branches_deleted"`
	}
	if err := json.Unmarshal([]byte(mustRun("env", "remove", "--session", "held", "-o", "json")), &removed); err != nil {
		t.Fatal(err)
	}
	if len(removed.BranchesDeleted) != 1 || removed.BranchesDeleted[0] != "held-work" {
		t.Fatalf("branches_deleted = %+v, want the merged branch", removed.BranchesDeleted)
	}
	if branches := branchList("held-work"); branches != "" {
		t.Fatalf("merged branch survived removal: %q", branches)
	}

	// safety: the pretty line is where a wrong reason would be read, and JSON assertions
	// never see it.
	if pretty := mustRun("env", "create", "--name", "pretty-check", "-o", "json"); pretty == "" {
		t.Fatal("creating the pretty-check session produced nothing")
	}
	mustRun("env", "add", "--session", "pretty-check", "--repo", repo, "--branch", "pretty-work", "-o", "json")
	if out := mustRun("env", "remove", "--session", "pretty-check", "-o", "pretty"); !strings.Contains(out, "deleted branch pretty-work (already merged)") {
		t.Errorf("pretty removal output = %q", out)
	}

	mustRun("env", "create", "--name", "kept", "-o", "json")
	mustRun("env", "add", "--session", "kept", "--repo", repo, "--branch", "kept-work", "-o", "json")
	if err := json.Unmarshal([]byte(mustRun("env", "remove", "--session", "kept", "--keep-branch", "-o", "json")), &removed); err != nil {
		t.Fatal(err)
	}
	if len(removed.BranchesDeleted) != 0 {
		t.Fatalf("branches_deleted = %+v, want none under --keep-branch", removed.BranchesDeleted)
	}
	if branchList("kept-work") == "" {
		t.Fatal("--keep-branch deleted the branch anyway")
	}
	mustRun("env", "create", "--name", "unmerged", "-o", "json")
	var added struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(mustRun("env", "add", "--session", "unmerged", "--repo", repo, "--branch", "unmerged-work", "-o", "json")), &added); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(added.Path, "work.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, added.Path, "add", "work.txt")
	gitForEnvCLI(t, added.Path, "-c", "user.email=t@example.com", "-c", "user.name=Tester", "-c", "commit.gpgsign=false", "commit", "-m", "work")
	if out := mustRun("env", "remove", "--session", "unmerged", "-o", "pretty"); !strings.Contains(out, "kept branch unmerged-work (holds commits the merge target does not)") {
		t.Errorf("pretty removal output for an unmerged branch = %q", out)
	}
	if len(removed.Worktrees) != 1 {
		t.Fatalf("removed worktrees = %+v, want 1", removed.Worktrees)
	}
	if _, statErr := os.Stat(removed.Worktrees[0]); !os.IsNotExist(statErr) {
		t.Fatalf("worktree %s survived removal: %v", removed.Worktrees[0], statErr)
	}
	if _, _, err := run("env", "find", "--repo", repo, "-o", "json"); err == nil {
		if found := mustRun("env", "find", "--repo", repo, "-o", "json"); strings.Contains(found, "held") {
			t.Fatalf("removed session is still discoverable: %s", found)
		}
	}
	if _, stderr, err := run("env", "remove", "--session", "held", "/tmp/somewhere", "-o", "json"); err == nil ||
		!strings.Contains(stderr, "not both") {
		t.Fatalf("mixed target = %v, stderr %q", err, stderr)
	}
}
