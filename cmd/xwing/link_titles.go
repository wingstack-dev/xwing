package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

const (
	linearAPI         = "https://api.linear.app/graphql"
	linearAPIKey      = "LINEAR_API_KEY"
	linkLookupTimeout = 15 * time.Second
	linkSyncWorkers   = 8
)

// ticketDetails reads a ticket's title and status. A configured show command
// wins; a Linear tracker without one queries Linear's API with LINEAR_API_KEY;
// any other key asks bitwing. An unknown key returns empty values and no error.
func ticketDetails(cfg config.Config, key string) (title, status string, err error) {
	prefix, _, err := config.TicketParts(key)
	if err != nil {
		return "", "", nil
	}
	for p, tracker := range cfg.Trackers {
		if !strings.EqualFold(p, prefix) {
			continue
		}
		if len(tracker.Show) > 0 {
			return trackerShow(tracker, key)
		}
		if strings.EqualFold(tracker.Kind, "linear") {
			apiKey := os.Getenv(linearAPIKey)
			if apiKey == "" {
				return "", "", nil
			}
			return linearTicket(linearAPI, apiKey, key)
		}
	}
	title, status, _ = env.BitwingTicket(key)
	return title, status, nil
}

func linearTicket(endpoint, apiKey, key string) (title, status string, err error) {
	body, err := json.Marshal(map[string]any{"query": `query($id: String!) { issue(id: $id) { title state { name } } }`, "variables": map[string]string{"id": key}})
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(projectCommandContext, linkLookupTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", apiKey)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return "", "", fmt.Errorf("linear %s: %w", key, err)
	}
	defer func() { _ = response.Body.Close() }()
	var result struct {
		Data struct {
			Issue *struct {
				Title string `json:"title"`
				State struct {
					Name string `json:"name"`
				} `json:"state"`
			} `json:"issue"`
		} `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.NewDecoder(response.Body).Decode(&result); err != nil {
		return "", "", fmt.Errorf("linear %s: HTTP %d: %w", key, response.StatusCode, err)
	}
	if len(result.Errors) > 0 {
		return "", "", fmt.Errorf("linear %s: %s", key, result.Errors[0].Message)
	}
	if response.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("linear %s: HTTP %d", key, response.StatusCode)
	}
	if result.Data.Issue == nil {
		return "", "", nil
	}
	return result.Data.Issue.Title, result.Data.Issue.State.Name, nil
}

// pullRequestTitle asks the GitHub CLI for a pull request's title; a missing
// gh or an unresolvable reference returns an empty title and no error.
func pullRequestTitle(s env.Session, cfg config.Config, value string) (string, error) {
	url := resolvePullRequestLink(value, s, cfg)
	if url == "" || !strings.Contains(url, "github.com/") {
		return "", nil
	}
	out, err := runGitHubCLI("pr", "view", url, "--json", "title")
	if err != nil || out == nil {
		return "", err
	}
	var result struct {
		Title string `json:"title"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return "", fmt.Errorf("gh pr view %s: %w", url, err)
	}
	return result.Title, nil
}

// discoverPullRequests finds GitHub pull requests opened from each attached
// repository's branch, keyed by URL.
func discoverPullRequests(s env.Session) (map[string]string, []error) {
	found := map[string]string{}
	var errs []error
	for _, repo := range s.Repositories {
		base := strings.TrimPrefix(repo.Base, "origin/")
		if repo.Branch == "" || strings.HasPrefix(repo.Branch, "xwing/") || repo.Branch == base {
			continue
		}
		remote, err := env.RemoteURL(repo.Source)
		slug := githubSlug(remote)
		if err != nil || slug == "" {
			continue
		}
		out, err := runGitHubCLI("pr", "list", "--repo", slug, "--head", repo.Branch, "--state", "all", "--limit", "5", "--json", "url,title")
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if out == nil {
			return found, errs
		}
		var prs []struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		}
		if err := json.Unmarshal(out, &prs); err != nil {
			errs = append(errs, fmt.Errorf("gh pr list %s: %w", slug, err))
			continue
		}
		for _, pr := range prs {
			found[pr.URL] = pr.Title
		}
	}
	return found, errs
}

