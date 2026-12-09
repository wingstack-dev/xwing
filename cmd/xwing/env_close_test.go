package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/processowner"
	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func closeFixture(t *testing.T) (string, env.Session) {
	t.Helper()
	repo := archiveCLIHome(t)
	session, _, err := env.CreateSession("close-fixture", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = env.AddRepository(session.ID, repo, "close-fixture", "main")
	if err != nil {
		t.Fatal(err)
	}
	return repo, session
}

func closeCLI(t *testing.T, bin string, args ...string) (envCloseResult, string, error) {
	t.Helper()
	cmd := exec.Command(bin, append([]string{"env", "close"}, args...)...)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var result envCloseResult
	if stdout.Len() > 0 {
		if decodeErr := json.Unmarshal([]byte(stdout.String()), &result); decodeErr != nil {
			t.Fatalf("close output: %v %s", decodeErr, &stdout)
		}
	}
	return result, stderr.String(), err
}

func TestEnvClosePreservesDirtyWorkAndRestores(t *testing.T) {
	bin := buildXwing(t)
	_, session := closeFixture(t)
	worktree := session.Repositories[0].Path
	tracked := "tracked-close.txt"
	if err := os.WriteFile(filepath.Join(worktree, tracked), []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, worktree, "add", tracked)
	gitForEnvCLI(t, worktree, "commit", "-m", "tracked fixture")
	files := map[string]string{tracked: "modified", "untracked-close.txt": "untracked"}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"--session", session.ID, "-o", "bad"}, {"--session", session.ID, "--force"}, {"-o", "json"}} {
		_, _, err := closeCLI(t, bin, args...)
		if err == nil {
			t.Fatalf("accepted invalid flags %v", args)
		}
		if _, err := os.Stat(worktree); err != nil {
			t.Fatalf("invalid flags changed worktree: %v", err)
		}
	}
	result, stderr, err := closeCLI(t, bin, "--session", session.ID, "-o", "json")
	if err != nil || result.Status != "archived" || result.ID != session.ID {
		t.Fatalf("close: %+v %v %s", result, err, stderr)
	}
	if result.Path != env.SessionPath(session.ID) {
		t.Fatalf("in-place close path = %q, want %q", result.Path, env.SessionPath(session.ID))
	}
	if _, err := env.FindSession("id:" + session.ID); err == nil {
		t.Fatal("closed session remained in active catalog")
	}
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Fatalf("snapshotted worktree survived close: %v", err)
	}
	archived, err := resolveCloseSession("id:" + session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if archived.ArchivedAt == "" {
		t.Fatal("close did not record when the environment was archived")
	}
	checkFiles := func(root string) {
		t.Helper()
		for name, want := range files {
			data, err := os.ReadFile(filepath.Join(root, name))
			if err != nil || string(data) != want {
				t.Fatalf("preserved %s: %q %v", name, data, err)
			}
		}
	}
	if !archived.Repositories[0].ArchiveSnapshot || !archived.Repositories[0].ArchiveDirty {
		t.Fatalf("expected dirty treeless snapshot, got %+v", archived.Repositories[0])
	}
	again, stderr, err := closeCLI(t, bin, "--session", session.ID, "-o", "json")
	if err != nil || again.Path != result.Path || again.Status != "archived" {
		t.Fatalf("repeat close: %+v %v %s", again, err, stderr)
	}
	restored, err := env.RestoreSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	checkFiles(restored.Repositories[0].Path)
	if got := landingGitOutput(t, restored.Repositories[0].Path, "branch", "--show-current"); got != "close-fixture" {
		t.Fatalf("branch = %q", got)
	}
}

func TestEnvCloseStopsOwnedApps(t *testing.T) {
	bin := buildXwing(t)
	repo, session := closeFixture(t)
	declaration := "project: close-app\nprofiles: [local]\ncommands:\n  wait:\n    argv: [sleep, '300']\n"
	if err := os.WriteFile(filepath.Join(session.Repositories[0].Path, ".xwing-env.yaml"), []byte(declaration), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := appRunStore().StopSession(ctx, session.ID); err != nil {
			t.Errorf("stop fixture: %v", err)
		}
	})
	archiveCLI(t, bin, repo, "app", "run", "--session", session.ID, "--command", "wait", "--detach", "-o", "json")
	blocker := filepath.Join(env.SessionPath(session.ID), "worktrees", "stray")
	if err := os.MkdirAll(filepath.Dir(blocker), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blocker, []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	partial, stderr, err := closeCLI(t, bin, "--session", session.ID, "-o", "json")
	if err == nil || partial.Error == "" || partial.Path != env.SessionPath(session.ID) || partial.Status == "archived" || len(partial.Apps) != 1 || partial.Apps[0].Status != apprun.StatusStopped {
		t.Fatalf("partial close: %+v %v %s", partial, err, stderr)
	}
	if data, err := os.ReadFile(blocker); err != nil || string(data) != "retained" {
		t.Fatalf("undeclared worktree data lost: %q %v", data, err)
	}
	if err := os.Remove(blocker); err != nil {
		t.Fatal(err)
	}
	result, stderr, err := closeCLI(t, bin, "--session", session.ID, "-o", "json")
	if err != nil || result.Status != "archived" || len(result.Apps) != 0 {
		t.Fatalf("close app: %+v %v %s", result, err, stderr)
	}
	if _, err := os.Stat(filepath.Join(env.ApplicationRunsRoot(), session.ID, partial.Apps[0].ID, "output.ndjson")); err != nil {
		t.Fatalf("app log not retained: %v", err)
	}
}

