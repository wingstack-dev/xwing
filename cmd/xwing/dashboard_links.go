package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

// dashboardTask performs one dashboard action. Warnings describe partial
// failures of an action that still completed.
type dashboardTask func(context.Context) (output string, warnings []string, err error)

// dashboardLinkTask returns the in-process task for a link action, or nil for
// actions that run through the CLI. Link actions run in process because
// env set resolves its environment from the working directory, which for the
// dashboard is wherever the server was started.
func dashboardLinkTask(values url.Values) (dashboardTask, error) {
	action := values.Get("action")
	if action != "add-links" && action != "refresh-links" {
		return nil, nil
	}
	if err := dashboardCheckValues(values); err != nil {
		return nil, err
	}
	id := strings.TrimPrefix(strings.TrimSpace(values.Get("session")), "id:")
	if id == "" {
		return nil, fmt.Errorf("%s requires session", action)
	}
	ref := immutableSessionRef(id)
	if action == "refresh-links" {
		return func(context.Context) (string, []string, error) {
			cfg, err := config.Load()
			if err != nil {
				return "", nil, err
			}
			s, err := env.FindSession(ref)
			if err != nil {
				return "", nil, err
			}
			s, errs := syncLinkTitles(cfg, s, linkSyncOptions{discover: true, refetch: true})
			return dashboardLinkSummary(s), dashboardLinkWarnings(errs), nil
		}, nil
	}
	field := func(key string) []string {
		if value := strings.TrimSpace(values.Get(key)); value != "" {
			return []string{value}
		}
		return nil
	}
	o := setOptions{tickets: field("ticket"), prs: field("pr"), notes: field("note")}
	return func(context.Context) (string, []string, error) {
		if len(o.tickets)+len(o.prs)+len(o.notes) == 0 {
			return "", nil, fmt.Errorf("enter a ticket, pull request, or note to add")
		}
		s, errs, err := annotateSessionIn(ref, "", o.tickets, o.prs, o.notes, false)
		if err != nil {
			return "", nil, err
		}
		recordWorkspaceEvent(s, "metadata.appended", "", annotationEventDetails(o))
		var lines []string
		for _, ticket := range o.tickets {
			lines = append(lines, "Added ticket "+ticket+".")
		}
		for _, pr := range o.prs {
			lines = append(lines, "Added pull request "+pr+".")
		}
		if len(o.notes) > 0 {
			lines = append(lines, "Added a note.")
		}
		lines = append(lines, dashboardLinkSummary(s))
		return strings.Join(lines, "\n"), dashboardLinkWarnings(errs), nil
	}, nil
}

func dashboardLinkSummary(s env.Session) string {
	titled := func(items []env.Annotation) int {
		n := 0
		for _, item := range items {
			if item.Title != "" {
				n++
			}
		}
		return n
	}
	return fmt.Sprintf("%d of %d tickets and %d of %d pull requests have titles.", titled(s.Tickets), len(s.Tickets), titled(s.PullRequests), len(s.PullRequests))
}

func dashboardLinkWarnings(errs []error) []string {
	var warnings []string
	for _, err := range errs {
		warnings = append(warnings, "Title lookup failed: "+err.Error())
	}
	return warnings
}

// dashboardTicketKeys lists every ticket linked to s, including the legacy
// single ticket, without repeating a key.
func dashboardTicketKeys(s env.Session) []string {
	var keys []string
	for _, value := range append(annotationValues(s.Tickets), s.Ticket) {
		value = strings.TrimSpace(value)
		if value != "" && !slices.ContainsFunc(keys, func(key string) bool { return strings.EqualFold(key, value) }) {
			keys = append(keys, value)
		}
	}
	return keys
}

func annotationValues(items []env.Annotation) []string {
	values := make([]string, len(items))
	for i, item := range items {
		values[i] = item.Value
	}
	return values
}
