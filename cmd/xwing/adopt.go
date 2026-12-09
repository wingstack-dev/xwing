package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

var githubPullURL = regexp.MustCompile(`^https://github\.com/([^/]+)/([^/]+)/pull/([0-9]+)/?$`)

type adoptOptions struct {
	pr, join, output, branchName, ticket, repo string
	takeover, copy, jump, install              bool
}

func cmdAdopt(args []string) error {
	if helpRequested(args) {
		fmt.Println("usage: xwing env adopt --ticket <key> | xwing env adopt --branch <branch> [--repo <name|path>] | xwing env adopt --pr <number|url> [--repo <name|path>] [--takeover|--copy|--jump] [--join environment] [--install] [-o pretty|json|plain]")
		return nil
	}
	var o adoptOptions
	rest, err := extractFlags(args, map[string]*string{"branch": &o.branchName, "pr": &o.pr, "ticket": &o.ticket, "join": &o.join, "repo": &o.repo, outputFlag: &o.output}, map[string]*bool{"takeover": &o.takeover, "copy": &o.copy, "jump": &o.jump, "install": &o.install})
	if err != nil {
		return err
	}
	if len(rest) != 0 || countTrue(o.branchName != "", o.pr != "", o.ticket != "") != 1 {
		return fmt.Errorf("usage: xwing env adopt --ticket <key> | xwing env adopt --branch <branch> [--repo <name|path>] | xwing env adopt --pr <number|url> [--repo <name|path>] [--takeover|--copy|--jump] [--join environment] [--install] [-o pretty|json|plain]")
	}
	if o.repo != "" && o.ticket != "" {
		return fmt.Errorf("--repo selects the repository for --branch or --pr; --ticket searches every configured repository")
	}
	if countTrue(o.takeover, o.copy, o.jump) > 1 {
		return fmt.Errorf("choose only one of --takeover, --copy, or --jump")
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if o.ticket != "" {
		return adoptTicket(cfg, o)
	}
	repo, branch, prURL, err := resolveAdoptTarget(cfg, o.repo, o.branchName, o.pr)
	if err != nil {
		return err
	}
	if prURL != "" {
		matches, err := sessionsForPullRequest(prURL)
		if err != nil {
			return err
		}
		if len(matches) > 0 && !o.copy && !o.takeover {
			if o.jump {
				return enterAdoptedSession(matches[0], o.output, o.install)
			}
			if !isTerminal(os.Stdin) {
				return fmt.Errorf("pull request is already attached to environment #%03d; use --jump or --copy", matches[0].Number)
			}
		}

		number, _ := strconv.Atoi(githubPullURL.FindStringSubmatch(prURL)[3])
		branch = "review/pr-" + strconv.Itoa(number)
		if checkout, _ := env.BranchCheckout(repo, branch); checkout == "" {
			if err := env.FetchPullRequest(repo, number, branch); err != nil {
				return err
			}
		}
	}
	sourceBranch := branch

	checkout, err := env.BranchCheckout(repo, branch)
	if err != nil {
		return err
	}
	if checkout == "" && o.jump {
		return fmt.Errorf("%q is not checked out in an Xwing environment", branch)
	}
	var existing env.Session
	if checkout != "" {
		existing, _ = env.SessionForPath(checkout)
		if !o.takeover && !o.copy && !o.jump {
			action, chooseErr := chooseAdoptCollision(branch, checkout, existing)
			if chooseErr != nil {
				return chooseErr
			}
			o.jump, o.takeover, o.copy = action == "jump", action == "takeover", action == "copy"
			if action == "cancel" {
				return nil
			}
		}
		if o.jump {
			if existing.ID == "" {
				return fmt.Errorf("%q is checked out at %s, which is not an Xwing environment", branch, checkout)
			}
			return enterAdoptedSession(existing, o.output, o.install)
		}
		if o.copy {
			copyBranch, err := env.NextCopyBranch(repo, branch)
			if err != nil {
				return err
			}
			branch = copyBranch
			// safety: an unqualified default branch would resolve against origin and refuse a diverged local tip.
			sourceBranch = "refs/heads/" + sourceBranch
		} else if o.takeover {
			if err := env.ValidateTaskBranch(repo, branch); err != nil {
				return err
			}
			if existing.ID != "" {
				if _, err := env.Remove(checkout, false, true); err != nil {
					return err
				}
			} else if err := env.ReleaseBranchCheckout(repo, branch); err != nil {
				return err
			}
		} else {
			return fmt.Errorf("%q is already checked out at %s; use --jump, --takeover, or --copy", branch, checkout)
		}
	}

	if err := env.ValidateTaskBranch(repo, branch); err != nil {
		return err
	}

	var session env.Session
	if o.join != "" {
		session, err = env.FindSession(o.join)
	} else {
		command := "xwing env " + strings.Join(append([]string{"adopt"}, args...), " ")
		session, err = env.CreateWorkspace(command, "", "", "")
	}
	if err != nil {
		return err
	}
	if prURL != "" {
		session, err = annotateSession(immutableSessionRef(session.ID), nil, []string{prURL}, nil, false)
		if err != nil {
			return err
		}
	}
	_, repoCfg, configured, setupErr := resolveRepositorySetup(cfg, repo)
	if setupErr != nil {
		return setupErr
	}
	var result env.Result
	if configured {
		session, result, err = env.AddRepositoryWithDependencies(immutableSessionRef(session.ID), repo, branch, sourceBranch, dependencySpecs(repoCfg), o.install)
	} else {
		session, result, err = env.AddRepository(immutableSessionRef(session.ID), repo, branch, sourceBranch)
	}
	if err != nil {
		if o.repo == "" && prURL == "" {
			return fmt.Errorf("%w (repository %s comes from the current directory; pass --repo to choose another)", err, filepath.Base(repo))
		}
		return err
	}
	session, linkErrs := syncLinkTitles(cfg, session, linkSyncOptions{discover: true})
	printLinkWarnings(linkErrs)
	session, _ = env.MarkEntered(immutableSessionRef(session.ID))
	recordWorkspaceEvent(session, "environment.adopted", filepath.Base(repo), map[string]string{"branch": branch, "pull_request": prURL})
	if o.join == "" {
		cleanupArchivedAfterCreate()
	}
	return printWorkspaceResult(session, o.output, nil, result.DependencyWarnings)
}

// resolveAdoptTarget picks the repository from --repo, a pull-request URL, or
// the current directory, in that order.
func resolveAdoptTarget(cfg config.Config, repoFlag, branchName, pr string) (repo, branch, prURL string, err error) {
	if repoFlag != "" {
		if repo, _, _, err = resolveRepositorySetup(cfg, repoFlag); err != nil {
			return "", "", "", fmt.Errorf("--repo %s: %w", repoFlag, err)
		}
	}
	if pr == "" {
		if repo == "" {
			if repo, err = currentRepo(); err != nil || repo == "" {
				return "", "", "", fmt.Errorf("a branch name requires --repo or running inside its repository")
			}
		}
		return repo, branchName, "", nil
	}
	if match := githubPullURL.FindStringSubmatch(pr); match != nil {
		urlRepo, err := configuredGitHubRepository(cfg, match[1]+"/"+match[2])
		if err != nil {
			return "", "", "", err
		}
		if repo != "" && !sameCleanPath(repo, urlRepo) {
			return "", "", "", fmt.Errorf("--repo %s does not match pull request repository %s", repoFlag, match[1]+"/"+match[2])
		}
		return urlRepo, "", strings.TrimSuffix(pr, "/"), nil
	}
	number, parseErr := strconv.Atoi(pr)
	if parseErr != nil || number <= 0 {
		return "", "", "", fmt.Errorf("--pr must be a positive number or a full GitHub pull-request URL")
	}
	if repo == "" {
		if repo, err = currentRepo(); err != nil || repo == "" {
			return "", "", "", fmt.Errorf("a pull-request number requires --repo or running inside its repository")
		}
	}
	remote, remoteErr := env.RemoteURL(repo)
	if remoteErr != nil {
		return "", "", "", remoteErr
	}
	slug := githubSlug(remote)
	if slug == "" {
		return "", "", "", fmt.Errorf("origin is not a GitHub repository")
	}
	return repo, "", "https://github.com/" + slug + "/pull/" + strconv.Itoa(number), nil
}

func configuredGitHubRepository(cfg config.Config, slug string) (string, error) {
	for name := range cfg.Repositories {
		path, _, err := cfg.ResolveRepository(name)
		if err != nil {
			continue
		}
		remote, err := env.RemoteURL(path)
		if err == nil && strings.EqualFold(githubSlug(remote), slug) {
			return path, nil
		}
	}
	return "", fmt.Errorf("GitHub repository %s is not configured in %s", slug, config.Path())
}

func githubSlug(remote string) string {
	remote = strings.TrimSuffix(strings.TrimSpace(remote), ".git")
	for _, prefix := range []string{"https://github.com/", "http://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if strings.HasPrefix(remote, prefix) {
			return strings.TrimPrefix(remote, prefix)
		}
	}
	return ""
}

