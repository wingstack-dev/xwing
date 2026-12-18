package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/landing"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

const publishHelp = `Push environment branches, then deliver each repository by its policy.

Usage:
  xwing env publish [--session <environment>] [--repo <name>] [--profile <profile>]
                    [--title <title>] [--body-file <path>] [--dry-run] [-o pretty|json|plain]

Without --session, use the current environment. Publish all attached repositories
unless --repo selects one. Read landing policy from each source branch's committed
.xwing-env.yaml; landing.delivery overrides the configured owner default.
Fast-forward delivery uses env land, including its verification and push policy.
Pull-request delivery creates or updates an open PR through gh against landing.branch.

--body-file supplies Markdown for each selected PR. Otherwise keep the existing
PR body, or read landing.template (default .github/PULL_REQUEST_TEMPLATE.md) from
the committed source. Required sections must be ATX Markdown headings with content.
An empty template section refuses publishing; fill a body file and retry.
--title overrides PR titles; new PRs otherwise use the latest commit subject.
Use --repo for repository-specific bodies or titles. Plain gh pr create remains available.

All repositories are preflighted before any push. Every selected branch is pushed
to origin before delivery begins. Completed pushes and deliveries survive a later
failure; fix it and retry. Dirty worktrees and branch mismatches refuse publishing.
--dry-run checks policy and PR bodies without pushing, verification or delivery.
JSON emits one publish result per repository, plus env land's verification/results.
`

type publishedPR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

type publishPlan struct {
	repo                        env.RepositoryState
	policy                      projectenv.LandingPolicy
	delivery, head, title, body string
	pr                          publishedPR
}

type publishResult struct {
	Kind       string `json:"kind"`
	Repository string `json:"repository"`
	Delivery   string `json:"delivery"`
	Commit     string `json:"commit"`
	Pushed     bool   `json:"pushed"`
	Delivered  bool   `json:"delivered"`
	DryRun     bool   `json:"dry_run"`
	URL        string `json:"url,omitempty"`
}

func cmdPublish(args []string) error {
	var ref, repoName, profile, title, bodyFile, output string
	var help, dryRun bool
	rest, err := extractFlags(args, map[string]*string{"session": &ref, "repo": &repoName, "profile": &profile, "title": &title, "body-file": &bodyFile, "o": &output}, map[string]*bool{"help": &help, "h": &help, "dry-run": &dryRun})
	if err != nil {
		return err
	}
	if help {
		if wantJSON(output) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": publishHelp})
		}
		fmt.Print(publishHelp)
		return nil
	}
	if len(rest) != 0 {
		return fmt.Errorf("publish takes named flags")
	}
	if output == "" {
		output = "pretty"
		if wantJSON("") {
			output = "json"
		}
	}
	session, err := resolveObservedSession(env.FindSession, ref)
	if err != nil {
		return err
	}
	if session.Status == "archived" {
		return fmt.Errorf("restore the archived environment before publishing")
	}
	repos := session.Repositories
	if repoName != "" {
		repo, err := selectSessionRepo(session, repoName)
		if err != nil {
			return err
		}
		repos = []env.RepositoryState{repo}
	}
	if len(repos) == 0 || len(session.PendingRepositories) != 0 {
		return fmt.Errorf("publish needs attached repositories with no pending setup; use env repair")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	cfg.Landing, err = cfg.LandingDefaults()
	if err != nil {
		return err
	}
	var body []byte
	if bodyFile != "" {
		body, err = os.ReadFile(bodyFile)
		if err != nil {
			return fmt.Errorf("read PR body: %w", err)
		}
	}
	unlock, err := projectSessionLease(session)
	if err != nil {
		return err
	}
	defer unlock()
	plans := make([]publishPlan, 0, len(repos))
	for _, repo := range repos {
		plan, err := planPublish(repo, cfg, profile, title, bodyFile != "", string(body))
		if err != nil {
			return fmt.Errorf("%s: %w", repo.Name, err)
		}
		plans = append(plans, plan)
	}
	if !dryRun {
		for _, plan := range plans {
			if err := checkPublishHead(plan); err != nil {
				return fmt.Errorf("%s: %w", plan.repo.Name, err)
			}
			cmd := gitenv.CommandContext(projectCommandContext, plan.repo.Path, "push", "--no-follow-tags", "origin", plan.head+":refs/heads/"+plan.repo.Branch)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("%s: push branch: %w: %s", plan.repo.Name, err, strings.TrimSpace(string(out)))
			}
		}
	}
	for _, plan := range plans {
		result := publishResult{Kind: "publish", Repository: plan.repo.Name, Delivery: plan.delivery, Commit: plan.head, Pushed: !dryRun, DryRun: dryRun, URL: plan.pr.URL}
		var deliveryErr error
		if !dryRun {
			deliveryErr = checkPublishHead(plan)
			var linkErr error
			if deliveryErr == nil && plan.delivery == "fast-forward" {
				deliveryErr = cmdLand([]string{"--session", session.ID, "--repo", plan.repo.Name, "--profile", profile, "-o", output})
			} else if deliveryErr == nil {
				result.URL, deliveryErr = publishPR(plan)
				if deliveryErr == nil && strings.TrimSpace(result.URL) != "" {
					if _, err := env.SetLinkTitles(immutableSessionRef(session.ID), nil, map[string]string{result.URL: plan.title}); err != nil {
						linkErr = fmt.Errorf("record pull request on environment: %w", err)
					}
				}
			}
			result.Delivered = deliveryErr == nil
			_, recordErr := env.RecordEvent(session.ID, "publish", plan.repo.Name, map[string]string{"commit": plan.head, "delivery": plan.delivery, "delivered": strconv.FormatBool(result.Delivered), "url": result.URL})
			if deliveryErr == nil {
				deliveryErr = linkErr
			}
			if deliveryErr == nil {
				deliveryErr = recordErr
			}
		}
		if wantJSON(output) {
			if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
				return err
			}
		} else {
			fmt.Printf("%s delivery=%s pushed=%t delivered=%t dry_run=%t %s\n", result.Repository, result.Delivery, result.Pushed, result.Delivered, result.DryRun, result.URL)
		}
		if deliveryErr != nil {
			return fmt.Errorf("%s: %w", plan.repo.Name, deliveryErr)
		}
	}
	return nil
}

