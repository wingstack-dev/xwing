package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

func TestTicketBranchPatterns(t *testing.T) {
	for _, tc := range []struct{ pattern, key, slug, want string }{
		{"{prefix}-{number}-{slug}", "ENG-42", "Fix API!", "eng-42-fix-api"},
		{"work/{ticket}/{slug}", "BW-42", "A/B", "work/bw-42/a-b"},
		{"{ticket}-{slug}", "BW-42", "", "bw-42"},
	} {
		got, err := ticketBranch(tc.pattern, tc.key, tc.slug)
		if err != nil || got != tc.want {
			t.Errorf("%+v: %q %v", tc, got, err)
		}
	}
	if _, err := ticketBranch("{oops}", "BW-1", ""); err == nil {
		t.Fatal("unknown placeholder accepted")
	}
}

func workflowTestRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	gitForEnvCLI(t, repo, "init", "-b", "main")
	gitForEnvCLI(t, repo, "config", "user.email", "test@example.com")
	gitForEnvCLI(t, repo, "config", "user.name", "Test")
	gitForEnvCLI(t, repo, "config", "commit.gpgsign", "false")
	gitForEnvCLI(t, repo, "commit", "--allow-empty", "-m", "initial")
	return repo
}

func TestRepositoryWorkflowCommittedOverrides(t *testing.T) {
	repo := workflowTestRepo(t)
	gitForEnvCLI(t, repo, "remote", "add", "origin", "git@github.com:Acme/widget.git")
	cfg := config.Config{Owners: map[string]config.Owner{"acme": {Branch: "owner/{ticket}", Delivery: "pull-request", Tracker: "ENG"}}}
	rule, err := repositoryWorkflow(cfg, repo)
	if err != nil || rule.Branch != "owner/{ticket}" || rule.Delivery != "pull-request" || rule.Tracker != "ENG" {
		t.Fatalf("owner: %+v %v", rule, err)
	}
	data := []byte("project: fixture\ncommands:\n  check:\n    argv: [\"true\"]\nlanding:\n  branch: main\n  verify: check\n  branch_pattern: project/{ticket}\n  delivery: fast-forward\n  tracker: BW\n")
	if err := os.WriteFile(filepath.Join(repo, ".xwing-env.yaml"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	rule, err = repositoryWorkflow(cfg, repo)
	if err != nil || rule.Delivery != "pull-request" {
		t.Fatalf("uncommitted policy applied: %+v %v", rule, err)
	}
	gitForEnvCLI(t, repo, "add", ".xwing-env.yaml")
	gitForEnvCLI(t, repo, "commit", "-m", "policy")
	rule, err = repositoryWorkflow(cfg, repo)
	if err != nil || rule.Branch != "project/{ticket}" || rule.Delivery != "fast-forward" || rule.Tracker != "BW" {
		t.Fatalf("committed: %+v %v", rule, err)
	}
}

func TestTrackerConfigurationHardCut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("XWING_CONFIG", path)
	before := []byte("links:\n  tickets:\n    ENG: https://example.com/{key}\n")
	if err := os.WriteFile(path, before, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(); err == nil || !strings.Contains(err.Error(), "trackers.<PREFIX>") {
		t.Fatalf("hard cut: %v", err)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(before) {
		t.Fatal("legacy config mutated")
	}
	cfg := config.Config{Trackers: map[string]config.Tracker{"ENG": {Kind: "linear", Link: "https://example.com/{key}"}}}
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ticketTracker(&loaded, "eng-42"); err != nil {
		t.Fatal(err)
	}
}

func TestAdoptTicketDiscoversRemoteAndReusesEnvironment(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	source := workflowTestRepo(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitForEnvCLI(t, source, "clone", "--bare", source, remote)
	gitForEnvCLI(t, source, "remote", "add", "origin", remote)
	gitForEnvCLI(t, source, "branch", "bw-42-fix-api")
	gitForEnvCLI(t, source, "push", "origin", "bw-42-fix-api")
	gitForEnvCLI(t, source, "branch", "-D", "bw-42-fix-api")
	cfg := config.Config{Repositories: map[string]config.Repository{"fixture": {Path: source}}, Trackers: map[string]config.Tracker{"BW": {Kind: "bitwing", Link: "https://example.com/{key}"}}}
	if err := adoptTicket(cfg, adoptOptions{ticket: "BW-42", output: "json"}); err != nil {
		t.Fatal(err)
	}
	sessions, err := env.ListSessions("")
	if err != nil || len(sessions) != 1 {
		t.Fatalf("sessions: %+v %v", sessions, err)
	}
	if len(sessions[0].Repositories) != 1 || sessions[0].Repositories[0].Branch != "bw-42-fix-api" {
		t.Fatalf("adoption: %+v", sessions[0])
	}
	if err := adoptTicket(cfg, adoptOptions{ticket: "BW-42", output: "json"}); err != nil {
		t.Fatal(err)
	}
	sessions, _ = env.ListSessions("")
	if len(sessions) != 1 {
		t.Fatalf("repeated adoption made %d sessions", len(sessions))
	}
	if err := adoptTicket(cfg, adoptOptions{ticket: "BW-99", output: "json"}); err != nil {
		t.Fatal(err)
	}
	sessions, _ = env.ListSessions("")
	if len(sessions) != 2 {
		t.Fatal("no-match ticket did not create an environment")
	}
	gitForEnvCLI(t, source, "branch", "bw-42-other")
	gitForEnvCLI(t, source, "push", "origin", "bw-42-other")
	if err := adoptTicket(cfg, adoptOptions{ticket: "BW-42", output: "json"}); err == nil || !strings.Contains(err.Error(), "multiple branches") {
		t.Fatalf("ambiguity: %v", err)
	}
}

func TestOwnerTicketBranchUsesShowOrExplicitSlug(t *testing.T) {
	repo := workflowTestRepo(t)
	gitForEnvCLI(t, repo, "remote", "add", "origin", "https://github.com/acme/app.git")
	script := filepath.Join(t.TempDir(), "show-ticket")
	marker := filepath.Join(t.TempDir(), "called")
	data := "#!/bin/sh\nprintf '%s' \"$1\" > \"$2\"\nprintf '{\"title\":\"Fix API naming\",\"status\":\"ready\"}'\n"
	if err := os.WriteFile(script, []byte(data), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Trackers: map[string]config.Tracker{"BW": {Kind: "bitwing", Link: "https://example.com/{key}", Show: []string{script, "{key}", marker}}}, Owners: map[string]config.Owner{"acme": {Branch: "{prefix}-{number}-{slug}", Tracker: "ENG"}}}
	got, err := ownerTicketBranch(cfg, repo, "BW-42", "")
	if err != nil || got != "bw-42-fix-api-naming" {
		t.Fatalf("tracker title: %s %v", got, err)
	}
	key, _ := os.ReadFile(marker)
	if string(key) != "BW-42" {
		t.Fatalf("argv key: %s", key)
	}
	cfg.Trackers["BW"] = config.Tracker{Kind: "bitwing", Link: "https://example.com/{key}", Show: []string{"missing-show-executable"}}
	got, err = ownerTicketBranch(cfg, repo, "BW-42", "Explicit Name")
	if err != nil || got != "bw-42-explicit-name" {
		t.Fatalf("slug override: %s %v", got, err)
	}
}

func TestAdoptTicketPreservesLiteralPatternText(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	source := workflowTestRepo(t)
	policy := "project: fixture\ncommands:\n  check:\n    argv: [true]\nlanding:\n  branch: main\n  verify: check\n  branch_pattern: xwingslug/{ticket}-{slug}\n"
	if err := os.WriteFile(filepath.Join(source, ".xwing-env.yaml"), []byte(policy), 0o600); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, source, "add", ".xwing-env.yaml")
	gitForEnvCLI(t, source, "commit", "-m", "configure branch pattern")
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitForEnvCLI(t, source, "clone", "--bare", source, remote)
	gitForEnvCLI(t, source, "remote", "add", "origin", remote)
	branch := "xwingslug/bw-42-fix-api"
	gitForEnvCLI(t, source, "branch", branch)
	gitForEnvCLI(t, source, "push", "origin", branch)
	cfg := config.Config{Repositories: map[string]config.Repository{"fixture": {Path: source}}, Trackers: map[string]config.Tracker{"BW": {Kind: "custom", Link: "https://example.com/{key}"}}}
	if err := adoptTicket(cfg, adoptOptions{ticket: "BW-42", output: "json"}); err != nil {
		t.Fatal(err)
	}
	sessions, err := env.ListSessions("")
	if err != nil || len(sessions) != 1 || len(sessions[0].Repositories) != 1 || sessions[0].Repositories[0].Branch != branch {
		t.Fatalf("remote branch was not adopted: %+v, %v", sessions, err)
	}
}

func TestEnvAddExplicitBranchOverridesTrackerConfiguration(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	repo := workflowTestRepo(t)
	session, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	session, err = env.Annotate(immutableSessionRef(session.ID), []string{"BW-42"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cmdEnvAdd([]string{"--session", immutableSessionRef(session.ID), "--repo", repo, "--branch", "explicit-name", "-o", "json"}); err != nil {
		t.Fatal(err)
	}
	session, err = env.FindSession(immutableSessionRef(session.ID))
	if err != nil || session.Repositories[0].Branch != "explicit-name" {
		t.Fatalf("explicit branch: %+v %v", session, err)
	}
}

func TestConfigEditCreatesValidTrackerConfiguration(t *testing.T) {
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	t.Setenv("EDITOR", "true")
	if err := cmdConfig([]string{"edit"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(config.Path())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "trackers: {}") || strings.Contains(string(data), "tickets:") {
		t.Fatalf("config template: %s", data)
	}
}

func TestTrackerShowRejectsMissingFields(t *testing.T) {
	for _, output := range []string{"null", "{}", `{"title":"name"}`} {
		script := filepath.Join(t.TempDir(), "show")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf '%s' '"+output+"'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, _, err := trackerShow(config.Tracker{Show: []string{script}}, "BW-1"); err == nil {
			t.Fatalf("accepted %s", output)
		}
	}
}

func TestBranchPatternsRejectAmbiguousIdentity(t *testing.T) {
	for _, pattern := range []string{"constant", "{ticket}-{slug}-{slug}", "{ticket}-{unknown}"} {
		if _, err := ticketBranch(pattern, "BW-1", "title"); err == nil {
			t.Fatalf("accepted %s", pattern)
		}
	}
}

func TestAdoptTicketRejectsDifferentAttachedBranch(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	source := workflowTestRepo(t)
	remote := filepath.Join(t.TempDir(), "remote.git")
	gitForEnvCLI(t, source, "clone", "--bare", source, remote)
	gitForEnvCLI(t, source, "remote", "add", "origin", remote)
	gitForEnvCLI(t, source, "branch", "bw-42-fix-api")
	gitForEnvCLI(t, source, "push", "origin", "bw-42-fix-api")
	session, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := env.AddRepository(immutableSessionRef(session.ID), source, "unrelated-work", "main")
	if err != nil {
		t.Fatal(err)
	}
	dirty := filepath.Join(result.Path, "local-note")
	if err := os.WriteFile(dirty, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Repositories: map[string]config.Repository{"fixture": {Path: source}}, Trackers: map[string]config.Tracker{"BW": {Kind: "example", Link: "https://example.com/{key}"}}}
	err = adoptTicket(cfg, adoptOptions{ticket: "BW-42", join: immutableSessionRef(session.ID), output: "json"})
	if err == nil || !strings.Contains(err.Error(), "already attached on branch unrelated-work") {
		t.Fatalf("wrong branch accepted: %v", err)
	}
	after, err := env.FindSession(immutableSessionRef(session.ID))
	if err != nil {
		t.Fatal(err)
	}
	if after.Repositories[0].Branch != "unrelated-work" || after.Ticket != "" {
		t.Fatalf("failed adoption mutated environment: %+v", after)
	}
	if data, err := os.ReadFile(dirty); err != nil || string(data) != "keep" {
		t.Fatalf("local edits lost: %s %v", data, err)
	}
}

func TestTicketTrackerRefusesPromptWhenStdinIsNotATerminal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("XWING_CONFIG", path)
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	previous := os.Stdin
	os.Stdin = null
	defer func() { os.Stdin = previous }()
	cfg := config.Config{Trackers: map[string]config.Tracker{"ENG": {Kind: "linear", Link: "https://example.com/{key}"}}}
	_, err = ticketTracker(&cfg, "BW-42")
	if err == nil || !strings.Contains(err.Error(), "unknown tracker BW") {
		t.Fatalf("null stdin prompted instead of failing: %v", err)
	}
	if _, ok := cfg.Trackers["BW"]; ok {
		t.Fatal("refusal recorded a tracker")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("refusal wrote %s: %v", path, statErr)
	}
}

func TestTicketTrackerResolvesFromGlobalConfigOutsideAnyRepository(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("XWING_CONFIG", path)
	saved := config.Config{Trackers: map[string]config.Tracker{"BW": {Kind: "bitwing", Link: "https://example.com/{key}"}}}
	if err := config.Save(saved); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	loaded, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	tracker, err := ticketTracker(&loaded, "BW-42")
	if err != nil || tracker.Kind != "bitwing" {
		t.Fatalf("outside a repository: %+v %v", tracker, err)
	}
}
