package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestDefaultBranchRefusalDoesNotCreateEnvironment(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	source := initWorkspaceRepo(t, filepath.Join(t.TempDir(), "app"))
	gitForEnvCLI(t, source, "checkout", "-b", "source-work")
	bin := buildXwing(t)
	for _, options := range [][]string{{"--branch", "main"}, {"--name", "main"}, {"--name", "task", "--branch", "main"}, {"--ticket", "main"}} {
		args := append([]string{"env", "create", "--repo", source, "--freshness", "off"}, options...)
		cmd := exec.Command(bin, args...)
		cmd.Env = os.Environ()
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "default branch") {
			t.Fatalf("%v: %v: %s", options, err, out)
		}
	}
	sessions, err := env.ListSessions("")
	if err != nil || len(sessions) != 0 {
		t.Fatalf("refusal created an environment: %+v %v", sessions, err)
	}
	if got := landingGitOutput(t, source, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Fatalf("refusal created a worktree: %s", got)
	}
}
