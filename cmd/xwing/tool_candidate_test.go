package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func TestCandidateCLIHookIsolationAndArgumentBoundary(t *testing.T) {
	processownertest.Require(t)
	bin := buildXwing(t)
	home := t.TempDir()
	wingHome := filepath.Join(home, ".xwing")
	repo := filepath.Join(home, "source")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "init", "-b", "main")
	gitForEnvCLI(t, repo, "config", "user.email", "t@example.invalid")
	gitForEnvCLI(t, repo, "config", "user.name", "Test")
	manifest := `project: fixture
tools:
  bitwing:
    install: [sh, install.sh]
    runtime: bitwing
`
	installer := "#!/bin/sh\nset -eu\ncp \"$XWING_TOOL_SOURCE/candidate.sh\" \"$XWING_TOOL_DEST\"\nchmod 755 \"$XWING_TOOL_DEST\"\n"
	script := "#!/bin/sh\ncase \"$2\" in exit7) exit 7;; exit42) exit 42;; signal) kill -TERM $$;; path) pwd; cat \"$3\"; exit 0;; esac\nprintf '%s\\n' \"$HOME\" \"$BITWING_DB\" \"$@\"\n"
	for name, body := range map[string]string{".xwing-env.yaml": manifest, "install.sh": installer, "candidate.sh": script} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitForEnvCLI(t, repo, "add", ".")
	gitForEnvCLI(t, repo, "commit", "-m", "initial")
	ambient := append(gitenv.Environ(), "HOME="+home, "XWING_HOME="+wingHome, "XWING_SOURCE_DIR="+filepath.Join(home, "absent"), "BITWING_DB=/production/ledger.db")
	run := func(ok bool, args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = ambient
		out, err := cmd.CombinedOutput()
		if (err == nil) != ok {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	run(true, "env", "create", "--name", "fixture", "--freshness", "off", "-o", "json")
	var attached env.Result
	if err := json.Unmarshal([]byte(run(true, "env", "add", "--session", "fixture", "--repo", repo, "--branch", "candidate", "-o", "json")), &attached); err != nil {
		t.Fatal(err)
	}
	var view candidateView
	if err := json.Unmarshal([]byte(run(true, "tool", "install", "--session", "fixture", "--repo", repo, "--output", "json")), &view); err != nil {
		t.Fatal(err)
	}
	if view.ArtifactDigest == "" || view.Profile != "bitwing" || view.Runtime.Database == "/production/ledger.db" {
		t.Fatalf("bad isolated candidate %+v", view)
	}
	launcher := exec.Command(view.Launcher, "version", "--help", "--output", "plain", "spaced argument", "--session", "child-value")
	launcher.Env = ambient
	out, err := launcher.CombinedOutput()
	if err != nil {
		t.Fatalf("launcher: %v %s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	want := []string{view.Runtime.Home, view.Runtime.Database, "version", "--help", "--output", "plain", "spaced argument", "--session", "child-value"}
	if strings.Join(lines, "|") != strings.Join(want, "|") {
		t.Fatalf("arguments or private environment changed: %q", out)
	}

	caller, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(caller, "relative.txt"), []byte("caller fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pathCommand := exec.Command(view.Launcher, "version", "path", "relative.txt")
	pathCommand.Env = ambient
	pathCommand.Dir = caller
	pathOutput, pathErr := pathCommand.CombinedOutput()
	if pathErr != nil || string(pathOutput) != caller+"\ncaller fixture\n" {
		t.Fatalf("caller directory or relative arguments changed: %v %q", pathErr, pathOutput)
	}
	data, err := os.ReadFile(filepath.Join(attached.Path, "candidate.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(attached.Path, "candidate.sh"), append(data, []byte("# edited\n")...), 0o600); err != nil {
		t.Fatal(err)
	}
	var stale candidateView
	if err = json.Unmarshal([]byte(run(true, "tool", "resolve", "--session", "fixture", "bitwing", "-o", "json")), &stale); err != nil {
		t.Fatal(err)
	}
	if !stale.Stale {
		t.Fatal("edited source not reported stale")
	}
	run(false, "tool", "install", "--session", "fixture", "--repo", repo, "-o", "invalid")
	run(false, "tool", "run", "--session", "fixture", "--tool", "bitwing", "--", "update")
	for _, test := range []struct {
		arg  string
		code int
	}{{"exit7", 7}, {"exit42", 42}} {
		cmd := exec.Command(view.Launcher, "version", test.arg)
		cmd.Env = ambient
		e := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(e, &exit) || exit.ExitCode() != test.code {
			t.Fatalf("%s: %v", test.arg, e)
		}
	}

	signalCommand := exec.Command(view.Launcher, "version", "signal")
	signalCommand.Env = ambient
	signalErr := signalCommand.Run()
	var signalExit *exec.ExitError
	if !errors.As(signalErr, &signalExit) {
		t.Fatalf("signal propagation: %v", signalErr)
	}
	wait, ok := signalExit.Sys().(syscall.WaitStatus)
	if !ok || !wait.Signaled() || wait.Signal() != syscall.SIGTERM {
		t.Fatalf("signal changed: %v", signalErr)
	}
	genericManifest := `project: fixture
tools:
  widget:
    install: [sh, install.sh]
`
	if err = os.WriteFile(filepath.Join(attached.Path, ".xwing-env.yaml"), []byte(genericManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	var generic candidateView
	if err = json.Unmarshal([]byte(run(true, "tool", "install", "--session", "fixture", "--repo", repo, "-o", "json")), &generic); err != nil {
		t.Fatal(err)
	}
	if generic.Profile != "build-only" || generic.Runtime.Supported {
		t.Fatalf("generic installer claims runtime support: %+v", generic)
	}
	refusal := run(false, "tool", "run", "--session", "fixture", "--tool", "widget", "--", "version")
	if !strings.Contains(refusal, "runtime") {
		t.Fatalf("generic runtime refusal: %s", refusal)
	}
	run(true, "tool", "resolve", "--session", "fixture", "widget", "-o", "json")
	run(true, "tool", "remove", "--session", "fixture", "--tool", "widget", "-o", "json")

	sparkManifest := "project: fixture\ntools:\n  sparkwing:\n    install: [sh, install.sh]\n    runtime: sparkwing\n"
	if err = os.WriteFile(filepath.Join(attached.Path, ".xwing-env.yaml"), []byte(sparkManifest), 0o600); err != nil {
		t.Fatal(err)
	}
	goRootCommand := exec.Command("go", "env", "GOROOT")
	goRootCommand.Env = append(os.Environ(), "GOWORK=off", "GOTOOLCHAIN=local")
	goRootOutput, goRootErr := goRootCommand.Output()
	if goRootErr != nil {
		t.Fatal(goRootErr)
	}
	ambient = append(ambient, "PATH="+filepath.Join(strings.TrimSpace(string(goRootOutput)), "bin")+string(os.PathListSeparator)+os.Getenv("PATH"))
	var spark candidateView
	if err = json.Unmarshal([]byte(run(true, "tool", "install", "--session", "fixture", "--repo", repo, "-o", "json")), &spark); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		args []string
		code int
	}{{[]string{"serve", "status"}, 1}, {[]string{"serve", "status", "--help"}, 0}} {
		if _, e := os.Stat(spark.RuntimeRoot); !os.IsNotExist(e) {
			t.Fatalf("runtime unexpectedly primed: %v", e)
		}
		command := exec.Command(spark.Launcher, test.args...)
		command.Env = ambient
		output, e := command.CombinedOutput()
		if command.ProcessState == nil || command.ProcessState.ExitCode() != test.code {
			t.Fatalf("read-only route: %v %s", e, output)
		}
		if _, e = os.Stat(spark.RuntimeRoot); !os.IsNotExist(e) {
			t.Fatalf("read-only route created runtime: %v", e)
		}
		if _, e = os.Stat(filepath.Join(wingHome, "notices")); !os.IsNotExist(e) {
			t.Fatalf("read-only route created notice stamps: %v", e)
		}
	}
	pidPath := filepath.Join(spark.Runtime.ToolHome, "dashboard.pid")
	if err = os.MkdirAll(filepath.Dir(pidPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(pidPath, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	statusCommand := exec.Command(spark.Launcher, "serve", "status")
	statusCommand.Env = ambient
	var diagnostics bytes.Buffer
	statusCommand.Stderr = &diagnostics
	statusOutput, statusErr := statusCommand.Output()
	var serviceExit *exec.ExitError
	if !errors.As(statusErr, &serviceExit) || serviceExit.ExitCode() != 2 {
		t.Fatalf("service exit lost: %v %s", statusErr, diagnostics.String())
	}
	var statusRecord map[string]any
	if err = json.Unmarshal(statusOutput, &statusRecord); err != nil || statusRecord["state"] != "unknown" {
		t.Fatalf("service status: %s %v", statusOutput, err)
	}
	if err = os.Remove(pidPath); err != nil {
		t.Fatal(err)
	}
	run(true, "tool", "remove", "--session", "fixture", "--tool", "sparkwing", "-o", "json")
	run(true, "tool", "remove", "--session", "fixture", "--tool", "bitwing", "-o", "json")
	if _, err = os.Stat(view.Launcher); !os.IsNotExist(err) {
		t.Fatal("launcher not removed")
	}
}

func TestCandidateInvalidModesAndHelpBeforeSessionLookup(t *testing.T) {
	bin := buildXwing(t)
	for _, args := range [][]string{{"tool", "install", "--session", "absent", "-o", "bad"}, {"tool", "list", "--session", "absent", "--help", "-o", "bad"}, {"tool", "install", "--session", "absent", "--rev", "HEAD"}} {
		stdout, stderr, code := runXwing(t, bin, args...)
		if code == 0 || stdout != "" || (!strings.Contains(stderr, "output") && !strings.Contains(stderr, "unknown flag")) {
			t.Fatalf("%v: %d %q %q", args, code, stdout, stderr)
		}
	}
	stdout, stderr, code := runXwing(t, bin, "tool", "list", "--session", "absent", "--help", "-o", "json")
	if code != 0 || !json.Valid([]byte(stdout)) {
		t.Fatalf("help: %d %s %s", code, stdout, stderr)
	}
}

func TestCandidateOptionLookingValueIsNotRewritten(t *testing.T) {
	bin := buildXwing(t)
	_, stderr, code := runXwing(t, bin, "tool", "list", "--session", "--output")
	if code == 0 || !strings.Contains(stderr, "--output") {
		t.Fatalf("literal session value was rewritten: %d %q", code, stderr)
	}
}

func TestCandidateStoreBindsLinuxRunningImage(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux running-image contract")
	}
	store, err := candidateStore()
	if err != nil {
		t.Fatal(err)
	}
	if store.Manager != "/proc/self/exe" {
		t.Fatalf("manager can be redirected through pathname replacement: %s", store.Manager)
	}
}

func TestCandidateInstallHelpExplainsScratchOwnership(t *testing.T) {
	bin := buildXwing(t)
	for _, format := range []string{"plain", "json"} {
		stdout, stderr, code := runXwing(t, bin, "tool", "install", "--session", "absent", "--help", "-o", format)
		if code != 0 {
			t.Fatalf("help: %d %s %s", code, stdout, stderr)
		}
		for _, want := range []string{"Run xwing tool install --session", "outside xwing env exec --scratch", "installer owns its staging directory and process cleanup", "environment lock held by exec"} {
			if !strings.Contains(stdout, want) {
				t.Errorf("%s help missing %q: %s", format, want, stdout)
			}
		}
	}
}

func TestUnsupportedPlatformRefusesCandidateInstall(t *testing.T) {
	refusal := processownertest.Refusal(t)
	bin := buildXwing(t)
	home := t.TempDir()
	repo := filepath.Join(home, "source")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "init", "-b", "main")
	gitForEnvCLI(t, repo, "config", "user.email", "t@example.invalid")
	gitForEnvCLI(t, repo, "config", "user.name", "Test")
	marker := filepath.Join(home, "installer-ran")
	manifest := "project: fixture\ntools:\n  bitwing:\n    install: [sh, install.sh]\n    runtime: bitwing\n"
	for name, body := range map[string]string{".xwing-env.yaml": manifest, "install.sh": "touch '" + marker + "'\n"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	gitForEnvCLI(t, repo, "add", ".")
	gitForEnvCLI(t, repo, "commit", "-m", "initial")
	ambient := append(gitenv.Environ(), "HOME="+home, "XWING_HOME="+filepath.Join(home, ".xwing"), "XWING_SOURCE_DIR="+filepath.Join(home, "absent"))
	run := func(args ...string) (string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = ambient
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, args := range [][]string{{"env", "create", "--name", "fixture", "--freshness", "off", "-o", "json"}, {"env", "add", "--session", "fixture", "--repo", repo, "--branch", "candidate", "-o", "json"}} {
		if out, err := run(args...); err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
	}
	out, err := run("tool", "install", "--session", "fixture", "--repo", repo, "--tool", "bitwing", "--output", "json")
	if err == nil || !strings.Contains(out, refusal.Error()) {
		t.Fatalf("install was not refused: %v\n%s", err, out)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused installer ran: %v", err)
	}
}
