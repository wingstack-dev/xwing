package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/landing"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

const landingHelp = `Verify and fast-forward a repository from an Xwing environment.

Usage:
  xwing env land [--session <environment>] [--repo <name>] [--profile <profile>] [--dry-run] [--delivery fast-forward|pull-request] [-o pretty|json|plain]

Without --session, use the current environment. --repo selects an attached
repository; otherwise use the current repository or the only attached one.
Xwing uses the source branch's committed landing policy when present.
Otherwise, the global config or its sibling landing.yaml supplies verification
for the repository's default branch. Machine configuration can disable
fast-forward landing. Candidate policy changes cannot change the verification
used for their own landing.

Both worktrees must be Git-clean, and the candidate must contain the current
target. Verification runs in the candidate with the selected profile. Commits,
branches, cleanliness and the push destination are rechecked afterward. Git
hooks remain active. A failed push leaves the completed local merge intact;
fix the failure and retry. Xwing never resets, stashes, or force-pushes.

An explicit --delivery overrides committed landing.delivery and owner delivery.
A pull-request rule refuses fast-forward delivery unless explicitly overridden.

The policy can enable an ordinary push to origin. Landing leaves the
environment active. Xwing archives environments only after
maintenance.archive_after_days (default 14) without activity (see xwing env gc).

--dry-run performs read-only checks without verification, hooks or landing.
JSON verification streams output records followed by a landing result.
`

var errLandingManifestAbsent = errors.New("source branch has no " + projectenv.ManifestName)

type landingView struct {
	Kind string `json:"kind"`
	landing.Result
	Session string `json:"session"`
	DryRun  bool   `json:"dry_run"`
	// Ticket and TicketStatus name the environment's ticket after a merge and
	// what the ledger says about it, so the caller decides whether the work
	// is done; a landing never closes a ticket. TicketStatus is "unknown" when
	// the ledger could not be asked.
	Ticket         string   `json:"ticket,omitempty"`
	TicketStatus   string   `json:"ticket_status,omitempty"`
	BundledMembers []string `json:"bundled_members,omitempty"`
}

func policyGit(source string, args ...string) ([]byte, error) {
	cmd := gitenv.CommandContext(projectCommandContext, source, append([]string{"-c", "core.fsmonitor=false"}, args...)...)
	cmd.Env = append(cmd.Env, "GIT_OPTIONAL_LOCKS=0")
	cmd.WaitDelay = 10 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("read landing policy with git %s: %w", args[0], err)
	}
	return out, nil
}

func committedProject(source, profile string) (projectenv.Project, string, error) {
	head, err := policyGit(source, "rev-parse", "HEAD")
	if err != nil {
		return projectenv.Project{}, "", err
	}
	revision := strings.TrimSpace(string(head))
	object := revision + ":" + projectenv.ManifestName
	sizeText, err := policyGit(source, "cat-file", "-s", object)
	if err != nil {
		entries, listErr := policyGit(source, "ls-tree", "--name-only", revision, "--", projectenv.ManifestName, projectenv.LegacyManifestName)
		if listErr == nil && len(entries) == 0 {
			return projectenv.Project{}, revision, errLandingManifestAbsent
		}
		return projectenv.Project{}, "", fmt.Errorf("source branch must commit %s before landing: %w", projectenv.ManifestName, err)
	}
	size, err := strconv.ParseInt(strings.TrimSpace(string(sizeText)), 10, 64)
	if err != nil || size > 1024*1024 {
		return projectenv.Project{}, "", fmt.Errorf("landing manifest exceeds the 1 MiB limit or has an invalid size")
	}
	data, err := policyGit(source, "show", object)
	if err != nil {
		return projectenv.Project{}, "", err
	}
	project, err := projectenv.OpenSnapshot(source, profile, data)
	if err != nil {
		return projectenv.Project{}, "", err
	}
	return project, revision, nil
}

func landingProject(source, profile string) (projectenv.Project, string, error) {
	project, revision, err := committedProject(source, profile)
	if err != nil {
		return project, revision, err
	}
	if project.Manifest.Landing == nil {
		return project, revision, fmt.Errorf("landing is not configured on the source branch")
	}
	return project, revision, nil
}

