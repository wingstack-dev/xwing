package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func buildXwing(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	bin := filepath.Join(t.TempDir(), "xwing")
	build := exec.Command("go", "build", "-o", bin, ".")
	build.Env = gitenv.Environ()
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("building xwing: %v\n%s", err, out)
	}
	return bin
}

// An XWING_HOME that does not exist is the state of a machine that has never run
// `xwing init`.
func TestInfoOnAFreshMachineEndToEnd(t *testing.T) {
	bin := buildXwing(t)
	home := filepath.Join(t.TempDir(), "never-created", ".xwing")
	// safety: a non-git source dir keeps the staleness probe silent and off the real checkout.
	env := append(gitenv.Environ(),
		"XWING_HOME="+home,
		"XWING_SOURCE_DIR="+t.TempDir())

	run := func(args ...string) (string, string, int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = env
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		code := 0
		if err := cmd.Run(); err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("running xwing %v: %v", args, err)
			}
			code = exit.ExitCode()
		}
		return stdout.String(), stderr.String(), code
	}

	stdout, stderr, code := run("info", "-o", "json")
	if code != 0 {
		t.Fatalf("info exited %d on a fresh machine: %s", code, stderr)
	}
	var got infoData
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("info -o json is not valid JSON: %v\n%s", err, stdout)
	}
	if got.Home != home {
		t.Errorf("home = %q, want %q", got.Home, home)
	}
	if got.Worktrees != filepath.Join(home, "worktrees") {
		t.Errorf("worktrees = %q, want it under %q", got.Worktrees, home)
	}
	if got.Sessions != filepath.Join(home, "envs") {
		t.Errorf("sessions = %q, want it under %q", got.Sessions, home)
	}
	if got.Environments != 0 {
		t.Errorf("environments = %d on a fresh machine", got.Environments)
	}
	if len(got.NextSteps) == 0 || got.About == "" {
		t.Errorf("fresh machine got an empty orientation: %s", stdout)
	}
	if stderr != "" {
		t.Errorf("info wrote to stderr, which would corrupt a piped read:\n%s", stderr)
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("info created %s as a side effect", home)
	}

	// safety: piped stdout defaults to JSON, so `xwing info | jq` works with no -o.
	stdout, _, code = run("info")
	if code != 0 {
		t.Fatalf("bare info exited %d", code)
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Errorf("piped info must default to JSON: %v\n%s", err, stdout)
	}

	stdout, _, code = run("info", "--for-agent")
	if code != 0 {
		t.Fatalf("info --for-agent exited %d", code)
	}
	if !strings.HasPrefix(stdout, "<!--") {
		t.Errorf("--for-agent must emit current discovery context:\n%s", stdout)
	}
	if !strings.Contains(stdout, filepath.Join(home, "envs", "<number>")) {
		t.Errorf("--for-agent must state this machine's path contract:\n%s", stdout)
	}

	if _, _, code = run("info", "--nope"); code == 0 {
		t.Error("an unknown flag must exit non-zero")
	}
	if _, _, code = run("info", "extra"); code == 0 {
		t.Error("a positional argument must exit non-zero")
	}
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("a run created %s as a side effect", home)
	}
}

func TestInfoJSONReadsLegacyStateWithoutMigrationOrLock(t *testing.T) {
	bin := buildXwing(t)
	home := t.TempDir()
	legacy := filepath.Join(home, "worktrees", "repo", "group-session")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, ".git"), []byte("gitdir: elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockSentinel := filepath.Join(home, "locks")
	if err := os.WriteFile(lockSentinel, []byte("must stay a file\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(bin, "info", "-o", "json")
	cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("info -o json touched the migration lock: %v\n%s", err, out)
	}
	var got infoData
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("info -o json emitted invalid JSON: %v\n%s", err, out)
	}
	if got.SessionCount != 1 || got.Environments != 1 {
		t.Fatalf("legacy inventory = %d sessions, %d repositories; want 1, 1", got.SessionCount, got.Environments)
	}
	if _, err := os.Stat(filepath.Join(home, "envs")); !os.IsNotExist(err) {
		t.Fatalf("info migrated legacy state into envs: %v", err)
	}
	if body, err := os.ReadFile(lockSentinel); err != nil || string(body) != "must stay a file\n" {
		t.Fatalf("info changed the lock sentinel: body=%q err=%v", body, err)
	}
}