func TestEnvCloseRefusesForegroundLease(t *testing.T) {
	bin := buildXwing(t)
	_, session := closeFixture(t)
	unlock, err := projectSessionLease(session)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	result, stderr, err := closeCLI(t, bin, "--session", session.ID, "-o", "json")
	if err == nil || result.Status == "archived" || !strings.Contains(result.Error, "active commands") {
		t.Fatalf("close foreground: %+v %v %s", result, err, stderr)
	}
	if _, err := os.Stat(session.Repositories[0].Path); err != nil {
		t.Fatal(err)
	}
}

func TestEnvCloseRefusesUnknownAppOwnership(t *testing.T) {
	bin := buildXwing(t)
	_, session := closeFixture(t)
	record := apprun.Record{Version: 1, ID: "unverified", Name: "unverified", SessionID: session.ID, Status: apprun.StatusRunning, Supervisor: apprun.ProcessIdentity{PID: os.Getpid()}}
	root := filepath.Join(env.ApplicationRunsRoot(), session.ID, record.ID)
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "record.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	result, stderr, err := closeCLI(t, bin, "--session", session.ID, "-o", "json")
	if err == nil || result.Status == "archived" || len(result.Apps) != 1 || result.Apps[0].Status != apprun.StatusUnknown {
		t.Fatalf("unknown ownership: %+v %v %s", result, err, stderr)
	}
	if _, err := os.Stat(session.Repositories[0].Path); err != nil {
		t.Fatal(err)
	}
}