var branchTicket = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]*)-([0-9]+)(?:[-_.]|$)`)

// branchTicketKeys reads ticket keys that lead the last segment of attached
// branch names, such as ENG-42 from eng-42-fix or feature/eng-42.
func branchTicketKeys(s env.Session) []string {
	var keys []string
	for _, repo := range s.Repositories {
		name := repo.Branch[strings.LastIndex(repo.Branch, "/")+1:]
		if match := branchTicket.FindStringSubmatch(name); match != nil {
			keys = append(keys, strings.ToUpper(match[1])+"-"+match[2])
		}
	}
	return keys
}

// configuredTracker reports whether key's prefix names a configured tracker,
// which is enough to link a ticket whose title could not be read.
func configuredTracker(cfg config.Config, key string) bool {
	prefix, _, err := config.TicketParts(key)
	if err != nil {
		return false
	}
	for p := range cfg.Trackers {
		if strings.EqualFold(p, prefix) {
			return true
		}
	}
	return false
}

// runGitHubCLI returns nil output and no error when gh is not installed.
func runGitHubCLI(args ...string) ([]byte, error) {
	binary, err := exec.LookPath("gh")
	if err != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(projectCommandContext, linkLookupTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.WaitDelay = time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gh %s %s: %w: %s", args[0], args[1], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

type linkSyncOptions struct {
	// discover looks for pull requests opened from attached branches.
	discover bool
	// refetch replaces titles that are already recorded.
	refetch bool
	// tickets and prs limit lookups to these references; nil means every link.
	tickets, prs []string
}

// syncLinkTitles records ticket and pull-request titles for s. Lookups are
// best effort: failures are returned for reporting and never block the caller.
func syncLinkTitles(cfg config.Config, s env.Session, o linkSyncOptions) (env.Session, []error) {
	wanted := func(limit []string, value string) bool {
		if limit == nil {
			return true
		}
		for _, item := range limit {
			if strings.EqualFold(strings.TrimSpace(item), value) {
				return true
			}
		}
		return false
	}
	var errs []error
	tickets, prs := map[string]string{}, map[string]string{}
	for _, ticket := range s.Tickets {
		if (ticket.Title == "" || o.refetch) && wanted(o.tickets, ticket.Value) {
			title, _, err := ticketDetails(cfg, ticket.Value)
			if err != nil {
				errs = append(errs, err)
			}
			if title != "" {
				tickets[ticket.Value] = title
			}
		}
	}
	if s.Ticket != "" && len(s.Tickets) == 0 && wanted(o.tickets, s.Ticket) {
		title, _, err := ticketDetails(cfg, s.Ticket)
		if err != nil {
			errs = append(errs, err)
		}
		if title != "" {
			tickets[s.Ticket] = title
		}
	}
	known := map[string]bool{}
	for _, pr := range s.PullRequests {
		if url := resolvePullRequestLink(pr.Value, s, cfg); url != "" {
			known[strings.ToLower(url)] = true
		}
		if (pr.Title == "" || o.refetch) && wanted(o.prs, pr.Value) {
			title, err := pullRequestTitle(s, cfg, pr.Value)
			if err != nil {
				errs = append(errs, err)
			}
			if title != "" {
				prs[pr.Value] = title
			}
		}
	}
	if o.discover {
		linked := map[string]bool{strings.ToUpper(s.Ticket): true}
		for _, ticket := range s.Tickets {
			linked[strings.ToUpper(ticket.Value)] = true
		}
		for _, key := range branchTicketKeys(s) {
			if linked[key] {
				continue
			}
			linked[key] = true
			title, _, err := ticketDetails(cfg, key)
			if err != nil {
				errs = append(errs, err)
			}
			if title != "" || configuredTracker(cfg, key) {
				tickets[key] = title
			}
		}
		discovered, discoverErrs := discoverPullRequests(s)
		errs = append(errs, discoverErrs...)
		for url, title := range discovered {
			if !known[strings.ToLower(url)] {
				prs[url] = title
			}
		}
	}
	if len(tickets) == 0 && len(prs) == 0 {
		return s, errs
	}
	updated, err := env.SetLinkTitles(immutableSessionRef(s.ID), tickets, prs)
	if err != nil {
		return s, append(errs, err)
	}
	return updated, errs
}

var bareNumber = regexp.MustCompile(`^#?([0-9]+)$`)

