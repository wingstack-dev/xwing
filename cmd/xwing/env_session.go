package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/ndjson"
	"github.com/wingstack-dev/xwing/internal/processowner"
)

func cmdEnvAdd(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Add a repository worktree to an existing session. Xwing fetches origin, then
forks the branch from --base. A default-branch base starts at the fetched
remote tip, or at the local tip when it holds unpushed commits. When the two
have diverged, add stops and asks for an explicit --base. If fetch is
unavailable, creation remains usable and status reports the checkout as stale.

Usage:
  xwing env add [--session <id|name|ticket>] --repo <path-or-name> [--branch <branch>] [--base <ref>] [--install] [-o json]

Flags:
  --session <ref>        session to add the repository to, by id, name, or ticket; defaults to the enclosing environment
  --repo <path-or-name>  repository path, or a bare name under the code directory
  --branch <branch>      branch to check out (default: owner pattern for tickets, session name otherwise)
  --slug <text>          branch slug (default: tracker title)
  --base <ref>           ref a new branch forks from: a local branch, a remote
                         branch, or a commit (default: repo default branch)
  --install              install configured repository dependencies after adding the worktree
  -o <fmt>               output format: pretty|json|plain (json when piped)

Adding a repository the session already holds refreshes it and leaves its
branch alone. Local files use the session's captured copy includes and
exclusions; existing destination files are preserved. Configured dependencies
are not installed unless --install is passed.
`)
		return nil
	}
	var session, repo, branch, base, out, slug string
	var install bool
	rest, err := extractFlags(args,
		map[string]*string{"session": &session, "repo": &repo, "branch": &branch, "base": &base, "slug": &slug, "o": &out},
		map[string]*bool{"install": &install})
	if err != nil {
		return err
	}
	session, err = resolveSessionReference("add", session, rest)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	source, repoCfg, configured, err := resolveRepositorySetup(cfg, repo)
	if err != nil {
		return err
	}
	s, findErr := env.FindSession(session)
	if findErr != nil {
		return findErr
	}
	if s.Ticket != "" {
		if branch == "" {
			branch, err = ownerTicketBranch(cfg, source, s.Ticket, slug)
		} else {
			var rule config.Owner
			rule, err = repositoryWorkflow(cfg, source)
			if err == nil {
				warnTrackerMismatch(rule, s.Ticket)
			}
		}
		if err != nil {
			return err
		}
	}
	if base == "" {
		base = repoCfg.DefaultBranch
	}
	_, result, err := addRepositoryWithCopy(session, source, branch, base, cfg, repoCfg, configured, install)
	if err != nil {
		return err
	}
	return printCreateResult(result, false, out)
}

func cmdEnvFind(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env find --repo <path-or-name> [-o json]\n")
		return nil
	}
	var repo, out string
	rest, err := extractFlags(args, map[string]*string{"repo": &repo, "o": &out}, nil)
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("find", rest); err != nil {
		return err
	}
	if strings.TrimSpace(repo) == "" {
		return fmt.Errorf("find requires --repo <path-or-name>")
	}
	sessions, err := env.ListSessions(repo)
	if err != nil {
		return err
	}
	return printSessions(sessions, out)
}

func cmdEnvStatus(args []string) error {
	if helpRequested(args) {
		fmt.Print("Usage:\n  xwing env status [--session <id|name|ticket>] [--refresh] [-o json]\n")
		return nil
	}
	var session, out string
	var refresh bool
	rest, err := extractFlags(args, map[string]*string{"session": &session, "o": &out}, map[string]*bool{"refresh": &refresh})
	if err != nil {
		return err
	}
	session, err = resolveSessionReference("status", session, rest)
	if err != nil {
		return err
	}
	var result env.Session
	if refresh {
		result, err = env.RefreshSession(session, configuredDependencies())
	} else {
		result, err = env.StatusSession(session)
	}
	if err != nil && !env.IsDependencyRefreshError(err) {
		return err
	}
	if printErr := printSession(result, out); printErr != nil {
		return printErr
	}
	return err
}

func cmdEnvRefresh(args []string) error {
	if helpRequested(args) {
		fmt.Print("Refresh repositories and declared dependencies for the enclosing environment, or one named by --session.\n\nUsage:\n  xwing env refresh [--session <id|name|ticket>] [-o json]\n")
		return nil
	}
	var session, out string
	rest, err := extractFlags(args, map[string]*string{"session": &session, "o": &out}, nil)
	if err != nil {
		return err
	}
	session, err = resolveSessionReference("refresh", session, rest)
	if err != nil {
		return err
	}
	target, err := env.FindSession(session)
	if err != nil {
		return err
	}
	if !wantJSON(out) {
		fmt.Fprintf(os.Stderr, "Refreshing environment #%03d: fetching repositories and reconciling dependencies...\n", target.Number)
	}
	result, err := env.RefreshSession(immutableSessionRef(target.ID), configuredDependencies())
	if err != nil && !env.IsDependencyRefreshError(err) {
		return err
	}
	if !wantJSON(out) {
		if err == nil {
			fmt.Fprintf(os.Stderr, "Refresh complete for environment #%03d.\n", result.Number)
		} else {
			fmt.Fprintf(os.Stderr, "Refresh finished with dependency errors for environment #%03d.\n", result.Number)
		}
	}
	if printErr := printSession(result, out); printErr != nil {
		return printErr
	}
	return errors.Join(pendingRepositoriesError(result), err)
}

func cmdEnvEnter(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Refresh a session's Git state and print a contained repository path for shell
command substitution. An empty session prints its stable session directory.
Pass --install to also install missing or stale configured dependencies.

Usage:
  cd "$(xwing env enter [--session <id|name|ticket>] [--repo <path-or-name>] [--install] -o plain)"
`)
		return nil
	}
	var session, repo, out string
	var install bool
	rest, err := extractFlags(args, map[string]*string{"session": &session, "repo": &repo, "o": &out}, map[string]*bool{"install": &install})
	if err != nil {
		return err
	}
	session, err = resolveSessionReference("enter", session, rest)
	if err != nil {
		return err
	}
	var result env.Session
	if install {
		result, err = env.RefreshSession(session, configuredDependencies())
	} else {
		result, err = env.RefreshSessionWithoutInstall(session, configuredDependencies())
	}
	if err != nil && !env.IsDependencyRefreshError(err) {
		return err
	}
	warnings := sessionDependencyWarnings(result, install)
	if !wantJSON(out) {
		printDependencyWarnings(warnings)
	}
	path := env.SessionPath(result.ID)
	if len(result.Repositories) > 0 {
		path, err = sessionRepositoryPath(result, repo)
		if err != nil {
			return err
		}
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"session_id": result.ID, "path": path, "dependency_warnings": warnings, "candidate_tools": discoverCandidateInstallers(result)})
	}
	printCandidateDiscovery(os.Stderr, os.Stderr, discoverCandidateInstallers(result))
	fmt.Println(path)
	return nil
}

