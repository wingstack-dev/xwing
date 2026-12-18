package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func landingFixture(t *testing.T, verify string) (string, string, env.Session, string) {
	t.Helper()
	return landingFixtureWithManifest(t, "project: landing-fixture\nprofiles: [local]\ncommands:\n  test: {argv: [sh, -c, "+verify+"]}\nlanding: {branch: main, verify: test}\n")
}

func landingFixtureWithManifest(t *testing.T, manifest string) (string, string, env.Session, string) {
	t.Helper()
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	source := initWorkspaceRepo(t, filepath.Join(t.TempDir(), "app"))
	if manifest != "" {
		if err := os.WriteFile(filepath.Join(source, ".xwing-env.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		gitForEnvCLI(t, source, "add", ".xwing-env.yaml")
		gitForEnvCLI(t, source, "commit", "-m", "declare landing")
	}
	session, _, err := env.CreateSession("landing", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, repo, err := env.AddRepository(session.ID, source, "candidate", "main")
	if err != nil {
		t.Fatal(err)
	}
	session, err = env.FindSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	return buildXwing(t), source, session, repo.Path
}

func runLandingCLI(t *testing.T, bin string, session env.Session, extra ...string) (landingView, string, error) {
	t.Helper()
	args := append([]string{"env", "land", "--session", session.ID, "-o", "json"}, extra...)
	cmd := exec.Command(bin, args...)
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	var result landingView
	for _, line := range strings.Split(string(out), "\n") {
		var record landingView
		if json.Unmarshal([]byte(line), &record) == nil && record.Kind == "landing" {
			result = record
		}
	}
	return result, string(out), err
}

func TestLandUsesCommittedSourceVerification(t *testing.T) {
	bin, source, session, candidate := landingFixture(t, "'exit 23'")
	writeLandingFallback(t, "landing: {verify: [sh, -c, 'exit 0']}\n")
	original := landingGitOutput(t, source, "rev-parse", "HEAD")
	path := filepath.Join(candidate, ".xwing-env.yaml")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "exit 23", "exit 0")), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, candidate, "add", ".xwing-env.yaml")
	gitForEnvCLI(t, candidate, "commit", "-m", "weaken verification")
	result, out, err := runLandingCLI(t, bin, session)
	if err == nil || result.Merged || landingGitOutput(t, source, "rev-parse", "HEAD") != original {
		t.Fatalf("weakened candidate landed: %v %s", err, out)
	}
	if !strings.Contains(out, "23") {
		t.Fatalf("source check did not execute: %s", out)
	}
}

