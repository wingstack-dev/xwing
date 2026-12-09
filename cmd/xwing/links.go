package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"

	"github.com/wingstack-dev/xwing/internal/ndjson"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

type workspaceLink struct {
	Kind      string `json:"kind"`
	Reference string `json:"reference"`
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
	Resolved  bool   `json:"resolved"`
}

var (
	pullRequestReference  = regexp.MustCompile(`^([^/\s]+/[^/#\s]+)#([0-9]+)$`)
	repositoryPullRequest = regexp.MustCompile(`^([^/#\s]+)#([0-9]+)$`)
)

func cmdLinks(args []string) error {
	var output, ref string
	openLinks, copyLinks, yes, refresh, all := false, false, false, false, false
	rest, err := extractFlags(args, map[string]*string{"o": &output, "session": &ref}, map[string]*bool{"open": &openLinks, "copy": &copyLinks, "yes": &yes, "refresh": &refresh, "all": &all})
	if err != nil {
		return err
	}
	if len(rest) != 0 || openLinks && copyLinks || all && (!refresh || ref != "" || openLinks || copyLinks) {
		return fmt.Errorf("usage: xwing env links [--session environment] [--refresh [--all]] [--open|--copy] [--yes] [-o pretty|json|plain]")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if all {
		return refreshAllLinks(cfg, output)
	}
	var s env.Session
	if ref == "" || ref == "current" {
		s, err = env.SessionForPath(".")
	} else {
		s, err = env.FindSession(ref)
	}
	if err != nil {
		return err
	}
	if refresh {
		var errs []error
		s, errs = syncLinkTitles(cfg, s, linkSyncOptions{discover: true, refetch: true})
		printLinkWarnings(errs)
	}
	links := resolveWorkspaceLinks(s, cfg)
	urls := resolvedURLs(links)
	if openLinks {
		if len(urls) == 0 {
			return fmt.Errorf("environment #%03d has no resolvable links", s.Number)
		}
		if len(urls) > 1 && !yes {
			if !isTerminal(os.Stdin) {
				return fmt.Errorf("opening %d links requires --yes when stdin is not interactive", len(urls))
			}
			fmt.Fprintf(os.Stderr, "Open %d links? [y/N] ", len(urls))
			answer, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if strings.ToLower(strings.TrimSpace(answer)) != "y" && strings.ToLower(strings.TrimSpace(answer)) != "yes" {
				return nil
			}
		}
		command := exec.Command("open", urls...)
		if err := command.Run(); err != nil {
			return fmt.Errorf("open links: %w", err)
		}
		fmt.Fprintf(os.Stderr, "opened %d link(s)\n", len(urls))
		return nil
	}
	if copyLinks {
		if len(urls) == 0 {
			return fmt.Errorf("environment #%03d has no resolvable links", s.Number)
		}
		command := exec.Command("pbcopy")
		command.Stdin = strings.NewReader(strings.Join(urls, "\n"))
		if err := command.Run(); err != nil {
			return fmt.Errorf("copy links: %w", err)
		}
		fmt.Fprintf(os.Stderr, "copied %d link(s)\n", len(urls))
		return nil
	}
	if wantJSON(output) {
		return ndjson.Write(os.Stdout, links)
	}
	if output == "plain" {
		for _, item := range links {
			if item.Resolved {
				fmt.Println(item.URL)
			}
		}
		return nil
	}
	return printWorkspaceLinks(s, links)
}

func resolveWorkspaceLinks(s env.Session, cfg config.Config) []workspaceLink {
	var result []workspaceLink
	seen := map[string]bool{}
	add := func(kind, reference, title, resolved string) {
		key := kind + "\x00" + strings.ToLower(strings.TrimSpace(reference))
		if seen[key] || strings.TrimSpace(reference) == "" {
			return
		}
		seen[key] = true
		result = append(result, workspaceLink{Kind: kind, Reference: strings.TrimSpace(reference), Title: title, URL: resolved, Resolved: resolved != ""})
	}
	for _, ticket := range s.Tickets {
		add("ticket", ticket.Value, ticket.Title, resolveTicketLink(ticket.Value, cfg))
	}
	add("ticket", s.Ticket, "", resolveTicketLink(s.Ticket, cfg))
	for _, pr := range s.PullRequests {
		add("pull_request", pr.Value, pr.Title, resolvePullRequestLink(pr.Value, s, cfg))
	}
	return result
}

func explicitWebURL(value string) string {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") && parsed.Host != "" {
		return parsed.String()
	}
	return ""
}