func cmdEnvExec(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Refresh a session's Git state before running a command in one contained
repository. Command flags after -- pass through. Pass --install to also install
missing or stale configured dependencies before running the command.

Usage:
  xwing env exec [--session <id|name|ticket>] [--repo <path-or-name>] [--install] [--scratch] -- <command> [args...]

--scratch gives a foreground command a private TMPDIR outside its environment.
Linux/WSL only. Descendants stop when the command exits or Xwing is interrupted;
scratch is removed after verified cleanup. Keep evidence and secrets elsewhere.
Completed leftovers are reclaimed by maintenance; uncertain owners are preserved.
`)
		return nil
	}
	separator := -1
	for i, arg := range args {
		if arg == "--" {
			separator = i
			break
		}
	}
	if separator < 0 || separator == len(args)-1 {
		return fmt.Errorf("exec needs a command after --")
	}
	var session, repo string
	var scratch, install bool
	rest, err := extractFlags(args[:separator], map[string]*string{"session": &session, "repo": &repo}, map[string]*bool{"scratch": &scratch, "install": &install})
	if err != nil {
		return err
	}
	if scratch {
		if err := processowner.Supported(); err != nil {
			return err
		}
	}
	session, err = resolveSessionReference("exec", session, rest)
	if err != nil {
		return err
	}
	var result env.Session
	if install {
		result, err = env.RefreshSession(session, configuredDependencies())
	} else {
		result, err = env.RefreshSessionWithoutInstall(session, configuredDependencies())
	}
	if err != nil && !env.IsDependencyRefreshError(err) {
		return err
	}
	printDependencyWarnings(sessionDependencyWarnings(result, install))
	path, err := sessionRepositoryPath(result, repo)
	if err != nil {
		return err
	}
	if !scratch {
		return runProjectCommand(path, gitenv.Environ(), args[separator+1:], "plain")
	}
	release, err := projectSessionLease(result)
	if err != nil {
		return err
	}
	defer release()
	command := args[separator+1:]
	executable, err := projectExecutable(path, gitenv.Environ(), command[0])
	if err != nil {
		return err
	}
	cmd := exec.Command(executable, command[1:]...)
	cmd.Dir, cmd.Env = path, gitenv.Environ()
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	closeInput, err := projectCommandInput(cmd)
	if err != nil {
		return err
	}
	defer closeInput()
	err = env.RunScratch(projectCommandContext, result, cmd)
	var exited *processowner.ExitError
	if errors.As(err, &exited) {
		return &candidateExitError{err: err, code: exited.ExitCode(), signal: syscall.Signal(exited.SignalCode())}
	}
	return err
}

func sessionRepositoryPath(session env.Session, repo string) (string, error) {
	if len(session.Repositories) == 0 {
		return "", fmt.Errorf("session %q contains no repositories", session.Name)
	}
	if repo == "" {
		if len(session.Repositories) == 1 {
			return session.Repositories[0].Path, nil
		}
		return "", fmt.Errorf("session %q contains %d repositories; pass --repo", session.Name, len(session.Repositories))
	}
	resolved := ""
	if source, _, err := env.ResolveRepo(repo); err == nil {
		resolved = filepath.Clean(source)
	}
	var nameMatches []string
	for _, member := range session.Repositories {
		if filepath.Clean(member.Source) == filepath.Clean(repo) || filepath.Clean(member.Source) == resolved || filepath.Clean(member.Path) == filepath.Clean(repo) {
			return member.Path, nil
		}
		if member.Name == repo {
			nameMatches = append(nameMatches, member.Path)
		}
	}
	if len(nameMatches) == 1 {
		return nameMatches[0], nil
	}
	if len(nameMatches) > 1 {
		return "", fmt.Errorf("session %q contains %d repositories named %q; pass a path", session.Name, len(nameMatches), repo)
	}
	return "", fmt.Errorf("session %q does not contain repository %q", session.Name, repo)
}

func cmdEnvPolicy(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Usage:
  xwing env policy [--session <id|name|ticket>] [--freshness off|fetch|rebase|stash-rebase]
                                                  [--published deny|allow] [-o json]
`)
		return nil
	}
	var session, freshness, published, out string
	rest, err := extractFlags(args, map[string]*string{"session": &session, "freshness": &freshness, "published": &published, "o": &out}, nil)
	if err != nil {
		return err
	}
	session, err = resolveSessionReference("policy", session, rest)
	if err != nil {
		return err
	}
	result, err := env.SetPolicy(session, env.FreshnessPolicy(freshness), env.PublishedPolicy(published))
	if err != nil {
		return err
	}
	return printSession(result, out)
}