func resolveLandingProject(repo env.RepositoryState, profile string, fallback *config.LandingFallback) (projectenv.Project, string, error) {
	if fallback == nil {
		return landingProject(repo.Source, profile)
	}
	project, revision, err := committedProject(repo.Source, profile)
	if errors.Is(err, errLandingManifestAbsent) {
		project, err = projectenv.OpenSnapshot(repo.Source, profile, []byte("{}"))
	}
	if err != nil || project.Manifest.Landing != nil {
		return project, revision, err
	}
	argv := slices.Clone(fallback.Verify)
	for i, arg := range argv {
		if arg == "{base}" {
			argv[i] = revision
		}
	}
	project.Manifest.Commands = map[string]projectenv.Command{
		"global-verify": {Argv: argv},
	}
	project.Manifest.Landing = &projectenv.LandingPolicy{
		Branch: repo.DefaultBranch(),
		Verify: "global-verify",
		Push:   fallback.Push,
	}
	return project, revision, nil
}

func cmdLand(args []string) error {
	options, child := applicationArgs(args)
	var ref, repoName, profile, output, delivery string
	var help, dryRun bool
	rest, err := extractFlags(options, map[string]*string{"session": &ref, "repo": &repoName, "profile": &profile, "o": &output, "delivery": &delivery}, map[string]*bool{"help": &help, "h": &help, "dry-run": &dryRun})
	if err != nil {
		return err
	}
	if len(rest) != 0 || len(child) != 0 {
		return fmt.Errorf("land takes named flags; verification arguments come from repository policy")
	}
	if help {
		if wantJSON(output) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": landingHelp})
		}
		_, err := fmt.Fprint(os.Stdout, landingHelp)
		return err
	}
	var session env.Session
	if ref == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return err
		}
		session, err = env.SessionForPath(cwd)
		if err != nil {
			return err
		}
	} else {
		session, err = env.FindSession(ref)
		if err != nil {
			return err
		}
	}
	repo, err := selectSessionRepo(session, repoName)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	rule, err := repositoryWorkflow(cfg, repo.Source)
	if err != nil {
		return err
	}
	warnTrackerMismatch(rule, session.Ticket)
	if delivery == "" {
		delivery = rule.Delivery
	}
	if delivery != "fast-forward" && delivery != "pull-request" {
		return fmt.Errorf("delivery must be fast-forward or pull-request")
	}
	fallback, err := cfg.LandingDefaults()
	if err != nil {
		return err
	}
	if err := fallback.CheckFastForward(); err != nil {
		return err
	}
	if delivery == "pull-request" {
		return fmt.Errorf("repository delivery is pull-request; open a pull request or explicitly select --delivery fast-forward")
	}
	project, expected, err := resolveLandingProject(repo, profile, fallback)
	if err != nil {
		return err
	}
	if _, err := projectenv.Open(repo.Path, "", ""); err != nil {
		return fmt.Errorf("candidate configuration: %w", err)
	}
	policy := *project.Manifest.Landing
	project.Path = repo.Path
	dir, argv, err := project.Command(policy.Verify, nil)
	if err != nil {
		return err
	}
	mode := output
	if mode == "" {
		mode = "pretty"
		if wantJSON(output) {
			mode = "json"
		}
	}
	request := landing.Request{Source: repo.Source, Candidate: repo.Path, Branch: policy.Branch, CandidateBranch: repo.Branch, ExpectedTarget: expected, Push: policy.Push, DryRun: dryRun}
	request.Verify = func(ctx context.Context) error {
		resolved, err := project.Resolve(projectenv.Environment(gitenv.Environ()))
		if err != nil {
			return err
		}
		if err := resolved.Check(); err != nil {
			return err
		}
		return executeProjectCommand(ctx, dir, resolved.Environ(), argv, mode, false)
	}
	view := landingView{Kind: "landing", Session: session.ID, DryRun: dryRun}
	var landedSession env.Session
	var unlockLease func()
	view.Result, landedSession, unlockLease, err = runLeasedLanding(session, request)
	if unlockLease != nil {
		defer unlockLease()
	}
	if !dryRun {
		if landedSession.ID == "" {
			landedSession = session
		}
		landDetails := map[string]string{
			"candidate_commit": view.CandidateCommit,
			"branch":           policy.Branch,
			"verified":         strconv.FormatBool(view.Verified),
			"merged":           strconv.FormatBool(view.Merged),
			"pushed":           strconv.FormatBool(view.Pushed),
		}
		isBundledRepo := landedSession.Bundle != nil && sameCleanPath(landedSession.Bundle.Source, repo.Source)
		if isBundledRepo {
			memberIDs := make([]string, 0, len(landedSession.Bundle.Members))
			for _, m := range landedSession.Bundle.Members {
				memberIDs = append(memberIDs, m.SessionID)
			}
			landDetails["bundle_member_count"] = strconv.Itoa(len(memberIDs))
			if len(memberIDs) > 0 {
				landDetails["bundle_member_session_ids"] = strings.Join(memberIDs, ",")
			}
		}
		_, recordErr := env.RecordEvent(session.ID, "land", repo.Name, landDetails)
		if err == nil {
			err = recordErr
		}
		if view.Merged && isBundledRepo {
			notified, bundleErr := env.RecordBundleLandedSnapshot(landedSession, *landedSession.Bundle, policy.Branch, view.CandidateCommit, view.Verified, view.Merged, view.Pushed)
			view.BundledMembers = notified
			if err == nil && bundleErr != nil {
				err = bundleErr
			}
		}
	}
	if !dryRun && view.Merged && session.Ticket != "" {
		view.Ticket = session.Ticket
		view.TicketStatus = env.TicketStatus(session.Ticket)
		if view.TicketStatus == "" {
			view.TicketStatus = "unknown"
		}
	}
	if wantJSON(output) {
		if writeErr := json.NewEncoder(os.Stdout).Encode(view); writeErr != nil && err == nil {
			err = writeErr
		}
	} else {
		fmt.Fprintf(os.Stdout, "%s: verified=%t merged=%t pushed=%t\n", repo.Name, view.Verified, view.Merged, view.Pushed)
		if dryRun {
			fmt.Fprintf(os.Stdout, "preview: verify %s, then fast-forward %s from %s to %s\n", policy.Verify, policy.Branch, view.Before, view.CandidateCommit)
		}
		if view.Ticket != "" {
			fmt.Fprintln(os.Stdout, ticketReminder(view.Ticket, view.TicketStatus))
		}
	}
	return err
}

