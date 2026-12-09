package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

func ticketTracker(cfg *config.Config, key string) (config.Tracker, error) {
	prefix, _, err := config.TicketParts(key)
	if err != nil {
		return config.Tracker{}, err
	}
	for p, t := range cfg.Trackers {
		if strings.EqualFold(p, prefix) {
			return t, nil
		}
	}
	if !isTerminal(os.Stdin) {
		return config.Tracker{}, fmt.Errorf("unknown tracker %s; add trackers.%s with kind and link to %s", prefix, prefix, config.Path())
	}
	fmt.Fprintf(os.Stderr, "Unknown tracker %s. Enter its configuration as one JSON object (kind, link, optional show argv):\n> ", prefix)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return config.Tracker{}, err
	}
	var tracker config.Tracker
	if err = json.Unmarshal([]byte(line), &tracker); err != nil {
		return tracker, err
	}
	if cfg.Trackers == nil {
		cfg.Trackers = map[string]config.Tracker{}
	}
	cfg.Trackers[prefix] = tracker
	if err = cfg.ValidateWorkflow(); err != nil {
		return tracker, err
	}
	return tracker, config.Save(*cfg)
}

func trackerShow(tracker config.Tracker, key string) (title, status string, err error) {
	prefix, number, _ := config.TicketParts(key)
	replace := strings.NewReplacer("{key}", key, "{prefix}", prefix, "{number}", number)
	argv := make([]string, len(tracker.Show))
	for i, a := range tracker.Show {
		argv[i] = replace.Replace(a)
	}
	ctx, cancel := context.WithTimeout(projectCommandContext, linkLookupTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.WaitDelay = time.Second
	data, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("tracker show %s: %w", key, err)
	}
	var result struct {
		Title  *string `json:"title"`
		Status *string `json:"status"`
	}
	if err = json.Unmarshal(data, &result); err != nil {
		return "", "", fmt.Errorf("tracker show must return a JSON object with title and status: %w", err)
	}
	if result.Title == nil || result.Status == nil {
		return "", "", fmt.Errorf("tracker show must return a JSON object with title and status fields")
	}
	return *result.Title, *result.Status, nil
}

func repositoryWorkflow(cfg config.Config, repo string) (config.Owner, error) {
	rule := config.Owner{Branch: "{ticket}-{slug}", Delivery: "fast-forward"}
	remote, _ := env.RemoteURL(repo)
	slug := githubSlug(remote)
	if slug == "" {
		remote = strings.TrimSuffix(remote, ".git")
		if i := strings.LastIndex(remote, ":"); i >= 0 {
			remote = remote[i+1:]
		}
		parts := strings.Split(strings.Trim(remote, "/"), "/")
		if len(parts) >= 2 {
			slug = strings.Join(parts[len(parts)-2:], "/")
		}
	}
	owner, _, _ := strings.Cut(slug, "/")
	for name, o := range cfg.Owners {
		if strings.EqualFold(name, owner) {
			if o.Branch != "" {
				rule.Branch = o.Branch
			}
			if o.Delivery != "" {
				rule.Delivery = o.Delivery
			}
			rule.Tracker = o.Tracker
		}
	}
	exists, err := policyGit(repo, "ls-tree", "--name-only", "HEAD", ".xwing-env.yaml")
	if err != nil {
		return rule, err
	}
	if strings.TrimSpace(string(exists)) != "" {
		project, _, err := committedProject(repo, "")
		if err != nil {
			return rule, err
		}
		if p := project.Manifest.Landing; p != nil {
			if p.BranchPattern != "" {
				rule.Branch = p.BranchPattern
			}
			if p.Delivery != "" {
				rule.Delivery = p.Delivery
			}
			if p.Tracker != "" {
				rule.Tracker = p.Tracker
			}
		}
	}
	return rule, nil
}

var slugSeparators = regexp.MustCompile(`[^a-z0-9]+`)

func ticketBranch(pattern, key, slug string) (string, error) {
	if err := config.ValidateBranchPattern(pattern); err != nil {
		return "", err
	}
	prefix, number, err := config.TicketParts(key)
	if err != nil {
		return "", err
	}
	slug = strings.Trim(slugSeparators.ReplaceAllString(strings.ToLower(slug), "-"), "-")
	name := strings.NewReplacer("{prefix}", strings.ToLower(prefix), "{number}", number, "{ticket}", strings.ToLower(key), "{slug}", slug).Replace(pattern)
	name = strings.TrimSuffix(name, "-")
	if strings.ContainsAny(name, "{}") {
		return "", fmt.Errorf("unknown branch pattern placeholder in %q", pattern)
	}
	return name, nil
}

func ownerTicketBranch(cfg config.Config, repo, key, slug string) (string, error) {
	tracker, err := ticketTracker(&cfg, key)
	if err != nil {
		return "", err
	}
	rule, err := repositoryWorkflow(cfg, repo)
	if err != nil {
		return "", err
	}
	warnTrackerMismatch(rule, key)
	if slug == "" && len(tracker.Show) > 0 {
		slug, _, err = trackerShow(tracker, key)
		if err != nil {
			return "", err
		}
	}
	return ticketBranch(rule.Branch, key, slug)
}

func warnTrackerMismatch(rule config.Owner, key string) {
	prefix, _, err := config.TicketParts(key)
	if err == nil && rule.Tracker != "" && !strings.EqualFold(rule.Tracker, prefix) {
		fmt.Fprintf(os.Stderr, "warning: repository expects tracker %s; proceeding with %s\n", rule.Tracker, prefix)
	}
}
