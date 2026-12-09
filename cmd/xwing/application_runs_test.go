package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/env"
)

func applicationRunFixture(t *testing.T, script string) (string, env.Session) {
	t.Helper()
	bin := buildXwing(t)
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	source := initWorkspaceRepo(t, filepath.Join(t.TempDir(), "app"))
	manifest := "project: apprun-fixture\nprofiles: [local]\nvariables:\n  APP_MESSAGE: {default: hello, secret: false}\n  APP_SECRET: {required: true, secret: true}\ncommands:\n  run: {argv: [sh, runner.sh]}\n"
	for name, body := range map[string]string{".xwing-env.yaml": manifest, "runner.sh": script} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	config := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "apprun-fixture")
	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(config, ".env-local"), []byte("APP_SECRET=never-persist-this-value\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, source, "add", ".xwing-env.yaml", "runner.sh")
	gitForEnvCLI(t, source, "commit", "-m", "fixture command")
	session, _, err := env.CreateSession("run-fixture", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = env.AddRepository(session.ID, source, "work", "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd := exec.Command(bin, "app", "stop", "--all", "--session", session.ID, "-o", "json")
		cmd.Env = os.Environ()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("run cleanup: %v: %s", err, out)
		}
	})
	return bin, session
}

func applicationCLI(t *testing.T, bin string, args ...string) ([]byte, error) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = os.Environ()
	return cmd.CombinedOutput()
}

func decodeApplicationRun(t *testing.T, out []byte) apprun.Record {
	t.Helper()
	var record apprun.Record
	for _, line := range strings.Split(string(out), "\n") {
		var item struct {
			Kind string `json:"kind"`
			apprun.Record
		}
		if json.Unmarshal([]byte(line), &item) == nil && item.Kind == "application_run" {
			record = item.Record
		}
	}
	if record.ID == "" {
		t.Fatalf("no run record: %s", out)
	}
	return record
}

func TestApplicationRunsOwnProcessesAndRetainSearchableLogs(t *testing.T) {
	bin, session := applicationRunFixture(t, "printf '{\"level\":\"info\",\"msg\":\"%s\"}\\n' \"$APP_MESSAGE\"\nprintf '{\"level\":\"error\",\"msg\":\"needle\"}\\n' >&2\ntrap 'exit 0' TERM\nwhile :; do sleep 0.1; done\n")
	out, err := applicationCLI(t, bin, "app", "run", "--session", session.ID, "--detach", "--name", "api", "-o", "json")
	if err != nil {
		t.Fatalf("start: %v: %s", err, out)
	}
	record := decodeApplicationRun(t, out)
	if !record.Active() || record.PID == 0 || record.LogPath == "" {
		t.Fatalf("start metadata: %+v", record)
	}
	if out, err := applicationCLI(t, bin, "app", "run", "--session", session.ID, "--detach", "--name", "api", "-o", "json"); err == nil {
		t.Fatalf("replaced active name: %s", out)
	}
	if _, err := env.ArchiveSession(session.ID); err == nil {
		t.Fatal("archived an active application")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		out, err = applicationCLI(t, bin, "app", "logs", "--session", session.ID, "--run", "api", "--stream", "stderr", "--level", "error", "--search", "needle", "--since", "1m", "-o", "json")
		if err != nil {
			t.Fatalf("logs: %v: %s", err, out)
		}
		if strings.Contains(string(out), "needle") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("captured output never arrived")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if strings.Contains(string(out), "hello") {
		t.Fatalf("log filters leaked another record: %s", out)
	}
	if err := filepath.WalkDir(filepath.Join(env.Home(), "runs"), func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(data), "never-persist-this-value") {
			t.Errorf("resolved secret persisted at %s", path)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, err = applicationCLI(t, bin, "app", "stop", "--session", session.ID, "--run", "api", "-o", "json")
	if err != nil {
		t.Fatalf("stop: %v: %s", err, out)
	}
	if r := decodeApplicationRun(t, out); r.Active() {
		t.Fatalf("run stayed active: %+v", r)
	}
	if _, err := env.ArchiveSession(session.ID); err != nil {
		t.Fatal(err)
	}
	out, err = applicationCLI(t, bin, "app", "logs", "--session", session.ID, "--run", record.ID, "--search", "hello", "-o", "plain")
	if err != nil || !strings.Contains(string(out), "hello") {
		t.Fatalf("archived logs: %v: %s", err, out)
	}
}

func TestApplicationRunsCaptureExitAndValidateBeforeStarting(t *testing.T) {
	bin, session := applicationRunFixture(t, "printf 'before-exit\\n'\nexit 7\n")
	for _, args := range [][]string{{"app", "run", "--session", session.ID, "--detach", "--output", "bad"}, {"app", "run", "--session", session.ID, "--name", "ignored"}, {"app", "stop", "--all", "--run", "bad", "--session", session.ID}, {"app", "logs", "--run", "bad", "--level", "invented", "--session", session.ID}} {
		if out, err := applicationCLI(t, bin, args...); err == nil {
			t.Fatalf("invalid flags accepted: %v %s", args, out)
		}
	}
	out, startErr := applicationCLI(t, bin, "app", "run", "--session", session.ID, "--detach", "--name", "short", "-o", "json")
	if startErr != nil {
		t.Logf("short command start: %v", startErr)
	}
	record := decodeApplicationRun(t, out)
	deadline := time.Now().Add(5 * time.Second)
	for record.Active() {
		if time.Now().After(deadline) {
			t.Fatalf("run never exited: %+v", record)
		}
		out, err := applicationCLI(t, bin, "app", "show", "--session", session.ID, "--run", record.ID, "-o", "json")
		if err != nil {
			t.Fatalf("show: %v: %s", err, out)
		}
		record = decodeApplicationRun(t, out)
		time.Sleep(10 * time.Millisecond)
	}
	if record.ExitCode == nil || *record.ExitCode != 7 {
		t.Fatalf("exit status lost: %+v", record)
	}
	out, err := applicationCLI(t, bin, "app", "logs", "--session", session.ID, "--run", record.ID, "--follow", "-o", "plain")
	if err != nil || string(out) != "before-exit\n" {
		t.Fatalf("final log drain: %v: %q", err, out)
	}
}

func TestApplicationRunStartupFailureReportsFailedRecord(t *testing.T) {
	bin, session := applicationRunFixture(t, "exit 0\n")
	path := filepath.Join(session.Repositories[0].Path, ".xwing-env.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	data = []byte(strings.ReplaceAll(string(data), "[sh, runner.sh]", "[xwing-fixture-missing-executable]"))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := applicationCLI(t, bin, "app", "run", "--session", session.ID, "--detach", "--name", "missing", "-o", "json")
	if err == nil {
		t.Fatal("missing executable started")
	}
	record := decodeApplicationRun(t, out)
	if record.Status != apprun.StatusFailed || record.Error == "" {
		t.Fatalf("startup failure reported stale metadata: %+v", record)
	}
}
