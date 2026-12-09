package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

func TestAdoptBranchUsesRepoFlagOverTheCurrentDirectory(t *testing.T) {
	wanted := workflowTestRepo(t)
	gitForEnvCLI(t, wanted, "remote", "add", "origin", "git@github.com:acme/wanted.git")
	t.Chdir(workflowTestRepo(t))
	cfg := config.Config{Repositories: map[string]config.Repository{"wanted": {Path: wanted}}}
	repo, branch, _, err := resolveAdoptTarget(cfg, "wanted", "eng-1-fix", "")
	if err != nil || !sameCleanPath(repo, wanted) || branch != "eng-1-fix" {
		t.Fatalf("resolveAdoptTarget = %q %q %v", repo, branch, err)
	}
	if _, _, _, err := resolveAdoptTarget(cfg, "wanted", "", "https://github.com/acme/other/pull/3"); err == nil {
		t.Fatal("a pull request from another repository should conflict with --repo")
	}
	if err := cmdAdopt([]string{"--ticket", "ENG-1", "--repo", "wanted"}); err == nil {
		t.Fatal("--repo with --ticket should be refused")
	}
}

func TestAdoptBranchFailureNamesTheInferredRepository(t *testing.T) {
	tempHome(t)
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	repo := workflowTestRepo(t)
	t.Chdir(repo)
	err := cmdAdopt([]string{"--branch", "missing-branch", "-o", "json"})
	if err == nil || !strings.Contains(err.Error(), "comes from the current directory; pass --repo") || !strings.Contains(err.Error(), filepath.Base(repo)) {
		t.Fatalf("adopt error should name the inferred repository: %v", err)
	}
}

func TestEnvSetAddsLinksInsideAnExistingEnvironment(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	session, err := env.CreateWorkspace("adopted", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	cmd := execIn(bin, env.SessionPath(session.ID), "env", "set", "--current", "--offline", "--ticket", "ENG-42", "--pr", "acme/widget#252", "-o", "json")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("env set inside an environment: %v: %s", err, out)
	}
	updated, err := env.FindSession(immutableSessionRef(session.ID))
	if err != nil || updated.Ticket != "ENG-42" || len(updated.PullRequests) != 1 {
		t.Fatalf("links were not added: %+v %v", updated, err)
	}
	cmd = execIn(bin, env.SessionPath(session.ID), "env", "set", "--references", "none", "--ticket", "ENG-1")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "drop them to add links") {
		t.Fatalf("creation-only flags should explain the update path: %v: %s", err, out)
	}
}

func TestBarePullRequestNumbersBecomeURLs(t *testing.T) {
	first, second := workflowTestRepo(t), workflowTestRepo(t)
	gitForEnvCLI(t, first, "remote", "add", "origin", "git@github.com:acme/first.git")
	gitForEnvCLI(t, second, "remote", "add", "origin", "https://github.com/acme/second.git")
	one := env.Session{Repositories: []env.RepositoryState{{Source: first}}}
	got, err := qualifyPullRequestNumbers(one, "", []string{"252", "#7", "acme/other#3"})
	if err != nil || strings.Join(got, " ") != "https://github.com/acme/first/pull/252 https://github.com/acme/first/pull/7 acme/other#3" {
		t.Fatalf("qualified = %v, %v", got, err)
	}
	two := env.Session{Repositories: []env.RepositoryState{{Source: first}, {Source: second}}}
	if _, err := qualifyPullRequestNumbers(two, "", []string{"252"}); err == nil {
		t.Fatal("an ambiguous bare number should be refused")
	}
	if got, err := qualifyPullRequestNumbers(two, second, []string{"252"}); err != nil || got[0] != "https://github.com/acme/second/pull/252" {
		t.Fatalf("the named repository should disambiguate: %v %v", got, err)
	}
}

func TestRefreshLinksTicketsNamedByBranches(t *testing.T) {
	tempHome(t)
	tools := fakeToolPath(t)
	fakeTool(t, tools, "bitwing", `[ "$4" = BW-3 ] || exit 1; printf '{"title":"Reap leases","status":"todo"}'`)
	fakeTool(t, tools, "gh", "exit 1")
	session := env.Session{Repositories: []env.RepositoryState{
		{Branch: "feature/bw-3-reaper"}, {Branch: "release-2026-09"}, {Branch: "eng-42"}, {Branch: "xwing/abc"},
	}}
	if keys := strings.Join(branchTicketKeys(session), " "); keys != "BW-3 RELEASE-2026 ENG-42" {
		t.Fatalf("branch keys = %q", keys)
	}
	created, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	session.ID = created.ID
	cfg := config.Config{Trackers: map[string]config.Tracker{"ENG": {Kind: "linear", Link: "https://linear.app/acme/issue/{key}"}}}
	t.Setenv(linearAPIKey, "")
	updated, errs := syncLinkTitles(cfg, session, linkSyncOptions{discover: true})
	var linked []string
	for _, ticket := range updated.Tickets {
		linked = append(linked, ticket.Value+"="+ticket.Title)
	}
	if strings.Join(linked, " ") != "BW-3=Reap leases ENG-42=" && strings.Join(linked, " ") != "ENG-42= BW-3=Reap leases" {
		t.Fatalf("linked tickets = %v (%v)", linked, errs)
	}
}

func execIn(bin, dir string, args ...string) *exec.Cmd {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = os.Environ()
	return cmd
}

func TestAdoptCopiesDivergedDefaultBranchFromItsLocalTip(t *testing.T) {
	tempHome(t)
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	root := t.TempDir()
	repo := initWorkspaceRepoWithOrigin(t, filepath.Join(root, "repo"), filepath.Join(root, "remote.git"))
	gitForEnvCLI(t, repo, "checkout", "-b", "remote-writer")
	gitForEnvCLI(t, repo, "commit", "--allow-empty", "-m", "remote")
	gitForEnvCLI(t, repo, "push", "origin", "HEAD:main")
	gitForEnvCLI(t, repo, "checkout", "main")
	gitForEnvCLI(t, repo, "commit", "--allow-empty", "-m", "local")
	if err := cmdAdopt([]string{"--repo", repo, "--branch", "main", "--copy", "-o", "json"}); err != nil {
		t.Fatalf("copy of a diverged default branch: %v", err)
	}
}