func sessionsForPullRequest(url string) ([]env.Session, error) {
	sessions, err := env.ListSessions("")
	if err != nil {
		return nil, err
	}
	var matches []env.Session
	for _, session := range sessions {
		for _, pr := range session.PullRequests {
			if strings.EqualFold(strings.TrimSuffix(pr.Value, "/"), url) {
				matches = append(matches, session)
				break
			}
		}
	}
	return matches, nil
}

func chooseAdoptCollision(branch, checkout string, existing env.Session) (string, error) {
	if !isTerminal(os.Stdin) {
		return "", fmt.Errorf("%q is already checked out at %s; use --jump, --takeover, or --copy", branch, checkout)
	}
	fmt.Fprintf(os.Stderr, "%q is already checked out at %s\n", branch, checkout)
	if existing.ID != "" {
		fmt.Fprintf(os.Stderr, "  1. Jump to environment #%03d\n", existing.Number)
	} else {
		fmt.Fprintln(os.Stderr, "  1. Jump (unavailable: not an Xwing environment)")
	}
	fmt.Fprintln(os.Stderr, "  2. Take over branch\n  3. Check out under a -cp name\n  4. Do nothing")
	fmt.Fprint(os.Stderr, "> ")
	answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
	switch strings.TrimSpace(answer) {
	case "1":
		if existing.ID == "" {
			return "", fmt.Errorf("cannot jump: checkout is not in an Xwing environment")
		}
		return "jump", nil
	case "2":
		return "takeover", nil
	case "3":
		return "copy", nil
	case "4", "":
		return "cancel", nil
	default:
		return "", fmt.Errorf("choose 1, 2, 3, or 4")
	}
}

func enterAdoptedSession(session env.Session, output string, install bool) error {
	var warnings []string
	if install {
		refreshed, err := env.RefreshSession(immutableSessionRef(session.ID), configuredDependencies())
		if err != nil && !env.IsDependencyRefreshError(err) {
			return err
		}
		session = refreshed
		warnings = sessionDependencyWarnings(session, true)
	}
	session, _ = env.MarkEntered(immutableSessionRef(session.ID))
	if output == "json" {
		payload := map[string]any{"environment": session, "root": env.SessionPath(session.ID), "action": "jump"}
		if len(warnings) > 0 {
			payload["dependency_warnings"] = warnings
		}
		return json.NewEncoder(os.Stdout).Encode(payload)
	}
	printDependencyWarnings(warnings)
	fmt.Println(env.SessionPath(session.ID))
	return nil
}

func countTrue(values ...bool) int {
	n := 0
	for _, value := range values {
		if value {
			n++
		}
	}
	return n
}