func cmdEnvMigrate(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Migrate legacy Xwing storage layouts in one idempotent pass.

Usage:
  xwing env migrate [--dry-run] [-o pretty|json|plain]

Migrates legacy ~/.xwing/worktrees/<repo>/<branch> checkouts, moves
~/.xwing/archives/<id> into in-place ~/.xwing/envs/<number>, moves flat
~/.xwing/evidence/<id> into ~/.xwing/evidence/envs/<id>, moves ~/evidence/<project>
into ~/.xwing/evidence/projects/<project> (when XWING_HOME is ~/.xwing), and
converts legacy .scratch symlinks into real <env>/.scratch directories.
`)
		return nil
	}
	var out string
	var dryRun bool
	rest, err := extractFlags(args, map[string]*string{"o": &out}, map[string]*bool{"dry-run": &dryRun})
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("migrate", rest); err != nil {
		return err
	}
	report, err := env.MigrateStorage(dryRun)
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	verb := "migrated"
	if dryRun {
		verb = "would migrate"
	}
	for _, action := range report.Actions {
		fmt.Printf("%s\t%s\t%s -> %s\n", verb, action.Kind, action.From, action.To)
	}
	for _, skipped := range report.Skipped {
		fmt.Printf("skipped\t%s\t%s\t%s\n", skipped.Kind, skipped.From, skipped.Note)
	}
	for _, warning := range report.Warnings {
		fmt.Printf("warning\t%s\n", warning)
	}
	if len(report.Actions) == 0 && len(report.Skipped) == 0 {
		fmt.Println("nothing to migrate")
		return nil
	}
	fmt.Printf("%s %d items (%d skipped)\n", verb, len(report.Actions), len(report.Skipped))
	return nil
}

func resolveSessionReference(command, session string, rest []string) (string, error) {
	if len(rest) > 0 {
		return "", fmt.Errorf("%s takes no positional arguments, got %q; pass --session <id|name|ticket>", command, rest[0])
	}
	if session = strings.TrimSpace(session); session != "" && session != "current" {
		return session, nil
	}
	current, err := env.SessionForPath(".")
	if err == nil {
		return immutableSessionRef(current.ID), nil
	}
	return "", fmt.Errorf("%s needs --session <id|name|ticket> outside an Xwing environment", command)
}

func rejectEnvPositionals(command string, rest []string) error {
	if len(rest) == 0 {
		return nil
	}
	return fmt.Errorf("%s takes no positional arguments, got %q", command, rest[0])
}

func printSessions(sessions []env.Session, out string) error {
	if wantJSON(out) {
		return ndjson.Write(os.Stdout, sessions)
	}
	if len(sessions) == 0 {
		fmt.Println("no sessions")
		return nil
	}
	for _, session := range sessions {
		fmt.Printf("%s\t%s\t%d repositories\n", session.ID, session.Name, len(session.Repositories))
	}
	return nil
}

func printSession(session env.Session, out string) error {
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(session)
	}
	fmt.Printf("environment #%03d [%s] status=%s freshness=%s published=%s\n", session.Number, session.ID, session.Status, session.Freshness, session.Published)
	if session.Name != "" && session.Name != session.ID {
		fmt.Printf("  name: %s\n", session.Name)
	}
	if session.Agent {
		fmt.Println("  mode: agent")
	}
	if session.Profile != "" {
		fmt.Printf("  profile: %s\n", session.Profile)
	}
	if session.Bundle != nil {
		fmt.Printf("  bundle: repo=%s base=%s members=%d\n", session.Bundle.Repo, session.Bundle.Base, len(session.Bundle.Members))
	}
	fmt.Printf("  created: %s  updated: %s", session.CreatedAt, session.UpdatedAt)
	if session.LastEnteredAt != "" {
		fmt.Printf("  last entered: %s", session.LastEnteredAt)
	}
	fmt.Println()
	if session.Lifecycle != nil {
		fmt.Printf("  lifecycle: %s\n", lifecycleSummary(*session.Lifecycle))
		for _, blocker := range session.Lifecycle.Blockers {
			fmt.Printf("  lifecycle blocked: %s\n", blocker)
		}
	}
	for _, ticket := range session.Tickets {
		fmt.Printf("  ticket: %s\n", ticket.Value)
	}
	for _, pr := range session.PullRequests {
		fmt.Printf("  PR: %s\n", pr.Value)
	}
	for _, note := range session.Notes {
		fmt.Printf("  note [%s]: %s\n", note.CreatedAt, note.Value)
	}
	for _, repo := range session.Repositories {
		fmt.Printf("  %s\t%s\tahead=%d behind=%d\t%s\n", repo.Name, repo.Path, repo.Ahead, repo.Behind, repo.RefreshResult)
		if repo.RefreshReason != "" {
			fmt.Printf("    %s\n", repo.RefreshReason)
		}
		for _, dependency := range repo.Dependencies {
			fmt.Printf("    dependencies %s: %s (%s)\n", dependency.Path, dependency.Status, dependency.Identity)
			if dependency.Reason != "" {
				fmt.Printf("      %s\n", dependency.Reason)
			}
		}
	}
	for _, pending := range session.PendingRepositories {
		fmt.Printf("  pending %s: %s\n", pending.Name, pending.Error)
	}
	return nil
}
