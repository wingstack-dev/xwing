package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func standaloneProjectTestDir(t *testing.T) string {
	t.Helper()
	// safety: keep standalone fixtures outside any environment enclosing TMPDIR.
	root, err := os.MkdirTemp("/tmp", "xwing-project-test-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	return root
}

func projectCommandFixture(t *testing.T) (string, string, []string) {
	t.Helper()
	root := standaloneProjectTestDir(t)
	project := filepath.Join(root, "project")
	for _, path := range []string{filepath.Join(project, "web"), filepath.Join(project, ".git"), filepath.Join(root, "config", "command-fixture")} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	manifest := `project: command-fixture
profiles: [local, prod]
variables:
  APP_MODE: {secret: false, default: fallback}
  APP_TOKEN: {required: true, secret: true}
commands:
  install: {argv: [sh, ../record.sh, install], dir: web}
  build: {argv: [sh, ../record.sh, build], dir: web}
  test: {argv: [sh, ../record.sh, test], dir: web}
  run: {argv: [sh, ../record.sh, run], dir: web}
  lint: {argv: [sh, ../record.sh, lint], dir: web, description: Check source}
`
	files := map[string]string{
		filepath.Join(project, ".xwing-env.yaml"):                               manifest,
		filepath.Join(project, "record.sh"):                                     "#!/bin/sh\nprintf '%s\\n' \"$PWD\" \"$APP_MODE\" \"${GIT_DIR-unbound}\" \"$@\"\nexit \"${APP_EXIT:-0}\"\n",
		filepath.Join(root, "config", "command-fixture", ".env-local"):          "APP_TOKEN=local-secret\nAPP_MODE=base\n",
		filepath.Join(root, "config", "command-fixture", ".env-prod-overrides"): "APP_MODE=production\n",
	}
	for path, body := range files {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	processEnv := append(os.Environ(), "HOME="+filepath.Join(root, "home"), "XDG_CONFIG_HOME="+filepath.Join(root, "config"), "XWING_SOURCE_DIR="+root, "XWING_HOME="+filepath.Join(root, "home"))
	return buildXwing(t), project, processEnv
}

func TestProjectCommandsExecuteDeclaredArgvAndProfiles(t *testing.T) {
	bin, project, processEnv := projectCommandFixture(t)
	web, err := filepath.EvalSymlinks(filepath.Join(project, "web"))
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"install", "build", "test", "run"} {
		t.Run(action, func(t *testing.T) {
			literal := "$(touch should-not-exist) $APP_TOKEN"
			cmd := exec.Command(bin, "app", action, "--profile", "prod", "-o", "plain", "--", literal, "--profile", "child")
			cmd.Dir, cmd.Env = web, append(processEnv, "GIT_DIR=/not/the/project")
			out, err := cmd.CombinedOutput()
			want := web + "\nproduction\nunbound\n" + action + "\n" + literal + "\n--profile\nchild\n"
			if err != nil || string(out) != want {
				t.Fatalf("%s: %v\noutput %q\nwant %q", action, err, out, want)
			}
			if _, err := os.Stat(filepath.Join(web, "should-not-exist")); !os.IsNotExist(err) {
				t.Fatal("argv was interpreted by an implicit shell")
			}
		})
	}
}

func TestProjectCommandsDiscoveryPreviewAndCustomCommand(t *testing.T) {
	bin, project, processEnv := projectCommandFixture(t)
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir, cmd.Env = project, processEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	out := run("app", "commands", "--limit", "2", "-o", "json")
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 3 || !strings.Contains(lines[2], `"total":5`) {
		t.Fatalf("bounded listing: %s", out)
	}
	for _, line := range lines {
		if !json.Valid([]byte(line)) {
			t.Fatalf("invalid NDJSON: %s", line)
		}
	}
	out = run("app", "commands", "--name", "lint", "-o", "json")
	if !strings.Contains(string(out), `"argv":["sh","../record.sh","lint"]`) {
		t.Fatalf("selected declaration: %s", out)
	}
	out = run("app", "run", "--command", "lint", "-o", "json")
	if !strings.Contains(string(out), `"kind":"output"`) || !strings.Contains(string(out), `"code":0`) || !strings.Contains(string(out), "lint\\n") {
		t.Fatalf("custom command stream: %s", out)
	}
	out = run("app", "build", "--dry-run", "--output", "json", "--", "literal")
	var preview projectCommandRecord
	if err := json.Unmarshal(out, &preview); err != nil || !preview.DryRun || preview.Argv[len(preview.Argv)-1] != "literal" {
		t.Fatalf("preview: %v: %s", err, out)
	}
	if strings.Contains(string(out), "local-secret") {
		t.Fatal("preview exposed a resolved secret")
	}
}

func TestProjectCommandsPreserveFailureAndValidateBeforeExecution(t *testing.T) {
	bin, project, processEnv := projectCommandFixture(t)
	cmd := exec.Command(bin, "app", "test", "-o", "json")
	cmd.Dir, cmd.Env = project, append(processEnv, "APP_EXIT=23")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 23 || !strings.Contains(string(out), `"code":23`) {
		t.Fatalf("child failure: %v: %s", err, out)
	}
	for _, args := range [][]string{
		{"app", "build", "--output", "invalid"},
		{"app", "build", "--profile", "missing"},
		{"app", "build", "--path", project, "--session", "missing"},
		{"app", "run", "--command", "missing"},
	} {
		cmd := exec.Command(bin, args...)
		cmd.Dir, cmd.Env = project, processEnv
		out, err := cmd.CombinedOutput()
		if err == nil || strings.Contains(string(out), "base\\n") || strings.Contains(string(out), "local-secret") {
			t.Fatalf("invalid invocation executed or exposed config: %v: %s", err, out)
		}
	}
}

func TestProjectCommandsSelectSessionRepository(t *testing.T) {
	bin := buildXwing(t)
	t.Setenv("XWING_HOME", t.TempDir())
	repo := initWorkspaceRepo(t, filepath.Join(t.TempDir(), "app"))
	if err := os.WriteFile(filepath.Join(repo, ".xwing-env.yaml"), []byte("project: fixture\nprofiles: [local]\ncommands:\n  test: {argv: [pwd]}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "add", ".xwing-env.yaml")
	gitForEnvCLI(t, repo, "commit", "-m", "declare command")
	session, _, err := env.CreateSession("commands", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := env.AddRepository(session.ID, repo, "work", "main")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "app", "test", "--session", session.ID, "--repo", result.Repo, "-o", "plain")
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	want, _ := filepath.EvalSymlinks(result.Path)
	if err != nil || strings.TrimSpace(string(out)) != want {
		t.Fatalf("session command: %v: %s", err, out)
	}
}

func TestProjectCommandsIgnoreAncestorStateDirectory(t *testing.T) {
	bin, project, processEnv := projectCommandFixture(t)
	if err := os.Mkdir(filepath.Join(filepath.Dir(project), ".xwing"), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "app", "test", "--path", project, "-o", "plain")
	cmd.Env = processEnv
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "test\n") {
		t.Fatalf("ordinary checkout under an Xwing state directory: %v: %s", err, out)
	}
}