// qualifyPullRequestNumbers turns a bare pull-request number into a URL for
// repo when it is set, or for the environment's only GitHub repository,
// because a bare number resolves to nothing once it is stored.
func qualifyPullRequestNumbers(s env.Session, repo string, prs []string) ([]string, error) {
	result := make([]string, len(prs))
	for i, pr := range prs {
		match := bareNumber.FindStringSubmatch(strings.TrimSpace(pr))
		if match == nil {
			result[i] = pr
			continue
		}
		slugs := map[string]bool{}
		if repo != "" {
			if remote, err := env.RemoteURL(repo); err == nil && githubSlug(remote) != "" {
				slugs[githubSlug(remote)] = true
			}
		}
		if len(slugs) == 0 {
			for _, repo := range s.Repositories {
				if remote, err := env.RemoteURL(repo.Source); err == nil && githubSlug(remote) != "" {
					slugs[githubSlug(remote)] = true
				}
			}
		}
		if len(slugs) != 1 {
			return nil, fmt.Errorf("pull request %s needs a repository: run inside it, or pass owner/repository#%s or a URL", pr, match[1])
		}
		for slug := range slugs {
			result[i] = "https://github.com/" + slug + "/pull/" + match[1]
		}
	}
	return result, nil
}

// annotateSession appends metadata and, unless offline, records titles for
// the tickets and pull requests it names. Bare pull-request numbers resolve
// against the repository containing the working directory first.
func annotateSession(ref string, tickets, prs, notes []string, offline bool) (env.Session, error) {
	var repo string
	if len(prs) > 0 {
		repo, _ = currentRepo()
	}
	s, warnings, err := annotateSessionIn(ref, repo, tickets, prs, notes, offline)
	printLinkWarnings(warnings)
	return s, err
}

// annotateSessionIn is annotateSession with an explicit repository for bare
// pull-request numbers, returning title lookup failures instead of printing them.
func annotateSessionIn(ref, repo string, tickets, prs, notes []string, offline bool) (env.Session, []error, error) {
	if len(prs) > 0 {
		target, err := env.FindSession(ref)
		if err != nil {
			return env.Session{}, nil, err
		}
		if prs, err = qualifyPullRequestNumbers(target, repo, prs); err != nil {
			return env.Session{}, nil, err
		}
	}
	s, err := env.Annotate(ref, tickets, prs, notes)
	if err != nil || offline || len(tickets)+len(prs) == 0 {
		return s, nil, err
	}
	updated, warnings := namedLinkTitles(s, tickets, prs)
	return updated, warnings, nil
}

func syncNamedLinkTitles(s env.Session, tickets, prs []string) env.Session {
	updated, warnings := namedLinkTitles(s, tickets, prs)
	printLinkWarnings(warnings)
	return updated
}

func namedLinkTitles(s env.Session, tickets, prs []string) (env.Session, []error) {
	cfg, err := config.Load()
	if err != nil {
		return s, nil
	}
	return syncLinkTitles(cfg, s, linkSyncOptions{tickets: append([]string{}, tickets...), prs: append([]string{}, prs...)})
}

func printLinkWarnings(errs []error) {
	for _, err := range errs {
		fmt.Fprintln(os.Stderr, "link title warning:", err)
	}
}

// syncAllLinkTitles runs syncLinkTitles over sessions concurrently because
// each lookup waits on a tracker or GitHub.
func syncAllLinkTitles(cfg config.Config, sessions []env.Session, o linkSyncOptions) ([]env.Session, []error) {
	results := make([]env.Session, len(sessions))
	failures := make([][]error, len(sessions))
	var wg sync.WaitGroup
	slots := make(chan struct{}, linkSyncWorkers)
	for i, s := range sessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			results[i], failures[i] = syncLinkTitles(cfg, s, o)
		}()
	}
	wg.Wait()
	var errs []error
	for i, failure := range failures {
		for _, err := range failure {
			errs = append(errs, fmt.Errorf("#%03d: %w", sessions[i].Number, err))
		}
	}
	return results, errs
}