func writeLandingFallback(t *testing.T, contents string) {
	t.Helper()
	if err := os.WriteFile(os.Getenv("XWING_CONFIG"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeMachineLandingPolicy(t *testing.T, contents string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(filepath.Dir(os.Getenv("XWING_CONFIG")), "landing.yaml"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLandRunsConfiguredFallbackInCandidateOnly(t *testing.T) {
	for _, fixture := range []struct{ name, manifest string }{
		{name: "no manifest"},
		{name: "no landing policy", manifest: "project: landing-fixture\ncommands: {test: {argv: [false]}}\n"},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			bin, source, session, candidate := landingFixtureWithManifest(t, fixture.manifest)
			if err := os.WriteFile(filepath.Join(candidate, "verified-input"), []byte("fixture\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			gitForEnvCLI(t, candidate, "add", "verified-input")
			gitForEnvCLI(t, candidate, "commit", "-m", "candidate change")
			before := landingGitOutput(t, source, "rev-parse", "HEAD")
			writeLandingFallback(t, "landing: {verify: [sh, -c, 'test -f verified-input && exit 23']}\n")
			preview, out, err := runLandingCLI(t, bin, session, "--dry-run")
			if err != nil || preview.Verified || preview.Merged || preview.Pushed {
				t.Fatalf("fallback preview: %v %s", err, out)
			}
			failed, out, err := runLandingCLI(t, bin, session)
			if err == nil || !strings.Contains(out, "23") || failed.Merged || landingGitOutput(t, source, "rev-parse", "HEAD") != before {
				t.Fatalf("failing fallback did not block landing: %v %s", err, out)
			}
			if err := os.Remove(os.Getenv("XWING_CONFIG")); err != nil {
				t.Fatal(err)
			}
			writeMachineLandingPolicy(t, "verify: [sh, -c, 'test -f verified-input && test \"$(git diff --name-only \"$1\" HEAD)\" = verified-input', verify, '{base}']\n")
			result, out, err := runLandingCLI(t, bin, session)
			if err != nil || !result.Verified || !result.Merged || result.Pushed || landingGitOutput(t, source, "rev-parse", "HEAD") != landingGitOutput(t, candidate, "rev-parse", "HEAD") {
				t.Fatalf("fallback landing: %v %s", err, out)
			}
		})
	}
}

func TestMachinePolicyBlocksFastForwardLandingAndPublish(t *testing.T) {
	bin, source, session, candidate := landingFixture(t, "'exit 0'")
	gitForEnvCLI(t, candidate, "commit", "--allow-empty", "-m", "candidate change")
	before := landingGitOutput(t, source, "rev-parse", "HEAD")
	writeLandingFallback(t, "landing: {verify: [true]}\n")
	writeMachineLandingPolicy(t, "disable_fast_forward: true\n")
	result, out, err := runLandingCLI(t, bin, session, "--delivery", "fast-forward")
	if err == nil || !strings.Contains(out, "fast-forward landing is disabled") || result.Verified || result.Merged {
		t.Fatalf("machine policy did not block land: %v %s", err, out)
	}
	if _, out, err := runLandingCLI(t, bin, session, "--delivery", "pull-request"); err == nil || !strings.Contains(out, "fast-forward landing is disabled") {
		t.Fatalf("land suggested an unavailable delivery override: %v %s", err, out)
	}
	cmd := exec.Command(bin, "env", "publish", "--session", session.ID, "--dry-run")
	published, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(published), "fast-forward landing is disabled") {
		t.Fatalf("machine policy did not block publish: %v %s", err, published)
	}
	if landingGitOutput(t, source, "rev-parse", "HEAD") != before {
		t.Fatal("a blocked command advanced the source branch")
	}
}

func TestLandDoesNotFallbackOnInvalidSourceManifest(t *testing.T) {
	bin, _, session, _ := landingFixtureWithManifest(t, "project: landing-fixture\nlanding: {branch: main, verify: missing}\n")
	writeLandingFallback(t, "landing: {verify: [true]}\n")
	result, out, err := runLandingCLI(t, bin, session)
	if err == nil || !strings.Contains(out, `command "missing" is not declared`) || result.Merged {
		t.Fatalf("invalid source policy fell back: %v %s", err, out)
	}
}

func TestLandFallbackPushesToDefaultBranchWhenEnabled(t *testing.T) {
	bin, source, session, candidate := landingFixtureWithManifest(t, "")
	dir := t.TempDir()
	remote := filepath.Join(dir, "remote.git")
	gitForEnvCLI(t, dir, "init", "--bare", remote)
	gitForEnvCLI(t, source, "branch", "-m", "master")
	gitForEnvCLI(t, source, "remote", "add", "origin", remote)
	gitForEnvCLI(t, source, "push", "origin", "master")
	gitForEnvCLI(t, candidate, "commit", "--allow-empty", "-m", "candidate change")
	writeLandingFallback(t, "landing: {verify: [true], push: true}\n")
	result, out, err := runLandingCLI(t, bin, session)
	if err != nil || !result.Pushed || result.Branch != "master" || landingGitOutput(t, remote, "rev-parse", "refs/heads/master") != result.CandidateCommit {
		t.Fatalf("fallback push: %v %s", err, out)
	}
}

func landedSession(t *testing.T, id string) (env.Session, bool) {
	t.Helper()
	sessions, err := env.ListSessions("")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sessions {
		if s.ID == id {
			return s, true
		}
	}
	return env.Session{}, false
}

func TestLandLeavesEnvironmentActive(t *testing.T) {
	bin, source, session, candidate := landingFixture(t, "'test ! -e fail-verification'")
	gitForEnvCLI(t, candidate, "commit", "--allow-empty", "-m", "candidate change")
	before := landingGitOutput(t, source, "rev-parse", "HEAD")
	result, out, err := runLandingCLI(t, bin, session, "--dry-run")
	if err != nil || result.Verified || result.Merged || landingGitOutput(t, source, "rev-parse", "HEAD") != before {
		t.Fatalf("preview: %v %s", err, out)
	}
	result, out, err = runLandingCLI(t, bin, session)
	if err != nil || !result.Verified || !result.Merged || strings.Contains(out, "archive") {
		t.Fatalf("landing: %v %s", err, out)
	}
	if _, ok := landedSession(t, session.ID); !ok {
		t.Fatal("landing archived the environment")
	}
	if archives, err := env.ListArchived(); err != nil || len(archives) != 0 {
		t.Fatalf("landing created an archive: %+v %v", archives, err)
	}
	if _, out, err := runLandingCLI(t, bin, session, "--keep"); err == nil {
		t.Fatalf("landing accepted the removed --keep flag: %s", out)
	}
}

func TestLifecyclePassKeepsLandedEnvironmentWithRunningCommand(t *testing.T) {
	bin, _, session, candidate := landingFixture(t, "'exit 0'")
	gitForEnvCLI(t, candidate, "commit", "--allow-empty", "-m", "candidate change")
	if _, out, err := runLandingCLI(t, bin, session); err != nil {
		t.Fatalf("landing: %v %s", err, out)
	}
	unlock, err := projectSessionLease(session)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	report, err := lifecyclePass(env.LifecycleOptions{Now: time.Now().Add(archiveWindow(t) + time.Hour)}, true)
	if err != nil || len(report.Candidates) != 1 || report.Candidates[0].Blocked != env.BlockedRunning || report.Candidates[0].Applied {
		t.Fatalf("running command pass = %+v %v", report, err)
	}
	if _, ok := landedSession(t, session.ID); !ok {
		t.Fatal("running command did not keep the environment active")
	}
	if _, err := os.Stat(candidate); err != nil {
		t.Fatal(err)
	}
}

func landingGitOutput(t *testing.T, path string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", path}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestProjectCommandPreventsArchiveUntilExit(t *testing.T) {
	for _, entrypoint := range []string{"test", "env-exec", "profile-exec"} {
		t.Run(entrypoint, func(t *testing.T) {
			bin, _, session, candidate := landingFixture(t, "'read answer; exit 0'")
			args := []string{"app", "test", "--session", session.ID, "-o", "plain"}
			if entrypoint == "env-exec" {
				args = []string{"env", "exec", "--session", session.ID, "--", "sh", "-c", "read answer"}
			}
			if entrypoint == "profile-exec" {
				args = []string{"config", "env", "exec", "--path", candidate, "-o", "plain", "--", "sh", "-c", "read answer"}
			}
			command := exec.Command(bin, args...)
			command.Env = os.Environ()
			input, err := command.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err := command.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() { _ = input.Close(); _ = command.Process.Kill(); _ = command.Wait() }()
			deadline := time.Now().Add(5 * time.Second)
			for {
				store, err := candidateStore()
				if err != nil {
					t.Fatal(err)
				}
				release, err := store.Lock(candidateSession(session), true)
				if err != nil {
					break
				}
				release()
				if time.Now().After(deadline) {
					t.Fatal("command never acquired environment lease")
				}
				time.Sleep(10 * time.Millisecond)
			}
			if _, err := env.AutoArchiveSession(session.ID, time.Now().Add(archiveWindow(t)+time.Hour)); err == nil {
				t.Fatal("archived a running command")
			}
			if _, err := os.Stat(candidate); err != nil {
				t.Fatal(err)
			}
			if _, err := input.Write([]byte("done\n")); err != nil {
				t.Fatal(err)
			}
			if err := command.Wait(); err != nil {
				t.Fatal(err)
			}
			if _, err := env.AutoArchiveSession(session.ID, time.Now().Add(archiveWindow(t)+time.Hour)); err != nil {
				t.Fatalf("lease not released after command: %v", err)
			}
		})
	}
}

func TestTicketReminderReportsTheLedgerAndNeverClaimsDone(t *testing.T) {
	cases := map[string]string{
		"in_flight": "ticket BW-7 is in_flight; landing merged the code, not the ticket. When the work is done: bitwing ticket status -i BW-7 -s done --report-file <report>",
		"done":      "ticket BW-7 is already done",
		"cancelled": "ticket BW-7 is already cancelled", //nolint:misspell // the ledger spells the status cancelled
		"unknown":   "ticket BW-7: status unknown (bitwing did not answer); close it when the work is done",
	}
	for status, want := range cases {
		if got := ticketReminder("BW-7", status); got != want {
			t.Errorf("%s: %q", status, got)
		}
	}
}