func planPublish(repo env.RepositoryState, cfg config.Config, profile, title string, suppliedBody bool, body string) (publishPlan, error) {
	plan := publishPlan{repo: repo, title: title, body: body}
	project, expected, err := landingProject(repo.Source, profile)
	if err != nil {
		return plan, err
	}
	plan.policy = *project.Manifest.Landing
	rule, err := repositoryWorkflow(cfg, repo.Source)
	if err != nil {
		return plan, err
	}
	plan.delivery = rule.Delivery
	if plan.delivery == "fast-forward" {
		if err := cfg.Landing.CheckFastForward(); err != nil {
			return plan, err
		}
	}
	head, err := gitOutput(repo.Path, "rev-parse", "HEAD")
	if err != nil {
		return plan, err
	}
	plan.head = head
	if err := checkPublishHead(plan); err != nil {
		return plan, err
	}
	if plan.delivery == "fast-forward" {
		_, err := landing.Run(projectCommandContext, landing.Request{Source: repo.Source, Candidate: repo.Path, Branch: plan.policy.Branch, CandidateBranch: repo.Branch, ExpectedTarget: expected, Push: plan.policy.Push, DryRun: true})
		return plan, err
	}
	out, err := publishGitHub(repo.Path, "pr", "list", "--head", repo.Branch, "--base", plan.policy.Branch, "--state", "open", "--json", "number,url,title,body")
	if err != nil {
		return plan, err
	}
	var prs []publishedPR
	if err := json.Unmarshal(out, &prs); err != nil {
		return plan, fmt.Errorf("read open PRs: %w", err)
	}
	if len(prs) > 1 {
		return plan, fmt.Errorf("multiple open PRs match branch %s", repo.Branch)
	}
	if len(prs) == 1 {
		plan.pr = prs[0]
	}
	if plan.title == "" {
		plan.title = plan.pr.Title
	}
	if plan.title == "" {
		plan.title, err = gitOutput(repo.Path, "log", "-1", "--format=%s")
		if err != nil {
			return plan, err
		}
	}
	if !suppliedBody {
		if plan.pr.Number != 0 {
			plan.body = plan.pr.Body
		} else {
			template := plan.policy.Template
			if template == "" {
				template = ".github/PULL_REQUEST_TEMPLATE.md"
			}
			exists, err := policyGit(repo.Source, "ls-tree", "--name-only", expected, "--", template)
			if err != nil {
				return plan, err
			}
			if len(strings.TrimSpace(string(exists))) > 0 {
				data, err := policyGit(repo.Source, "show", expected+":"+filepath.ToSlash(template))
				if err != nil {
					return plan, err
				}
				plan.body = string(data)
			} else if plan.policy.Template != "" {
				return plan, fmt.Errorf("landing.template %q is missing from source commit", template)
			}
		}
	}
	if err := validatePRSections(plan.body, plan.policy.RequiredSections); err != nil {
		return plan, fmt.Errorf("%w; fill --body-file using the repository PR template", err)
	}
	return plan, nil
}

func checkPublishHead(plan publishPlan) error {
	branch, err := gitOutput(plan.repo.Path, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return err
	}
	head, err := gitOutput(plan.repo.Path, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if branch != plan.repo.Branch || head != plan.head {
		return fmt.Errorf("branch or commit changed; retry publish")
	}
	status, err := gitOutput(plan.repo.Path, "status", "--porcelain=v1", "--untracked-files=all", "--ignore-submodules=none")
	if err != nil {
		return err
	}
	if status != "" {
		return fmt.Errorf("worktree has uncommitted or untracked changes; commit before publishing")
	}
	return nil
}

func publishGitHub(dir string, args ...string) ([]byte, error) {
	remote, err := gitOutput(dir, "remote", "get-url", "origin")
	if err != nil {
		return nil, err
	}
	if slug := githubSlug(remote); slug != "" {
		remote = slug
	}
	args = append(args, "--repo", remote)
	cmd := exec.CommandContext(projectCommandContext, "gh", args...)
	cmd.Dir, cmd.Env = dir, append(gitenv.Environ(), "GH_PROMPT_DISABLED=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("gh %s: %w: %s", strings.Join(args[:2], " "), err, strings.TrimSpace(string(out)))
	}
	return out, nil
}

func publishPR(plan publishPlan) (string, error) {
	file, err := os.CreateTemp("", "xwing-pr-body-*.md")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	if _, err := file.WriteString(plan.body); err != nil {
		file.Close()
		return "", err
	}
	if err := file.Close(); err != nil {
		return "", err
	}
	args := []string{"pr", "create", "--base", plan.policy.Branch, "--head", plan.repo.Branch}
	if plan.pr.Number != 0 {
		args = []string{"pr", "edit", strconv.Itoa(plan.pr.Number)}
	}
	args = append(args, "--title", plan.title, "--body-file", file.Name())
	out, err := publishGitHub(plan.repo.Path, args...)
	if err != nil {
		return "", err
	}
	if plan.pr.Number != 0 {
		return plan.pr.URL, nil
	}
	return strings.TrimSpace(string(out)), nil
}
