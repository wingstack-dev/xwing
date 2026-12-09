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

func runBundleCLI(t *testing.T, bin, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func bundleCLIFixture(t *testing.T) (bin, source string) {
	t.Helper()
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	source = initWorkspaceRepo(t, filepath.Join(t.TempDir(), "app"))
	manifest := "project: bundle-fixture\nprofiles: [local]\ncommands:\n  test: {argv: [sh, -c, 'exit 0']}\nlanding: {branch: main, verify: test}\n"
	if err := os.WriteFile(filepath.Join(source, ".xwing-env.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, source, "add", ".xwing-env.yaml")
	gitForEnvCLI(t, source, "commit", "-m", "declare landing")
	return buildXwing(t), source
}

func createCLIMemberLane(t *testing.T, source, name, file, content, msg string) (env.Session, string) {
	t.Helper()
	s, _, err := env.CreateSession(name, "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, res, err := env.AddRepository(s.ID, source, name, "main")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(res.Path, file), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, res.Path, "add", file)
	gitForEnvCLI(t, res.Path, "commit", "-m", msg)
	s, err = env.LookupSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	return s, res.Path
}

func TestEnvBundleCLIEndToEndAndLandPropagation(t *testing.T) {
	bin, source := bundleCLIFixture(t)

	laneA, _ := createCLIMemberLane(t, source, "lane-a", "a.txt", "alpha\n", "add alpha")
	laneB, laneBPath := createCLIMemberLane(t, source, "lane-b", "b.txt", "beta\n", "add beta")
	laneC, _ := createCLIMemberLane(t, source, "lane-c", "c.txt", "gamma\n", "add gamma")

	out, err := runBundleCLI(t, bin, source, "env", "bundle", "create", "--name", "batch-1", "--repo", source, "--from", laneA.Name+","+laneB.Name, "-o", "json")
	if err != nil {
		t.Fatalf("bundle create: %v\n%s", err, out)
	}
	var created env.BundleResult
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("parse create json: %v\n%s", err, out)
	}
	if created.Kind != "bundle" || created.Action != "created" || len(created.Members) != 2 || created.TotalCommits != 2 {
		t.Fatalf("unexpected create output: %+v", created)
	}

	// safety: add lane-c from inside the bundle worktree without passing --session.
	out, err = runBundleCLI(t, bin, created.Worktree, "env", "bundle", "add", "--from", laneC.Name, "-o", "json")
	if err != nil {
		t.Fatalf("bundle add: %v\n%s", err, out)
	}
	var added env.BundleResult
	if err := json.Unmarshal([]byte(out), &added); err != nil {
		t.Fatalf("parse add json: %v\n%s", err, out)
	}
	if added.Action != "updated" || len(added.Members) != 3 || len(added.Added) != 1 {
		t.Fatalf("unexpected add output: %+v", added)
	}

	// safety: advance lane-b so bundle status flags it as stale.
	if err := os.WriteFile(filepath.Join(laneBPath, "b2.txt"), []byte("beta2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, laneBPath, "add", "b2.txt")
	gitForEnvCLI(t, laneBPath, "commit", "-m", "advance beta")

	out, err = runBundleCLI(t, bin, created.Worktree, "env", "bundle", "-o", "json", "status")
	if err != nil {
		t.Fatalf("bundle -o json status: %v\n%s", err, out)
	}
	var status env.BundleStatusReport
	if err := json.Unmarshal([]byte(out), &status); err != nil {
		t.Fatalf("parse status json: %v\n%s", err, out)
	}
	if status.Kind != "bundle_status" || status.StaleMembers != 1 || status.TotalCommits != 3 {
		t.Fatalf("unexpected status json: %+v", status)
	}
	prettyOut, err := runBundleCLI(t, bin, source, "env", "bundle", "status", "--session", "batch-1", "-o", "pretty")
	if err != nil {
		t.Fatalf("bundle status pretty: %v\n%s", err, prettyOut)
	}
	if !strings.Contains(prettyOut, "1 stale") || !strings.Contains(prettyOut, "member advanced 1 commit(s)") {
		t.Fatalf("pretty status missing stale warning:\n%s", prettyOut)
	}
	plainOut, err := runBundleCLI(t, bin, source, "env", "bundle", "status", "--session", "batch-1", "-o", "plain")
	if err != nil {
		t.Fatalf("bundle status plain: %v\n%s", err, plainOut)
	}
	if !strings.Contains(plainOut, laneB.ID+"\tlane-b\t1\tstale") {
		t.Fatalf("plain status missing expected row:\n%s", plainOut)
	}

	// safety: drop the stale culprit lane-b before landing.
	out, err = runBundleCLI(t, bin, source, "env", "bundle", "drop", "--session", "batch-1", "--member", laneB.Name, "-o", "json")
	if err != nil {
		t.Fatalf("bundle drop: %v\n%s", err, out)
	}
	var dropped env.BundleResult
	if err := json.Unmarshal([]byte(out), &dropped); err != nil {
		t.Fatalf("parse drop json: %v\n%s", err, out)
	}
	if dropped.Action != "member_dropped" || len(dropped.Members) != 2 || dropped.Dropped == nil || dropped.Dropped.SessionID != laneB.ID {
		t.Fatalf("unexpected drop output: %+v", dropped)
	}

	bundleSession, err := env.LookupSession(created.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	landView, landOut, err := runLandingCLI(t, bin, bundleSession)
	if err != nil || !landView.Verified || !landView.Merged {
		t.Fatalf("env land on bundle failed: %v\n%s", err, landOut)
	}
	if len(landView.BundledMembers) != 2 {
		t.Fatalf("landView.BundledMembers = %v, want 2 members", landView.BundledMembers)
	}
	if _, err := os.Stat(filepath.Join(source, "a.txt")); err != nil {
		t.Fatalf("landed main missing a.txt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(source, "c.txt")); err != nil {
		t.Fatalf("landed main missing c.txt: %v", err)
	}
	if _, err := os.Stat(filepath.Join(source, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("dropped lane-b file b.txt appeared on landed main")
	}

	for _, landed := range []env.Session{laneA, laneC} {
		events, err := env.ReadEvents(landed.ID, time.Time{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, e := range events {
			if e.Type == "land" && e.Details["merged"] == "true" && e.Details["landed_via"] == "bundle" && e.Details["bundle_session_id"] == bundleSession.ID && e.Details["candidate_commit"] == landView.CandidateCommit {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("member %s missing bundle land event; events=%+v", landed.Name, events)
		}
	}

	droppedEvents, err := env.ReadEvents(laneB.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range droppedEvents {
		if e.Type == "land" {
			t.Fatalf("dropped member lane-b erroneously received land event: %+v", e)
		}
	}
}

func TestEnvBundleCLIConflictAndHelp(t *testing.T) {
	bin, source := bundleCLIFixture(t)

	helpOut, err := runBundleCLI(t, bin, source, "env", "bundle", "--help", "-o", "pretty")
	if err != nil || !strings.Contains(helpOut, "xwing env bundle create") {
		t.Fatalf("bundle --help failed: %v\n%s", err, helpOut)
	}
	helpJSON, err := runBundleCLI(t, bin, source, "env", "bundle", "--help", "-o", "json")
	if err != nil || !strings.Contains(helpJSON, `"kind":"help"`) {
		t.Fatalf("bundle --help -o json failed: %v\n%s", err, helpJSON)
	}

	lane1, _ := createCLIMemberLane(t, source, "conflict-1", "same.txt", "one\n", "write one")
	lane2, _ := createCLIMemberLane(t, source, "conflict-2", "same.txt", "two\n", "write two")

	out, err := runBundleCLI(t, bin, source, "env", "bundle", "create", "--name", "bad-batch", "--repo", source, "--from", lane1.Name+","+lane2.Name, "-o", "pretty")
	if err == nil {
		t.Fatalf("expected conflict error, got success:\n%s", out)
	}
	if !strings.Contains(out, "conflict-2") || !strings.Contains(out, "write two") || !strings.Contains(out, "rolled back") {
		t.Fatalf("conflict output did not name member, commit, and rollback:\n%s", out)
	}
	if _, findErr := env.LookupSession("bad-batch"); findErr == nil {
		t.Fatal("failed bundle create left session behind")
	}
}