func TestEnvCloseRetiresCandidatesAndKeepsRuntimeData(t *testing.T) {
	processownertest.Require(t)
	bin := buildXwing(t)
	repo, session := closeFixture(t)
	worktree := session.Repositories[0].Path
	files := map[string]string{
		".xwing-env.yaml": "project: close-tool\ntools:\n  fixture:\n    install: [sh, install.sh]\n    runtime: build-only\n",
		"install.sh":      "set -eu\nprintf '#!/bin/sh\\nexit 0\\n' > \"$XWING_TOOL_DEST\"\nchmod 755 \"$XWING_TOOL_DEST\"\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	output, _ := archiveCLI(t, bin, repo, "tool", "install", "--session", session.ID, "--repo", session.Repositories[0].Name, "--tool", "fixture", "-o", "json")
	var installed candidateView
	if err := json.Unmarshal([]byte(output), &installed); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(installed.RuntimeRoot, "kept.txt")
	if err := os.MkdirAll(installed.RuntimeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("keep runtime"), 0o600); err != nil {
		t.Fatal(err)
	}
	result, stderr, err := closeCLI(t, bin, "--session", session.ID, "-o", "json")
	if err != nil || result.Status != "archived" || len(result.RemovedTools) != 1 || result.RemovedTools[0] != "fixture" {
		t.Fatalf("close candidate: %+v %v %s", result, err, stderr)
	}
	if _, err := os.Lstat(installed.Launcher); !os.IsNotExist(err) {
		t.Fatalf("candidate launcher retained: %v", err)
	}
	if data, err := os.ReadFile(marker); err != nil || string(data) != "keep runtime" {
		t.Fatalf("runtime data lost: %q %v", data, err)
	}
}

func TestEnvCloseDoesNotResolveAmbiguousActiveNameToArchive(t *testing.T) {
	bin := buildXwing(t)
	_, archived := closeFixture(t)
	if _, err := env.ArchiveSession(archived.ID); err != nil {
		t.Fatal(err)
	}
	var active []env.Session
	for _, name := range []string{"one", "two"} {
		session, _, err := env.CreateSession(name, "", env.FreshnessOff, env.PublishedDeny)
		if err != nil {
			t.Fatal(err)
		}
		session.Name = archived.Name
		data, err := yaml.Marshal(session)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(env.SessionPath(session.ID), ".xwing"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		active = append(active, session)
	}
	result, stderr, err := closeCLI(t, bin, "--session", archived.Name, "-o", "json")
	if err == nil || !strings.Contains(stderr, "ambiguous") || result.Status == "archived" {
		t.Fatalf("ambiguous close: %+v %v %s", result, err, stderr)
	}
	for _, session := range active {
		if _, err := os.Stat(env.SessionPath(session.ID)); err != nil {
			t.Fatal(err)
		}
	}
	result, stderr, err = closeCLI(t, bin, "--session", "id:"+archived.ID, "-o", "json")
	if err != nil || result.ID != archived.ID || result.Status != "archived" {
		t.Fatalf("exact archived close: %+v %v %s", result, err, stderr)
	}
}

func TestEnvCloseReportsCommittedArchiveOnCleanupFailure(t *testing.T) {
	bin := buildXwing(t)
	_, session := closeFixture(t)
	activeRoot := env.SessionPath(session.ID)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	script := `#!/bin/sh
if [ "$3" = worktree ] && [ "$4" = remove ]; then
 echo "simulated remove failure" >&2
 exit 1
fi
exec "$XWING_TEST_REAL_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XWING_TEST_REAL_GIT", realGit)
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	result, stderr, err := closeCLI(t, bin, "--session", "id:"+session.ID, "-o", "json")
	if err == nil || result.Error == "" || result.Status != "archived" || result.Path != activeRoot {
		t.Fatalf("committed close: %+v %v %s", result, err, stderr)
	}
	if _, err := os.Stat(session.Repositories[0].Path); err != nil {
		t.Fatalf("retained worktree missing after remove failure: %v", err)
	}
	if active, err := env.InspectSessions(); err != nil || len(active) != 0 {
		t.Fatalf("active discovery: %+v %v", active, err)
	}
}

// TestHeldEnvironmentRetirementChangesNothing checks that every retirement
// path refuses a held environment before stopping apps, running hooks or
// retiring candidate tools.
func TestHeldEnvironmentRetirementChangesNothing(t *testing.T) {
	bin := buildXwing(t)
	repo, session := closeFixture(t)
	worktree := session.Repositories[0].Path
	files := map[string]string{
		".xwing-env.yaml": "project: held\nprofiles: [local]\ncommands:\n  wait:\n    argv: [sleep, '300']\ntools:\n  fixture:\n    install: [sh, install.sh]\n    runtime: build-only\n",
		"install.sh":      "set -eu\nprintf '#!/bin/sh\\nexit 0\\n' > \"$XWING_TOOL_DEST\"\nchmod 755 \"$XWING_TOOL_DEST\"\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(worktree, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := appRunStore().StopSession(ctx, session.ID); err != nil {
			t.Errorf("stop fixture: %v", err)
		}
	})
	protectedRuntime := processowner.Supported() == nil
	var installed candidateView
	if protectedRuntime {
		output, _ := archiveCLI(t, bin, repo, "tool", "install", "--session", session.ID, "--repo", session.Repositories[0].Name, "--tool", "fixture", "-o", "json")
		if err := json.Unmarshal([]byte(output), &installed); err != nil {
			t.Fatal(err)
		}
	}
	archiveCLI(t, bin, repo, "app", "run", "--session", session.ID, "--command", "wait", "--detach", "-o", "json")
	marker := filepath.Join(t.TempDir(), "hook-ran")
	if _, err := env.SetWorkspaceOptions(session.ID, false, env.Hooks{Archive: []string{"touch " + marker}}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.RegisterHold("id:"+session.ID, "weavewing", "thread:1", "Held thread", ""); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"env", "close", "--session", session.ID},
		{"env", "archive", "--session", session.ID, "--run-hooks"},
		{"env", "delete", "--session", session.ID, "--confirm", session.ID, "--discard-work"},
	} {
		cmd := exec.Command(bin, args...)
		cmd.Dir = repo
		if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "Held thread") {
			t.Fatalf("%v on a held environment: %v %s", args, err, out)
		}
	}
	if err := autoArchiveEnvironment(session.ID, time.Now().Add(archiveWindow(t)+time.Hour)); err == nil {
		t.Fatal("automatic archive ignored the hold")
	}

	runs, err := appRunStore().List(session.ID)
	if err != nil || len(runs) != 1 || !runs[0].Active() {
		t.Fatalf("held environment's app changed: %+v %v", runs, err)
	}
	if _, err := os.Lstat(installed.Launcher); protectedRuntime && err != nil {
		t.Fatalf("held environment's candidate tool retired: %v", err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("archive hook ran on a held environment: %v", err)
	}
	if _, err := os.Stat(worktree); err != nil {
		t.Fatal(err)
	}
}
