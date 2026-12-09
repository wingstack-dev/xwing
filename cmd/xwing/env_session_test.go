package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/toolstore"
)

func TestEnvSessionCLIStartsEmptyAddsAndDiscoversRepository(t *testing.T) {
	bin := buildXwing(t)
	home := filepath.Join(t.TempDir(), "xwing-home")
	repo := filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "init", "-b", "main")
	gitForEnvCLI(t, repo, "config", "user.email", "t@example.com")
	gitForEnvCLI(t, repo, "config", "user.name", "Tester")
	gitForEnvCLI(t, repo, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "add", "README.md")
	gitForEnvCLI(t, repo, "commit", "-m", "initial")

	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+t.TempDir())
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	var created struct {
		Session env.Session `json:"session"`
		Created bool        `json:"created"`
	}
	if err := json.Unmarshal([]byte(run("env", "create", "--name", "research", "--ticket", "WORK-42", "-o", "json")), &created); err != nil {
		t.Fatal(err)
	}
	if !created.Created || created.Session.ID == "" || len(created.Session.Repositories) != 0 {
		t.Fatalf("empty create = %+v", created)
	}
	wantSessionPath := filepath.Join(home, "envs", strconv.Itoa(created.Session.Number))
	if created.Session.Path != wantSessionPath {
		t.Fatalf("authoritative session path = %q, want %q", created.Session.Path, wantSessionPath)
	}

	var added env.Result
	if err := json.Unmarshal([]byte(run("env", "add", "--session", "research", "--repo", repo, "--branch", "research-work", "-o", "json")), &added); err != nil {
		t.Fatal(err)
	}
	if added.SessionID != created.Session.ID || !added.Stale {
		t.Fatalf("offline add = %+v", added)
	}

	found := decodeNDJSON[env.Session](t, []byte(run("env", "find", "--repo", added.Path, "-o", "json")))
	if len(found) != 1 || found[0].ID != created.Session.ID {
		t.Fatalf("find = %+v", found)
	}
	if found[0].Path != wantSessionPath {
		t.Fatalf("found session path = %q, want %q", found[0].Path, wantSessionPath)
	}
	t.Setenv("XWING_HOME", home)
	const tool, revision = "pinme", "aaaaaaaa"
	toolPath := toolstore.BinPath(tool, revision)
	if err := os.MkdirAll(filepath.Dir(toolPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(toolPath, []byte("#!/bin/sh\necho pinned\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := toolstore.Promote(tool, revision); err != nil {
		t.Fatal(err)
	}
	var pinned toolstore.Manifest
	if err := json.Unmarshal([]byte(run("tool", "pin", "--env", added.Path, "-o", "json")), &pinned); err != nil {
		t.Fatal(err)
	}
	if pinned.Worktree != added.Path || pinned.Tools[tool] != revision {
		t.Fatalf("session pin = %+v", pinned)
	}
	if got := strings.TrimSpace(run("tool", "resolve", "--env", added.Path, tool, "-o", "plain")); got != toolPath {
		t.Fatalf("resolved session tool = %q, want %q", got, toolPath)
	}
	if got := strings.TrimSpace(run("env", "exec", "--session", "research", "--repo", repo, "--", "git", "rev-parse", "--abbrev-ref", "HEAD")); got != "research-work" {
		t.Fatalf("exec branch = %q", got)
	}
}

func TestEnvRefreshAnnouncesReconciliationForPeople(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	session, _, err := env.CreateSession("refresh-target", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}

	out, err := applicationCLI(t, bin, "env", "refresh", "--session", session.ID, "-o", "pretty")
	if err != nil {
		t.Fatalf("refresh: %v: %s", err, out)
	}
	if !strings.Contains(string(out), "Refreshing environment #") || !strings.Contains(string(out), "Refresh complete for environment #") {
		t.Fatalf("refresh did not announce reconciliation: %s", out)
	}

	out, err = applicationCLI(t, bin, "env", "refresh", "--session", session.ID, "-o", "json")
	if err != nil {
		t.Fatalf("json refresh: %v: %s", err, out)
	}
	var refreshed env.Session
	if err := json.Unmarshal(out, &refreshed); err != nil {
		t.Fatalf("json refresh was polluted: %v: %s", err, out)
	}
}

func TestEnvCommandsUseTheEnclosingSessionWhenOmitted(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	source := initWorkspaceRepoWithOrigin(t, filepath.Join(t.TempDir(), "source"), filepath.Join(t.TempDir(), "origin.git"))
	session, _, err := env.CreateSession("current-session", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = env.AddRepository(session.ID, source, "current-session", "main")
	if err != nil {
		t.Fatal(err)
	}
	worktree := session.Repositories[0].Path
	run := func(args ...string) ([]byte, error) {
		t.Helper()
		command := exec.Command(bin, args...)
		command.Dir, command.Env = worktree, os.Environ()
		return command.CombinedOutput()
	}
	assertSession := func(label string, args ...string) {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("%s: %v: %s", label, err, out)
		}
		var got env.Session
		if err := json.Unmarshal(out, &got); err != nil || got.ID != session.ID {
			t.Fatalf("%s did not use enclosing session: %v: %s", label, err, out)
		}
	}

	assertSession("status", "env", "status", "-o", "json")
	assertSession("refresh", "env", "refresh", "-o", "json")
	assertSession("policy", "env", "policy", "--freshness", "off", "-o", "json")

	out, err := run("env", "enter", "-o", "plain")
	if err != nil || strings.TrimSpace(string(out)) != worktree {
		t.Fatalf("enter: %v: %s", err, out)
	}
	out, err = run("env", "exec", "--", "pwd")
	if err != nil || strings.TrimSpace(string(out)) != worktree {
		t.Fatalf("exec: %v: %s", err, out)
	}

	extra := initWorkspaceRepoWithOrigin(t, filepath.Join(t.TempDir(), "extra"), filepath.Join(t.TempDir(), "extra-origin.git"))
	out, err = run("env", "add", "--repo", extra, "--branch", "extra-work", "-o", "json")
	if err != nil {
		t.Fatalf("add: %v: %s", err, out)
	}
	var added env.Result
	if err := json.Unmarshal(out, &added); err != nil || added.SessionID != session.ID {
		t.Fatalf("add did not use enclosing session: %v: %s", err, out)
	}
}

func TestCandidateToolsUseTheEnclosingSessionWhenOmitted(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	source := initWorkspaceRepoWithOrigin(t, filepath.Join(t.TempDir(), "source"), filepath.Join(t.TempDir(), "origin.git"))
	session, _, err := env.CreateSession("candidate-session", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = env.AddRepository(session.ID, source, "candidate-session", "main")
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(bin, "tool", "resolve", "missing", "-o", "json")
	command.Dir, command.Env = session.Repositories[0].Path, os.Environ()
	out, err := command.CombinedOutput()
	if err == nil || strings.Contains(string(out), "--env") {
		t.Fatalf("candidate tool did not use enclosing session: %v: %s", err, out)
	}
}

func TestEnvSessionCLIKeepsNameAndTicketReferencesUnique(t *testing.T) {
	bin := buildXwing(t)
	home := filepath.Join(t.TempDir(), "xwing-home")
	run := func(args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+t.TempDir())
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	mustRun := func(args ...string) string {
		t.Helper()
		out, err := run(args...)
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return out
	}

	var first struct {
		Session env.Session `json:"session"`
		Created bool        `json:"created"`
	}
	if err := json.Unmarshal([]byte(mustRun("env", "create", "--name", "alpha", "--ticket", "BW-DUPE", "-o", "json")), &first); err != nil {
		t.Fatal(err)
	}
	var reused struct {
		Session env.Session `json:"session"`
		Created bool        `json:"created"`
	}
	if err := json.Unmarshal([]byte(mustRun("env", "create", "--name", "alpha", "--ticket", "BW-DUPE", "-o", "json")), &reused); err != nil {
		t.Fatal(err)
	}
	if !first.Created || reused.Created || first.Session.ID != reused.Session.ID {
		t.Fatalf("create/reuse = first %+v reused %+v", first, reused)
	}

	for _, ref := range []string{"alpha", "BW-DUPE"} {
		var found env.Session
		if err := json.Unmarshal([]byte(mustRun("env", "status", "--session", ref, "-o", "json")), &found); err != nil {
			t.Fatal(err)
		}
		if found.ID != first.Session.ID {
			t.Fatalf("status %q = %+v", ref, found)
		}
	}
	for _, args := range [][]string{
		{"env", "create", "--name", "beta", "--ticket", "BW-DUPE"},
		{"env", "create", "--name", "BW-DUPE"},
		{"env", "create", "--name", "gamma", "--ticket", "alpha"},
	} {
		out, err := run(args...)
		if err == nil || !strings.Contains(out, "already identifies") {
			t.Fatalf("xwing %v = err %v, output %q", args, err, out)
		}
	}
}

func TestEnvSessionCLIRejectsNamesAndTicketsClaimedByIDs(t *testing.T) {
	bin := buildXwing(t)
	home := filepath.Join(t.TempDir(), "xwing-home")
	source := t.TempDir()
	writeEnvSessionFixture(t, home, env.Session{
		Version: 1, ID: "abcdef0123456789", Name: "owner", Ticket: "OWNER-1",
		CreatedAt: time.Now().UTC().Format(time.RFC3339), UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Freshness: env.FreshnessFetch, Published: env.PublishedDeny,
	})
	run := func(args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+source)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for _, args := range [][]string{
		{"env", "create", "--name", "abc"},
		{"env", "create", "--name", "candidate", "--ticket", "abcdef"},
		{"env", "create", "--name", "abcdef0123456789"},
	} {
		out, err := run(args...)
		if err == nil || !strings.Contains(out, "session ID or prefix") {
			t.Fatalf("xwing %v = err %v, output %q", args, err, out)
		}
	}
}

func TestEnvSessionCLINewIDsDoNotClaimNamesOrTickets(t *testing.T) {
	bin := buildXwing(t)
	home := filepath.Join(t.TempDir(), "xwing-home")
	source := t.TempDir()
	now := time.Now().UTC().Format(time.RFC3339)
	// safety: a valid persisted namespace covering 12 of the 16 possible first hex digits, so
	// new IDs have to begin c-f.
	for i := 0; i < 6; i++ {
		writeEnvSessionFixture(t, home, env.Session{
			Version: 1, ID: fmt.Sprintf("c%015x", i), Name: fmt.Sprintf("%x", i), Ticket: fmt.Sprintf("%x", i+6),
			CreatedAt: now, UpdatedAt: now, Freshness: env.FreshnessFetch, Published: env.PublishedDeny,
		})
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+source)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return string(out)
	}

	for i := 0; i < 16; i++ {
		var created struct {
			Session env.Session `json:"session"`
		}
		out := run("env", "create", "--name", fmt.Sprintf("worker-%02d", i), "-o", "json")
		if err := json.Unmarshal([]byte(out), &created); err != nil {
			t.Fatalf("decode create %d: %v\n%s", i, err, out)
		}
		if created.Session.ID == "" || strings.ContainsRune("0123456789ab", rune(created.Session.ID[0])) {
			t.Fatalf("new ID %q claims a seeded public name or ticket", created.Session.ID)
		}
	}
	for _, ref := range []string{"0", "5", "6", "b"} {
		var found env.Session
		if err := json.Unmarshal([]byte(run("env", "status", "--session", ref, "-o", "json")), &found); err != nil {
			t.Fatal(err)
		}
		if found.Name != ref && found.Ticket != ref {
			t.Fatalf("status %q = %+v", ref, found)
		}
	}
}

func writeEnvSessionFixture(t *testing.T, home string, session env.Session) {
	t.Helper()
	if session.Repositories == nil {
		session.Repositories = []env.RepositoryState{}
	}
	dir := filepath.Join(home, "sessions", session.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(session, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(filepath.Join(dir, "environment.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestEnvSessionCLIRejectsPositionalSessionReferences(t *testing.T) {
	bin := buildXwing(t)
	cases := []struct {
		name        string
		args        []string
		wantSession bool
	}{
		{name: "add", args: []string{"env", "add", "research", "--repo", "repo"}, wantSession: true},
		{name: "status", args: []string{"env", "status", "research"}, wantSession: true},
		{name: "refresh", args: []string{"env", "refresh", "research"}, wantSession: true},
		{name: "enter", args: []string{"env", "enter", "research"}, wantSession: true},
		{name: "exec", args: []string{"env", "exec", "research", "--", "true"}, wantSession: true},
		{name: "policy", args: []string{"env", "policy", "research"}, wantSession: true},
		{name: "find", args: []string{"env", "find", "unexpected"}},
		{name: "migrate", args: []string{"env", "migrate", "unexpected"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runXwing(t, bin, tc.args...)
			if code == 0 {
				t.Fatalf("xwing %v accepted positional input: %q", tc.args, stdout)
			}
			if !strings.Contains(stderr, "takes no positional arguments") {
				t.Fatalf("xwing %v error = %q", tc.args, stderr)
			}
			if tc.wantSession && !strings.Contains(stderr, "--session") {
				t.Fatalf("xwing %v error does not name --session: %q", tc.args, stderr)
			}
		})
	}
}

func TestEnvFindRequiresRepositoryAndMigrateHelpWorks(t *testing.T) {
	bin := buildXwing(t)
	stdout, stderr, code := runXwing(t, bin, "env", "find", "-o", "json")
	if code == 0 || stdout != "" || !strings.Contains(stderr, "find requires --repo") {
		t.Fatalf("find without --repo: stdout=%q stderr=%q code=%d", stdout, stderr, code)
	}

	stdout, stderr, code = runXwing(t, bin, "env", "migrate", "--help")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "xwing env migrate") {
		t.Fatalf("migrate --help: stdout=%q stderr=%q code=%d", stdout, stderr, code)
	}

	home := filepath.Join(t.TempDir(), "xwing-home")
	flat := filepath.Join(home, "evidence", "0123456789abcdef")
	if err := os.MkdirAll(flat, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(flat, "note.md"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runWithHome := func(args ...string) (string, string, error) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+t.TempDir())
		var out, errs strings.Builder
		cmd.Stdout, cmd.Stderr = &out, &errs
		err := cmd.Run()
		return out.String(), errs.String(), err
	}
	stdout, stderr, runErr := runWithHome("env", "migrate", "--dry-run", "-o", "json")
	if runErr != nil || stderr != "" {
		t.Fatalf("migrate --dry-run: stdout=%q stderr=%q err=%v", stdout, stderr, runErr)
	}
	var dryReport env.MigrationReport
	if err := json.Unmarshal([]byte(stdout), &dryReport); err != nil {
		t.Fatalf("parse migrate --dry-run json: %v\n%s", err, stdout)
	}
	if !dryReport.DryRun || dryReport.Migrated != 0 || len(dryReport.Actions) != 1 {
		t.Fatalf("migrate --dry-run report = %+v", dryReport)
	}
	stdout, stderr, runErr = runWithHome("env", "migrate", "-o", "json")
	if runErr != nil || stderr != "" {
		t.Fatalf("migrate apply: stdout=%q stderr=%q err=%v", stdout, stderr, runErr)
	}
	var applyReport env.MigrationReport
	if err := json.Unmarshal([]byte(stdout), &applyReport); err != nil {
		t.Fatalf("parse migrate apply json: %v\n%s", err, stdout)
	}
	if applyReport.DryRun || applyReport.Migrated != 1 {
		t.Fatalf("migrate apply report = %+v", applyReport)
	}
	if _, err := os.Stat(filepath.Join(home, "evidence", "envs", "0123456789abcdef", "note.md")); err != nil {
		t.Fatalf("migrated evidence missing: %v", err)
	}
}

func gitForEnvCLI(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = gitenv.Environ()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// envAddFixture builds a repository whose "wave" branch carries a commit main
// does not, so a fork point is observable from the worktree contents.
func envAddFixture(t *testing.T) (bin, home, repo, mainTip, waveTip string) {
	t.Helper()
	bin = buildXwing(t)
	home = filepath.Join(t.TempDir(), "xwing-home")
	repo = filepath.Join(t.TempDir(), "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "init", "-b", "main")
	gitForEnvCLI(t, repo, "config", "user.email", "t@example.com")
	gitForEnvCLI(t, repo, "config", "user.name", "Tester")
	gitForEnvCLI(t, repo, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("ready\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "add", "README.md")
	gitForEnvCLI(t, repo, "commit", "-m", "initial")
	mainTip = gitRevision(t, repo, "main")

	gitForEnvCLI(t, repo, "checkout", "-b", "wave")
	if err := os.WriteFile(filepath.Join(repo, "wave.md"), []byte("wave\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "add", "wave.md")
	gitForEnvCLI(t, repo, "commit", "-m", "wave work")
	waveTip = gitRevision(t, repo, "wave")
	gitForEnvCLI(t, repo, "checkout", "main")
	return bin, home, repo, mainTip, waveTip
}

func gitRevision(t *testing.T, dir, ref string) string {
	t.Helper()
	cmd := exec.Command("git", "-C", dir, "rev-parse", ref)
	cmd.Env = gitenv.Environ()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git rev-parse %s in %s: %v", ref, dir, err)
	}
	return strings.TrimSpace(string(out))
}

func runEnvAddCLI(t *testing.T, bin, home string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_SOURCE_DIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("xwing %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func TestEnvAddForksTheNewBranchFromAnExplicitBase(t *testing.T) {
	bin, home, repo, _, waveTip := envAddFixture(t)
	runEnvAddCLI(t, bin, home, "env", "create", "--name", "wave", "-o", "json")

	var added env.Result
	out := runEnvAddCLI(t, bin, home, "env", "add", "--session", "wave", "--repo", repo,
		"--branch", "packet-one", "--base", "wave", "-o", "json")
	if err := json.Unmarshal([]byte(out), &added); err != nil {
		t.Fatal(err)
	}
	if added.Branch != "packet-one" {
		t.Fatalf("branch = %q, want packet-one", added.Branch)
	}
	if added.BaseRevision != waveTip {
		t.Fatalf("base revision = %q, want the wave tip %q", added.BaseRevision, waveTip)
	}
	if got := gitRevision(t, added.Path, "HEAD"); got != waveTip {
		t.Fatalf("worktree HEAD = %q, want the wave tip %q", got, waveTip)
	}
	if _, err := os.Stat(filepath.Join(added.Path, "wave.md")); err != nil {
		t.Fatalf("worktree does not carry the base branch's work: %v", err)
	}

	var session env.Session
	status := runEnvAddCLI(t, bin, home, "env", "status", "--session", "wave", "-o", "json")
	if err := json.Unmarshal([]byte(status), &session); err != nil {
		t.Fatal(err)
	}
	if len(session.Repositories) != 1 || session.Repositories[0].Base != "wave" {
		t.Fatalf("manifest does not record the base: %+v", session.Repositories)
	}
}

func TestEnvAddDefaultsToTheSessionNameAndTheRepositoryDefaultBranch(t *testing.T) {
	bin, home, repo, mainTip, _ := envAddFixture(t)
	runEnvAddCLI(t, bin, home, "env", "create", "--name", "solo", "-o", "json")

	var added env.Result
	out := runEnvAddCLI(t, bin, home, "env", "add", "--session", "solo", "--repo", repo, "-o", "json")
	if err := json.Unmarshal([]byte(out), &added); err != nil {
		t.Fatal(err)
	}
	if added.Branch != "solo" {
		t.Fatalf("branch = %q, want the session name solo", added.Branch)
	}
	if added.BaseRevision != mainTip {
		t.Fatalf("base revision = %q, want the main tip %q", added.BaseRevision, mainTip)
	}
	if _, err := os.Stat(filepath.Join(added.Path, "wave.md")); !os.IsNotExist(err) {
		t.Fatalf("default add forked from wave, not the default branch: %v", err)
	}
}

func TestEnvAddHelpNamesEveryFlag(t *testing.T) {
	bin := buildXwing(t)
	stdout, stderr, code := runXwing(t, bin, "env", "add", "--help")
	if code != 0 || stderr != "" {
		t.Fatalf("env add --help: stderr=%q code=%d", stderr, code)
	}
	for _, flag := range []string{"--session", "--repo", "--branch", "--base", "-o"} {
		if !strings.Contains(stdout, "  "+flag+" ") {
			t.Errorf("env add --help does not describe %s:\n%s", flag, stdout)
		}
	}
}
