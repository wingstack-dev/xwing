package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestSetProfileCreatesSearchableMultiRepoEnvironment(t *testing.T) {
	bin := buildXwing(t)
	root := t.TempDir()
	home := filepath.Join(root, "xwing-home")
	first := initWorkspaceRepo(t, filepath.Join(root, "first"))
	second := initWorkspaceRepo(t, filepath.Join(root, "second"))
	if err := os.WriteFile(filepath.Join(first, ".envrc"), []byte("export LOCAL=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(first, ".terraform"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(first, ".terraform", "local"), []byte("cache\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.yaml")
	configBody := "repositories:\n  second:\n    path: " + second + "\n    default_branch: main\nprofiles:\n  stack:\n    repositories: [second]\n    copy:\n      include: [.envrc, .terraform]\n      exclude: [.terraform]\ntrackers:\n  BW:\n    kind: example\n    link: https://linear.example/issue/{key}\nlinks:\n  default_host: https://github.com\n"
	if err := os.WriteFile(configPath, []byte(configBody), 0o644); err != nil {
		t.Fatal(err)
	}

	run := func(dir string, args ...string) []byte {
		t.Helper()
		command := exec.Command(bin, args...)
		command.Dir = dir
		command.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_CONFIG="+configPath, "XWING_SOURCE_DIR="+t.TempDir())
		out, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return out
	}
	var created struct {
		Environment env.Session `json:"environment"`
		Root        string      `json:"root"`
		Manifest    string      `json:"manifest"`
	}
	if err := json.Unmarshal(run(first, "env", "set", "--profile", "stack", "--ticket", "BW-1", "--pr", "acme/first#12", "--description", "first note", "--offline", "-o", "json"), &created); err != nil {
		t.Fatal(err)
	}
	if created.Environment.ID == "" || len(created.Environment.Repositories) != 2 || len(created.Environment.Notes) != 1 {
		t.Fatalf("created = %+v", created)
	}
	if filepath.Dir(created.Root) != filepath.Join(home, "envs") {
		t.Fatalf("root = %s", created.Root)
	}
	if _, err := os.Stat(created.Manifest); err != nil {
		t.Fatal(err)
	}
	for _, repo := range created.Environment.Repositories {
		if filepath.Dir(repo.Path) != created.Root {
			t.Fatalf("worktree %s is not directly under root", repo.Path)
		}
	}
	var firstWorktree string
	for _, repo := range created.Environment.Repositories {
		if repo.Name == filepath.Base(first) {
			firstWorktree = repo.Path
		}
	}
	if firstWorktree == "" {
		t.Fatalf("first repository missing: %+v", created.Environment.Repositories)
	}
	if _, err := os.Stat(filepath.Join(firstWorktree, ".envrc")); err != nil {
		t.Fatalf("configured copy: %v", err)
	}
	if _, err := os.Stat(filepath.Join(firstWorktree, ".terraform")); !os.IsNotExist(err) {
		t.Fatalf("excluded .terraform was copied: %v", err)
	}
	run(created.Root, "env", "copy", "--path", ".terraform", "--repo", filepath.Base(first))
	if _, err := os.Stat(filepath.Join(firstWorktree, ".terraform", "local")); err != nil {
		t.Fatalf("explicit copy did not override exclusion: %v", err)
	}
	var renamedBranch branchRenameResult
	if err := json.Unmarshal(run(firstWorktree, "env", "branch", "rename", "--name", "feature/redis-stability", "-o", "json"), &renamedBranch); err != nil {
		t.Fatal(err)
	}
	if renamedBranch.OldBranch == renamedBranch.NewBranch || renamedBranch.NewBranch != "feature/redis-stability" {
		t.Fatalf("renamed branch = %+v", renamedBranch)
	}
	activity := decodeNDJSON[env.Event](t, run(firstWorktree, "env", "activity", "-o", "json"))
	if len(activity) == 0 || activity[0].Type != "branch.renamed" {
		t.Fatalf("activity = %+v", activity)
	}
	var health healthReport
	if err := json.Unmarshal(run(firstWorktree, "env", "health", "-o", "json"), &health); err != nil {
		t.Fatal(err)
	}
	if health.Environment != created.Environment.ID || len(health.Checks) == 0 {
		t.Fatalf("health = %+v", health)
	}
	var context workspaceContext
	if err := json.Unmarshal(run(firstWorktree, "env", "context", "-o", "json"), &context); err != nil {
		t.Fatal(err)
	}
	if context.Session.ID != created.Environment.ID || len(context.RecentEvents) == 0 {
		t.Fatalf("context = %+v", context)
	}
	branchCommand := exec.Command("git", "branch", "--show-current")
	branchCommand.Dir = firstWorktree
	branchCommand.Env = gitenv.Environ()
	branchOutput, err := branchCommand.Output()
	if err != nil || strings.TrimSpace(string(branchOutput)) != renamedBranch.NewBranch {
		t.Fatalf("checked out branch = %q, %v", branchOutput, err)
	}
	var updated struct {
		Environment env.Session `json:"environment"`
	}
	if err := json.Unmarshal(run(created.Root, "env", "set", "--description", "second note", "-o", "json"), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Environment.Notes) != 2 {
		t.Fatalf("notes = %+v", updated.Environment.Notes)
	}
	var current struct {
		Number int    `json:"number"`
		Handle string `json:"handle"`
		Path   string `json:"path"`
	}
	if err := json.Unmarshal(run(created.Root, "env", "current", "-o", "json"), &current); err != nil {
		t.Fatal(err)
	}
	if current.Number == 0 || current.Handle == "" || current.Path != created.Root {
		t.Fatalf("current = %+v", current)
	}
	links := decodeNDJSON[workspaceLink](t, run(created.Root, "env", "links", "-o", "json"))
	if len(links) != 2 || links[0].URL != "https://linear.example/issue/BW-1" || links[1].URL != "https://github.com/acme/first/pull/12" {
		t.Fatalf("links = %+v", links)
	}
	run(created.Root, "env", "rename", "--session", current.Handle, "--name", "terraform-test")
	run(created.Root, "config", "profile", "create", "--name", "captured", "--from-current")
	configData, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(configData), "captured:") {
		t.Fatalf("captured profile missing from config:\n%s", configData)
	}
	run(created.Root, "env", "archive")
	archivedManifest, err := os.ReadFile(created.Manifest)
	if err != nil || !strings.Contains(string(archivedManifest), "status: archived") {
		t.Fatalf("archive manifest: %q %v", archivedManifest, err)
	}
	run(first, "env", "restore", "--session", created.Environment.ID)
	if _, err := os.Stat(created.Manifest); err != nil {
		t.Fatalf("restore: %v", err)
	}
	activity = decodeNDJSON[env.Event](t, run(created.Root, "env", "activity", "-o", "json"))
	if len(activity) < 2 || activity[0].Type != "environment.restored" {
		t.Fatalf("restored activity = %+v", activity)
	}
}

func TestSetRecordsUnresolvableProfileMemberAsPending(t *testing.T) {
	bin := buildXwing(t)
	root := t.TempDir()
	home := filepath.Join(root, "xwing-home")
	missing := filepath.Join(root, "not-cloned")
	configPath := filepath.Join(root, "config.yaml")
	configBody := "repositories:\n  absent:\n    path: " + missing + "\n    default_branch: main\nprofiles:\n  broken:\n    repositories: [absent]\n"
	if err := os.WriteFile(configPath, []byte(configBody), 0o644); err != nil {
		t.Fatal(err)
	}
	processEnv := append(gitenv.Environ(), "XWING_HOME="+home, "XWING_CONFIG="+configPath, "XWING_SOURCE_DIR="+t.TempDir())
	create := exec.Command(bin, "env", "set", "--profile", "broken", "--profile-only", "--offline", "-o", "json")
	create.Dir, create.Env = root, processEnv
	output, createErr := create.CombinedOutput()
	if createErr == nil || !strings.Contains(string(output), `"warnings":["absent:`) || !strings.Contains(string(output), "is incomplete") {
		t.Fatalf("set missing profile member = %v, %q", createErr, output)
	}
	var created struct {
		Environment env.Session `json:"environment"`
	}
	if err := json.NewDecoder(strings.NewReader(string(output))).Decode(&created); err != nil {
		t.Fatal(err)
	}
	if len(created.Environment.PendingRepositories) != 1 {
		t.Fatalf("environment = %+v", created.Environment)
	}
	pending := created.Environment.PendingRepositories[0]
	if pending.Name != "absent" || pending.Source != missing || pending.Base != "main" || pending.Branch == "" || !strings.Contains(pending.Error, "not found") {
		t.Fatalf("pending repository = %+v", pending)
	}
}

// Refresh must retry the repositories the environment was created for, and resume
// once they appear.
func TestRefreshFromAnotherDirectoryCannotAdoptAnUnrelatedRepository(t *testing.T) {
	bin := buildXwing(t)
	root := t.TempDir()
	// hack: the child processes report their working directory with symlinks resolved.
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	home := filepath.Join(root, "xwing-home")
	userHome := filepath.Join(root, "home")
	intended := filepath.Join(root, "intended")
	decoy := filepath.Join(root, "decoy")
	elsewhere := filepath.Join(root, "elsewhere")
	// safety: intended/web exists but is not a repository yet, so the bare name "web" resolves
	// to it and fails setup rather than falling back to ~/code/web.
	for _, dir := range []string{userHome, decoy, elsewhere, filepath.Join(intended, "web")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	configPath := filepath.Join(root, "config.yaml")
	configBody := "repositories:\n  app:\n    path: ./app\n    default_branch: main\nprofiles:\n  stack:\n    repositories: [app, web]\n"
	if err := os.WriteFile(configPath, []byte(configBody), 0o644); err != nil {
		t.Fatal(err)
	}
	processEnv := append(gitenv.Environ(), "XWING_HOME="+home, "XWING_CONFIG="+configPath, "XWING_SOURCE_DIR="+t.TempDir(), "HOME="+userHome)
	run := func(dir string, args ...string) (string, error) {
		t.Helper()
		command := exec.Command(bin, args...)
		command.Dir, command.Env = dir, processEnv
		out, err := command.CombinedOutput()
		return string(out), err
	}

	output, createErr := run(intended, "env", "set", "--profile", "stack", "--profile-only", "--offline", "-o", "json")
	if createErr == nil {
		t.Fatalf("set with two unresolvable members must exit nonzero:\n%s", output)
	}
	var created struct {
		Environment env.Session `json:"environment"`
	}
	if err := json.NewDecoder(strings.NewReader(output)).Decode(&created); err != nil {
		t.Fatalf("decode %q: %v", output, err)
	}
	recorded := map[string]string{}
	for _, pending := range created.Environment.PendingRepositories {
		recorded[pending.Name] = pending.Source
	}
	if !filepath.IsAbs(recorded["app"]) || !filepath.IsAbs(recorded["web"]) ||
		!sameCleanPath(recorded["app"], filepath.Join(intended, "app")) || !sameCleanPath(recorded["web"], filepath.Join(intended, "web")) {
		t.Fatalf("pending sources must be absolute and anchored to the creating directory: %+v", recorded)
	}

	// safety: fetchable repositories with the same names, unrelated to the environment:
	// adopting one would look like a complete, ready environment.
	for _, name := range []string{"app", "web"} {
		path := initWorkspaceRepoWithOrigin(t, filepath.Join(decoy, name), filepath.Join(root, "decoy-remotes", name+".git"))
		if err := os.WriteFile(filepath.Join(path, "DECOY.md"), []byte("unrelated\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitForEnvCLI(t, path, "add", "DECOY.md")
		gitForEnvCLI(t, path, "commit", "-m", "decoy")
		gitForEnvCLI(t, path, "push", "origin", "main")
	}
	refreshOutput, refreshErr := run(decoy, "env", "repair", "--session", created.Environment.ID)
	if refreshErr == nil {
		t.Fatalf("refresh with unresolved members must exit nonzero:\n%s", refreshOutput)
	}
	afterDecoy := showEnvironment(t, bin, processEnv, decoy, created.Environment.ID)
	if len(afterDecoy.Repositories) != 0 || len(afterDecoy.PendingRepositories) != 2 {
		t.Fatalf("refresh adopted repositories from its own directory: %+v", afterDecoy)
	}

	// safety: the intended repositories appear: the same pending records must resume, from a
	// third directory that holds neither of them.
	for _, name := range []string{"app", "web"} {
		initWorkspaceRepoWithOrigin(t, filepath.Join(intended, name), filepath.Join(root, "remotes", name+".git"))
	}
	if resumeOutput, resumeErr := run(elsewhere, "env", "repair", "--session", created.Environment.ID); resumeErr != nil {
		t.Fatalf("refresh must resume once the recorded repositories exist: %v\n%s", resumeErr, resumeOutput)
	}
	resumed := showEnvironment(t, bin, processEnv, elsewhere, created.Environment.ID)
	if len(resumed.Repositories) != 2 || len(resumed.PendingRepositories) != 0 {
		t.Fatalf("resumed environment = %+v", resumed)
	}
	for _, repo := range resumed.Repositories {
		if !sameCleanPath(repo.Source, filepath.Join(intended, repo.Name)) {
			t.Fatalf("member %q resolved to %q", repo.Name, repo.Source)
		}
		if _, err := os.Stat(filepath.Join(repo.Path, "DECOY.md")); !os.IsNotExist(err) {
			t.Fatalf("worktree %s carries unrelated content: %v", repo.Path, err)
		}
	}
}

func showEnvironment(t *testing.T, bin string, processEnv []string, dir, id string) env.Session {
	t.Helper()
	command := exec.Command(bin, "env", "show", "--session", id, "-o", "json")
	command.Dir, command.Env = dir, processEnv
	out, err := command.Output()
	if err != nil {
		t.Fatalf("xwing env show %s: %v\n%s", id, err, out)
	}
	var session env.Session
	if err := json.Unmarshal(out, &session); err != nil {
		t.Fatalf("decode %q: %v", out, err)
	}
	return session
}

func TestPendingSourcesAreFrozenWhereTheyStillHaveMeaning(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	cfg := config.Config{Repositories: map[string]config.Repository{
		"relative": {Path: "./checkouts/app", DefaultBranch: "main"},
		"absolute": {Path: filepath.Join(dir, "elsewhere"), DefaultBranch: "trunk"},
	}}
	for name, want := range map[string]string{
		"relative": filepath.Join(dir, "checkouts", "app"),
		"absolute": filepath.Join(dir, "elsewhere"),
		"./local":  filepath.Join(dir, "local"),
	} {
		source, repoCfg := pendingRepositorySource(cfg, name)
		if source != want {
			t.Fatalf("pending source for %q = %q, want %q", name, source, want)
		}
		if name == "relative" && repoCfg.DefaultBranch != "main" {
			t.Fatalf("configured policy lost for %q: %+v", name, repoCfg)
		}
	}
	if source, _ := pendingRepositorySource(cfg, "bare-name"); !filepath.IsAbs(source) {
		t.Fatalf("bare name recorded as %q", source)
	}
}

func TestPendingRetryRefusesSourcesTheWorkingDirectoryWouldRedefine(t *testing.T) {
	dir := t.TempDir()
	repo := initWorkspaceRepo(t, filepath.Join(dir, "app"))
	t.Chdir(dir)
	_, _, _, err := resolvePendingRepository(config.Config{}, env.PendingRepository{Name: "app", Source: "app", Branch: "work", Base: "main"})
	if err == nil {
		t.Fatal("a relative recorded source must not resolve against the current directory")
	}
	if !strings.Contains(err.Error(), "not absolute") {
		t.Fatalf("error = %v", err)
	}
	// safety: a configured alias with a relative path keeps its policy but still points at the
	// recorded source rather than at whatever ./app means here.
	cfg := config.Config{Repositories: map[string]config.Repository{
		"app": {Path: "./app", DefaultBranch: "main", Dependencies: []config.DependencyRule{{Path: "web"}}},
	}}
	source, resolved, configured, err := resolvePendingRepository(cfg, env.PendingRepository{Name: "app", Source: repo, Branch: "work", Base: "main"})
	if err != nil || !configured || !sameCleanPath(source, repo) || len(resolved.Dependencies) != 1 {
		t.Fatalf("relative alias retry = %q, %+v, %t, %v", source, resolved, configured, err)
	}
}

func TestFinderPresentationDeduplicatesAndHidesGeneratedBranches(t *testing.T) {
	now := time.Now().UTC()
	s := env.Session{
		ID: "abcdef0123456789", Number: 7, Ticket: "TEST-123",
		Tickets:   []env.Annotation{{Value: "TEST-123"}},
		Notes:     []env.Annotation{{Value: "same note"}, {Value: "same note"}},
		CreatedAt: now.Add(-7 * 24 * time.Hour).Format(time.RFC3339), LastEnteredAt: now.Add(-2 * time.Hour).Format(time.RFC3339),
		Repositories: []env.RepositoryState{{Name: "app", Branch: "xwing/abcdef0"}, {Name: "api", Branch: "feature/custom"}},
	}
	row := switchRow(s, env.Lifecycle{}, false, "relative")
	if strings.Count(row, "TEST-123") != 1 {
		t.Fatalf("ticket was not deduplicated: %s", row)
	}
	if strings.Contains(row, "xwing/") {
		t.Fatalf("generated branch leaked into row: %s", row)
	}
	if !strings.Contains(row, "app api:feature/custom") {
		t.Fatalf("row = %s", row)
	}
	if got := finderTime(s.CreatedAt, "relative"); got != "7d ago" {
		t.Fatalf("relative created = %q", got)
	}
	if got := finderTime(s.CreatedAt, "absolute"); got != now.Add(-7*24*time.Hour).Local().Format("2006-01-02") {
		t.Fatalf("absolute created = %q", got)
	}
	preview := finderPreview(s, config.Config{})
	for _, want := range []string{"Environment #007", s.ID, "branch: xwing/abcdef0", "TEST-123"} {
		if !strings.Contains(preview, want) {
			t.Fatalf("preview missing %q:\n%s", want, preview)
		}
	}
}

func TestFinderHealthHighlightsActionableState(t *testing.T) {
	repoPath := t.TempDir()
	s := env.Session{Status: "ready", Repositories: []env.RepositoryState{{Path: repoPath, Dirty: true}}}
	if got := sessionHealth(s); got != "dirty" {
		t.Fatalf("health = %q", got)
	}
	s.PendingRepositories = []env.PendingRepository{{Name: "api"}}
	if got := sessionHealth(s); got != "incomplete" {
		t.Fatalf("health = %q", got)
	}
	s.PendingRepositories = nil
	s.Repositories[0].Dependencies = []env.DependencyState{{Status: "error", Reason: "npm unavailable"}}
	if err := os.Remove(repoPath); err != nil {
		t.Fatal(err)
	}
	if got := sessionHealth(s); got != "missing" {
		t.Fatalf("missing worktree must outrank dependency state; health = %q", got)
	}
}

func TestRepositorySetupMatchesCanonicalAndLinkedPaths(t *testing.T) {
	root := t.TempDir()
	repo := initWorkspaceRepo(t, filepath.Join(root, "repo"))
	link := filepath.Join(root, "repo-link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Repositories: map[string]config.Repository{
		"app": {Path: link, Dependencies: []config.DependencyRule{{Path: "web"}}},
	}}
	for _, candidate := range []string{"app", repo, link} {
		path, resolved, configured, err := resolveRepositorySetup(cfg, candidate)
		if err != nil || !configured || !sameCleanPath(path, repo) || len(resolved.Dependencies) != 1 {
			t.Fatalf("resolve %q = %q, %+v, %t, %v", candidate, path, resolved, configured, err)
		}
	}
	linked := filepath.Join(root, "linked")
	gitForEnvCLI(t, repo, "worktree", "add", "-b", "linked-work", linked, "main")
	path, resolved, configured, err := resolveRepositorySetup(cfg, linked)
	if err != nil || !configured || !sameCleanPath(path, repo) || len(resolved.Dependencies) != 1 {
		t.Fatalf("resolve linked worktree = %q, %+v, %t, %v", path, resolved, configured, err)
	}
}

func TestPendingRepositoryFallsBackToRecordedSource(t *testing.T) {
	repo := initWorkspaceRepo(t, filepath.Join(t.TempDir(), "repo"))
	pending := env.PendingRepository{Name: "removed-alias", Source: repo, Branch: "pending-work", Base: "main"}
	path, resolved, configured, err := resolvePendingRepository(config.Config{}, pending)
	if err != nil || configured || !sameCleanPath(path, repo) || len(resolved.Dependencies) != 0 {
		t.Fatalf("pending fallback = %q, %+v, %t, %v", path, resolved, configured, err)
	}
}

func TestAgentModeCreatesDeterministically(t *testing.T) {
	o, err := parseSet([]string{"--ticket", "BW-1", "--agent"})
	if err != nil {
		t.Fatal(err)
	}
	if !o.agent || !o.newSession {
		t.Fatalf("options = %+v", o)
	}
}

func TestLifecycleHooksAreExplicitAndRunAtSessionRoot(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XWING_HOME", home)
	s := env.Session{ID: "hook-session", Number: 9}
	root := env.SessionPath(s.ID)
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := runSessionHooks(s, "enter", []string{"printf hook > marker"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, "marker"))
	if err != nil || string(data) != "hook" {
		t.Fatalf("marker = %q, %v", data, err)
	}
}

// Refresh requires a real origin: a member it cannot fetch stays pending as a stale
// checkout.
func initWorkspaceRepoWithOrigin(t *testing.T, path, remote string) string {
	t.Helper()
	if err := os.MkdirAll(remote, 0o755); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, remote, "init", "--bare", "-b", "main")
	repo := initWorkspaceRepo(t, path)
	gitForEnvCLI(t, repo, "remote", "add", "origin", remote)
	gitForEnvCLI(t, repo, "push", "-u", "origin", "main")
	return repo
}

func initWorkspaceRepo(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, path, "init", "-b", "main")
	gitForEnvCLI(t, path, "config", "user.email", "t@example.com")
	gitForEnvCLI(t, path, "config", "user.name", "Tester")
	gitForEnvCLI(t, path, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(path, "README.md"), []byte("ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, path, "add", "README.md")
	gitForEnvCLI(t, path, "commit", "-m", "initial")
	return path
}

// A hook exports GIT_DIR, and a caller that also exports GIT_WORK_TREE hands the
// pair to everything it launches. currentRepo names no repository of its own, so
// without the scrub that pair wins over the directory the operator is standing in.
func TestCurrentRepoIgnoresAnInheritedGitDir(t *testing.T) {
	root := t.TempDir()
	hook := filepath.Join(root, "hook")
	standing := filepath.Join(root, "standing")
	for _, dir := range []string{hook, standing} {
		gitForEnvCLI(t, root, "init", "--quiet", dir)
	}
	t.Setenv("GIT_DIR", filepath.Join(hook, ".git"))
	t.Setenv("GIT_WORK_TREE", hook)
	t.Chdir(standing)

	got, err := currentRepo()
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(standing)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Errorf("currentRepo() = %q, want the directory it was run in, %q", got, want)
	}
}

func TestSetAcceptsBothOutputFlagSpellings(t *testing.T) {
	for _, args := range [][]string{
		{"-o", "json"},
		{"--output", "json"},
		{"--output=json"},
		{"-o", "human"},
	} {
		want := "json"
		if args[len(args)-1] == "human" {
			want = "pretty"
		}
		o, err := parseSet(args)
		if err != nil || o.output != want {
			t.Errorf("parseSet(%v) = %q, %v", args, o.output, err)
		}
	}
}

// The mutation runs after parsing, so a typo has to be caught here or it is
// caught after the environment already changed.
func TestSetRejectsABadOutputModeBeforeMutating(t *testing.T) {
	for _, args := range [][]string{
		{"-o", "bogus"},
		{"--output", "bogus"},
		{"--output="},
		{"-o", ""},
	} {
		if _, err := parseSet(args); err == nil {
			t.Errorf("parseSet(%v) accepted an unusable mode", args)
		} else if !strings.Contains(err.Error(), "pretty") || !strings.Contains(err.Error(), "plain") {
			t.Errorf("parseSet(%v) error should name the canon: %v", args, err)
		}
	}
}