func resolveTicketLink(value string, cfg config.Config) string {
	if direct := explicitWebURL(value); direct != "" {
		return direct
	}
	key := strings.TrimSpace(value)
	prefix, _, ok := strings.Cut(key, "-")
	if !ok {
		return ""
	}
	for configured, tracker := range cfg.Trackers {
		template := tracker.Link
		if strings.EqualFold(configured, prefix) {
			return strings.ReplaceAll(strings.ReplaceAll(template, "{key}", key), "{prefix}", prefix)
		}
	}
	return ""
}

func resolvePullRequestLink(value string, s env.Session, cfg config.Config) string {
	if direct := explicitWebURL(value); direct != "" {
		return direct
	}
	value = strings.TrimSpace(value)
	if match := pullRequestReference.FindStringSubmatch(value); match != nil {
		host := cfg.Links.DefaultHost
		if host == "" {
			host = "https://github.com"
		}
		return strings.TrimRight(host, "/") + "/" + strings.TrimSuffix(match[1], ".git") + "/pull/" + match[2]
	}
	if match := repositoryPullRequest.FindStringSubmatch(value); match != nil {
		for _, repo := range s.Repositories {
			if strings.EqualFold(repo.Name, match[1]) {
				if base := repositoryWebURL(repo.Source); base != "" {
					return base + "/pull/" + match[2]
				}
			}
		}
	}
	return ""
}

func repositoryWebURL(source string) string {
	command := gitenv.Command(source, "remote", "get-url", "origin")
	out, err := command.Output()
	if err != nil {
		return ""
	}
	remote := strings.TrimSpace(string(out))
	if strings.HasPrefix(remote, "git@") {
		hostPath := strings.TrimPrefix(remote, "git@")
		host, path, ok := strings.Cut(hostPath, ":")
		if !ok {
			return ""
		}
		return "https://" + host + "/" + strings.TrimSuffix(path, ".git")
	}
	parsed, err := url.Parse(remote)
	if err != nil || parsed.Host == "" {
		return ""
	}
	return "https://" + parsed.Host + "/" + strings.TrimSuffix(strings.TrimPrefix(parsed.Path, "/"), ".git")
}

func resolvedURLs(links []workspaceLink) []string {
	seen := map[string]bool{}
	var urls []string
	for _, item := range links {
		if item.Resolved && !seen[item.URL] {
			seen[item.URL] = true
			urls = append(urls, item.URL)
		}
	}
	sort.Strings(urls)
	return urls
}

func printWorkspaceLinks(s env.Session, links []workspaceLink) error {
	fmt.Printf("Environment #%03d", s.Number)
	if s.Name != "" && s.Name != s.ID {
		fmt.Printf(" - %s", s.Name)
	}
	fmt.Println()
	if len(links) == 0 {
		fmt.Println("  no tickets or pull requests")
		return nil
	}
	section := ""
	for _, item := range links {
		if item.Kind != section {
			section = item.Kind
			if section == "ticket" {
				fmt.Println("\nTickets")
			} else {
				fmt.Println("\nPull requests")
			}
		}
		if item.Resolved {
			fmt.Printf("  %-20s %s\n", item.Reference, item.URL)
		} else {
			fmt.Printf("  %-20s unresolved\n", item.Reference)
		}
		if item.Title != "" {
			fmt.Printf("  %-20s %s\n", "", item.Title)
		}
	}
	return nil
}

// refreshAllLinks refetches titles and discovers pull requests for every active
// environment, then reports how many links carry a title.
func refreshAllLinks(cfg config.Config, output string) error {
	sessions, err := env.ListSessions("")
	if err != nil {
		return err
	}
	env.AssignSessionNumbers(sessions)
	updated, errs := syncAllLinkTitles(cfg, sessions, linkSyncOptions{discover: true, refetch: true})
	printLinkWarnings(errs)
	summary := map[string]int{"environments": len(updated)}
	for _, s := range updated {
		for _, ticket := range s.Tickets {
			summary["tickets"]++
			if ticket.Title != "" {
				summary["ticket_titles"]++
			}
		}
		for _, pr := range s.PullRequests {
			summary["pull_requests"]++
			if pr.Title != "" {
				summary["pull_request_titles"]++
			}
		}
	}
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(summary)
	}
	fmt.Printf("refreshed %d environments: %d/%d tickets and %d/%d pull requests have titles\n",
		summary["environments"], summary["ticket_titles"], summary["tickets"], summary["pull_request_titles"], summary["pull_requests"])
	return nil
}