func runLeasedLanding(session env.Session, request landing.Request) (landing.Result, env.Session, func(), error) {
	if request.DryRun {
		res, err := landing.Run(projectCommandContext, request)
		return res, session, nil, err
	}
	unlock, err := projectSessionLease(session)
	if err != nil {
		return landing.Result{}, env.Session{}, nil, err
	}
	fresh, err := env.FindSession("id:" + session.ID)
	if err != nil {
		unlock()
		return landing.Result{}, env.Session{}, nil, fmt.Errorf("environment is no longer active: %w", err)
	}
	if fresh.Status == "archived" {
		unlock()
		return landing.Result{}, env.Session{}, nil, fmt.Errorf("environment is archived")
	}
	found := false
	for _, repo := range fresh.Repositories {
		found = found || repo.Path == request.Candidate && repo.Source == request.Source && repo.Branch == request.CandidateBranch
	}
	if !found {
		unlock()
		return landing.Result{}, env.Session{}, nil, fmt.Errorf("repository membership changed before landing")
	}
	res, err := landing.Run(projectCommandContext, request)
	return res, fresh, unlock, err
}

// ticketReminder is the line a ticket-backed landing ends with. Landing merges
// code; whether the ticket is done is the caller's call, so the line reports
// what the ledger says and how to close it, and admits when it could not ask.
func ticketReminder(key, status string) string {
	switch {
	case status == "unknown":
		return fmt.Sprintf("ticket %s: status unknown (bitwing did not answer); close it when the work is done", key)
	case status == "done" || strings.HasPrefix(status, "cancel"):
		return fmt.Sprintf("ticket %s is already %s", key, status)
	default:
		return fmt.Sprintf("ticket %s is %s; landing merged the code, not the ticket. When the work is done: bitwing ticket status -i %s -s done --report-file <report>", key, status, key)
	}
}
