package main

import (
	"fmt"
	"sort"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func adoptTicket(cfg config.Config, o adoptOptions) error {
	if o.copy || o.takeover || o.jump {
		return fmt.Errorf("ticket adoption accepts --join; use branch adoption for --copy, --takeover, or --jump")
	}
	o.ticket = strings.ToUpper(o.ticket)
	if _, err := ticketTracker(&cfg, o.ticket); err != nil {
		return err
	}
	type target struct {
		repo, branch string
		configured   bool
		setup        config.Repository
	}
	var targets []target
	names := make([]string, 0, len(cfg.Repositories))
	for name := range cfg.Repositories {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		repo, setup, configured, err := resolveRepositorySetup(cfg, name)
		if err != nil {
			return err
		}
		rule, err := repositoryWorkflow(cfg, repo)
		if err != nil {
			return err
		}
		warnTrackerMismatch(rule, o.ticket)
		withoutSlug, err := ticketBranch(rule.Branch, o.ticket, "")
		if err != nil {
			return err
		}
		prefix, number, _ := config.TicketParts(o.ticket)
		pattern := strings.NewReplacer("{prefix}", strings.ToLower(prefix), "{number}", number, "{ticket}", strings.ToLower(o.ticket)).Replace(rule.Branch)
		before, after, hasSlug := strings.Cut(strings.TrimSuffix(pattern, "-"), "{slug}")
		cmd := gitenv.CommandContext(projectCommandContext, repo, "ls-remote", "--heads", "origin")
		data, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("search remote branches for %s: %w", name, err)
		}
		var matches []string
		for _, line := range strings.Split(string(data), "\n") {
			fields := strings.Fields(line)
			if len(fields) != 2 {
				continue
			}
			branch := strings.TrimPrefix(fields[1], "refs/heads/")
			if branch == withoutSlug || (hasSlug && strings.HasPrefix(branch, before) && strings.HasSuffix(branch, after) && len(branch) >= len(before)+len(after)) {
				matches = append(matches, branch)
			}
		}
		if len(matches) > 1 {
			return fmt.Errorf("ticket %s matches multiple branches in %s: %s; adopt --branch explicitly", o.ticket, name, strings.Join(matches, ", "))
		}
		if len(matches) == 1 {
			targets = append(targets, target{repo, matches[0], configured, setup})
		}
	}
	var session env.Session
	var err error
	if o.join != "" {
		session, err = env.FindSession(o.join)
	} else {
		sessions, listErr := env.ListSessions("")
		if listErr != nil {
			return listErr
		}
		for _, s := range sessions {
			if sessionHasTicket(s, o.ticket) {
				if session.ID != "" {
					return fmt.Errorf("ticket has multiple environments; select --join")
				}
				session = s
			}
		}
		if session.ID == "" {
			session, err = env.CreateWorkspace("xwing env adopt --ticket "+o.ticket, "", "", "")
		}
	}
	if err != nil {
		return err
	}
	for _, target := range targets {
		for _, member := range session.Repositories {
			if sameCleanPath(member.Source, target.repo) && member.Branch != target.branch {
				return fmt.Errorf("repository %s is already attached on branch %s; requested %s; select another environment or resolve the member branch explicitly", target.repo, member.Branch, target.branch)
			}
		}
	}
	session, err = annotateSession(immutableSessionRef(session.ID), []string{o.ticket}, nil, nil, false)
	if err != nil {
		return err
	}
	var warnings []string
	for _, t := range targets {
		present := false
		for _, r := range session.Repositories {
			if sameCleanPath(r.Source, t.repo) {
				present = true
				break
			}
		}
		if present && !o.install {
			continue
		}
		if !present {
			checkout, err := env.BranchCheckout(t.repo, t.branch)
			if err != nil {
				return err
			}
			if checkout != "" {
				return fmt.Errorf("%s is checked out at %s; use branch adoption to resolve the collision", t.branch, checkout)
			}
			cmd := gitenv.CommandContext(projectCommandContext, t.repo, "fetch", "origin", "refs/heads/"+t.branch+":refs/remotes/origin/"+t.branch)
			if data, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("fetch %s: %w: %s", t.branch, err, data)
			}
		}
		var result env.Result
		session, result, err = addRepositoryWithCopy(immutableSessionRef(session.ID), t.repo, t.branch, "origin/"+t.branch, cfg, t.setup, t.configured, o.install)
		if err != nil {
			return err
		}
		warnings = append(warnings, result.DependencyWarnings...)
	}
	session, _ = env.MarkEntered(immutableSessionRef(session.ID))
	recordWorkspaceEvent(session, "environment.adopted", "", map[string]string{"ticket": o.ticket})
	return printWorkspaceResult(session, o.output, nil, warnings)
}

func sessionHasTicket(s env.Session, key string) bool {
	if strings.EqualFold(s.Ticket, key) {
		return true
	}
	for _, t := range s.Tickets {
		if strings.EqualFold(t.Value, key) {
			return true
		}
	}
	return false
}
