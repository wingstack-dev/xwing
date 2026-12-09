package main

import (
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

type dashboardFilterChip struct {
	Label string
	URL   string
}

func dashboardCatalog(page *dashboardPage, values url.Values, sessions, archived []env.Session, now time.Time) error {
	page.Query = strings.TrimSpace(values.Get("q"))
	page.Excluded = strings.TrimSpace(values.Get("exclude"))
	page.SelectedStates = uniqueValues(values["status"])
	page.Status = values.Get("status")
	page.ExcludedState = values.Get("exclude_state")
	page.SelectedRepositories = uniqueValues(values["repo"])
	page.Repository = values.Get("repo")
	page.Branch = strings.TrimSpace(values.Get("branch"))
	page.Ticket = values.Get("ticket")
	page.Updated = values.Get("updated")
	page.Sort = values.Get("sort")
	if page.Sort == "" {
		page.Sort = "newest"
	}
	page.View = values.Get("view")
	if page.View == "" {
		page.View = "active"
	}
	for _, field := range []struct {
		name, value string
		allowed     []string
	}{
		{"sort", page.Sort, []string{"newest", "oldest", "updated", "recent", "name"}},
		{"view", page.View, []string{"active", "archived", "all"}},
		{"ticket", page.Ticket, []string{"", "linked", "unlinked"}},
		{"updated", page.Updated, []string{"", "day", "week", "month"}},
	} {
		if !dashboardContains(field.allowed, field.value) {
			return fmt.Errorf("unknown %s filter: %s", field.name, field.value)
		}
	}
	page.Page = 1
	if value := values.Get("page"); value != "" {
		n, err := strconv.Atoi(value)
		if err != nil || n < 1 {
			return fmt.Errorf("page must be a positive integer")
		}
		page.Page = n
	}
	page.ActiveCount, page.ArchivedCount = len(sessions), len(archived)
	states := map[string]bool{"archived": true, "healthy": true, "dirty": true, "missing": true, "incomplete": true, "behind": true, "refresh-failed": true, dashboardCleanupBlocked: true, dashboardDueSoon: true}
	repos := map[string]bool{}
	catalog := make([]dashboardSession, 0, len(sessions)+len(archived))
	for _, s := range sessions {
		catalog = append(catalog, dashboardSession{s, sessionHealth(s)})
	}
	for _, s := range archived {
		catalog = append(catalog, dashboardSession{s, "archived"})
	}
	for _, s := range catalog {
		states[s.Health] = true
		for _, repo := range s.Repositories {
			repos[repo.Name] = true
		}
	}
	// bug: saved selections need controls even after their last matching environment disappears.
	for _, state := range append(append([]string{}, page.SelectedStates...), page.ExcludedState) {
		if state != "" && !states[state] && !dashboardContains([]string{"dependencies-missing", "dependencies-error"}, state) {
			return fmt.Errorf("unknown state filter: %s", state)
		}
		if state != "" {
			states[state] = true
		}
	}
	for _, repo := range page.SelectedRepositories {
		repos[repo] = true
	}
	for state := range states {
		page.States = append(page.States, state)
	}
	for repo := range repos {
		page.Repositories = append(page.Repositories, repo)
	}
	sort.Strings(page.States)
	sort.Strings(page.Repositories)
	var cutoff time.Time
	if duration := map[string]time.Duration{"day": 24 * time.Hour, "week": 7 * 24 * time.Hour, "month": 30 * 24 * time.Hour}[page.Updated]; duration != 0 {
		cutoff = now.Add(-duration)
	}
	inStates := func(s dashboardSession) bool {
		if len(page.SelectedStates) > 0 && !slices.ContainsFunc(page.SelectedStates, func(state string) bool { return dashboardInState(s, state, now) }) {
			return false
		}
		return page.ExcludedState == "" || !dashboardInState(s, page.ExcludedState, now)
	}
	matches := func(s dashboardSession) bool {
		if page.Excluded != "" && strings.Contains(searchable(s.Session), strings.ToLower(page.Excluded)) {
			return false
		}
		linked := s.Ticket != "" || len(s.Tickets) > 0
		if page.Ticket == "linked" && !linked || page.Ticket == "unlinked" && linked {
			return false
		}
		if !cutoff.IsZero() && dashboardSessionTime(s.Session, "updated").Before(cutoff) {
			return false
		}
		repositoryMatch, branchMatch := len(page.SelectedRepositories) == 0, page.Branch == ""
		for _, repo := range s.Repositories {
			if dashboardContains(page.SelectedRepositories, repo.Name) {
				repositoryMatch = true
			}
			if strings.Contains(strings.ToLower(repo.Branch), strings.ToLower(page.Branch)) {
				branchMatch = true
			}
		}
		return repositoryMatch && branchMatch
	}
	var candidates []dashboardSession
	for _, s := range catalog {
		if matches(s) {
			candidates = append(candidates, s)
		}
	}
	var lifecycleStates []string
	for _, state := range append(append([]string{}, page.SelectedStates...), page.ExcludedState) {
		if dashboardLifecycleState(state) {
			lifecycleStates = append(lifecycleStates, state)
		}
	}
	if len(lifecycleStates) > 0 {
		dashboardAssess(candidates, func(s env.Session) bool {
			return slices.ContainsFunc(lifecycleStates, func(state string) bool { return !dashboardRuledOut(s, state, now) })
		}, now)
	}
	kept := candidates[:0]
	for _, s := range candidates {
		if inStates(s) {
			kept = append(kept, s)
		}
	}
	candidates = kept
	scores := map[string]int{}
	if page.Query != "" {
		fields := searchFields
		// perf: the detail view does not render catalog results, so it skips reading Git and every activity log.
		if values.Get("session") == "" {
			sessions := make([]env.Session, len(candidates))
			for i, s := range candidates {
				sessions[i] = s.Session
			}
			index := buildSwitchIndex(sessions)
			fields = func(s env.Session) []string { return index.fields[s.ID] }
		}
		ranked := candidates[:0]
		for _, s := range candidates {
			if score := searchScore(fields(s.Session), page.Query); score > 0 {
				scores[s.ID] = score
				ranked = append(ranked, s)
			}
		}
		candidates = ranked
	}
	for _, s := range candidates {
		if s.Health == "archived" {
			page.ArchivedTotal++
		} else {
			page.Total++
			page.RepositoryCount += len(s.Repositories)
		}
		if page.View == "all" || page.View == "archived" && s.Health == "archived" || page.View == "active" && s.Health != "archived" {
			page.Visible = append(page.Visible, s)
		}
	}
	sort.Slice(page.Visible, func(i, j int) bool {
		a, b := page.Visible[i].Session, page.Visible[j].Session
		if scores[a.ID] != scores[b.ID] {
			return scores[a.ID] > scores[b.ID]
		}
		if page.Sort == "name" {
			an, bn := strings.ToLower(a.Name), strings.ToLower(b.Name)
			if an != bn {
				return an < bn
			}
		} else {
			at, bt := dashboardSessionTime(a, page.Sort), dashboardSessionTime(b, page.Sort)
			if !at.Equal(bt) {
				if page.Sort == "oldest" {
					return at.Before(bt)
				}
				return at.After(bt)
			}
		}
		if a.Number != b.Number {
			return a.Number > b.Number
		}
		return a.ID < b.ID
	})
	page.VisibleTotal = len(page.Visible)
	lastPage := max(1, (page.VisibleTotal+49)/50)
	page.Page = min(page.Page, lastPage)
	start := (page.Page - 1) * 50
	page.Visible = page.Visible[min(start, len(page.Visible)):min(start+50, len(page.Visible))]
	// perf: only the rendered page is assessed, because assessment reads events and runs Git per environment.
	if values.Get("session") == "" {
		dashboardAssess(page.Visible, func(env.Session) bool { return true }, now)
	}
	if page.VisibleTotal > 0 {
		page.First = start + 1
		page.Last = start + len(page.Visible)
	}
	for _, s := range page.Visible {
		if s.Health == "archived" {
			page.Archived = append(page.Archived, s)
		} else {
			page.Sessions = append(page.Sessions, s)
		}
	}
	if page.Page > 1 {
		page.PreviousURL = dashboardCatalogURL(values, "page", strconv.Itoa(page.Page-1))
	}
	if page.Page < lastPage {
		page.NextURL = dashboardCatalogURL(values, "page", strconv.Itoa(page.Page+1))
	}
	cleared := url.Values{}
	for _, key := range []string{"session", "tab", "view", "sort"} {
		if values.Get(key) != "" {
			cleared.Set(key, values.Get(key))
		}
	}
	page.ClearURL = "/?" + cleared.Encode()
	catalogValues := url.Values{}
	for _, key := range []string{"q", "exclude", "status", "exclude_state", "repo", "branch", "ticket", "updated", "sort", "view", "page"} {
		for _, value := range values[key] {
			catalogValues.Add(key, value)
		}
	}
	if page.Page > 1 {
		catalogValues.Set("page", strconv.Itoa(page.Page))
	} else {
		catalogValues.Del("page")
	}
	page.CatalogURL = "/?" + catalogValues.Encode()
	for _, filter := range []struct{ key, label, value string }{
		{"q", "Search", page.Query}, {"exclude", "Excluding", page.Excluded}, {"exclude_state", "Without state", page.ExcludedState}, {"branch", "Branch", page.Branch}, {"ticket", "", map[string]string{"linked": "Has a ticket", "unlinked": "No ticket"}[page.Ticket]}, {"updated", "", map[string]string{"day": "Last 24h", "week": "Last 7d", "month": "Last 30d"}[page.Updated]},
	} {
		if filter.value != "" {
			label := filter.value
			if filter.label != "" {
				label = filter.label + ": " + filter.value
			}
			page.FilterChips = append(page.FilterChips, dashboardFilterChip{label, dashboardCatalogURL(values, filter.key, "")})
		}
	}
	for _, facet := range []struct {
		key, label string
		values     []string
	}{{"status", "State", page.SelectedStates}, {"repo", "Repository", page.SelectedRepositories}} {
		for _, value := range facet.values {
			v := url.Values{}
			for key, items := range values {
				v[key] = append([]string{}, items...)
			}
			v.Del(facet.key)
			for _, item := range facet.values {
				if item != value {
					v.Add(facet.key, item)
				}
			}
			v.Del("page")
			page.FilterChips = append(page.FilterChips, dashboardFilterChip{facet.label + ": " + value, "/?" + v.Encode()})
		}
	}
	return nil
}

func dashboardCatalogURL(values url.Values, key, value string) string {
	v := url.Values{}
	for k, items := range values {
		v[k] = append([]string{}, items...)
	}
	v.Del("page")
	if value == "" {
		v.Del(key)
	} else {
		v.Set(key, value)
	}
	return "/?" + v.Encode()
}

func dashboardSessionTime(s env.Session, order string) time.Time {
	fields := []string{s.CreatedAt}
	if order == "updated" {
		fields = []string{s.UpdatedAt, s.CreatedAt}
	}
	if order == "recent" {
		fields = []string{s.LastEnteredAt, s.UpdatedAt, s.CreatedAt}
	}
	for _, value := range fields {
		if parsed, err := time.Parse(time.RFC3339Nano, value); err == nil {
			return parsed
		}
	}
	return time.Time{}
}

func dashboardContains(values []string, value string) bool {
	for _, item := range values {
		if item == value {
			return true
		}
	}
	return false
}
