package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func dashboardDerivedHome(t *testing.T) (*dashboardServer, string) {
	t.Helper()
	repo := archiveCLIHome(t)
	h, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	return h.(*dashboardServer), repo
}

func TestDashboardOverviewShowsAgentSessionsAndBranchCommits(t *testing.T) {
	s, repo := dashboardDerivedHome(t)
	worked := activeCLIEnvironment(t, repo, "worked")
	gitForEnvCLI(t, worked.Repositories[0].Path, "commit", "--allow-empty", "-m", "Render <agents> in the dashboard")
	gitForEnvCLI(t, worked.Repositories[0].Path, "commit", "--allow-empty", "-m", "Search commit subjects")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "5f0c1d2e-agent-session")
	if _, err := env.RecordEvent(worked.ID, "metadata.appended", "", nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	body := dashboardGet(t, s, "/?session="+url.QueryEscape(worked.ID))
	for _, want := range []string{
		"Read from the activity log and Git, not the environment manifest.",
		"claude-code",
		`data-copy="claude --resume 5f0c1d2e-agent-session"`,
		"First seen",
		"<li>Search commit subjects</li><li>Render &lt;agents&gt; in the dashboard</li>",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("overview lacks %q", want)
		}
	}

	idle := activeCLIEnvironment(t, repo, "idle")
	body = dashboardGet(t, s, "/?session="+url.QueryEscape(idle.ID))
	for _, want := range []string{"No agent sessions recorded.", "No commits past the base in attached repositories."} {
		if !strings.Contains(body, want) {
			t.Errorf("empty overview lacks %q", want)
		}
	}
}

func TestDashboardCatalogSearchMatchesSwitchFields(t *testing.T) {
	s, repo := dashboardDerivedHome(t)
	committed := activeCLIEnvironment(t, repo, "committed")
	gitForEnvCLI(t, committed.Repositories[0].Path, "commit", "--allow-empty", "-m", "Frobnicate the widget")
	agent, _, err := env.CreateSession("agent work", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "9a8b7c6d-searchable")
	if _, err := env.RecordEvent(agent.ID, "metadata.appended", "", nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	noted, _, err := env.CreateSession("noted", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := annotateSession(immutableSessionRef(noted.ID), nil, nil, []string{"Remember the quarterly migration"}, true); err != nil {
		t.Fatal(err)
	}
	shown := func(body string, sessions ...env.Session) []int {
		var numbers []int
		for _, candidate := range sessions {
			if strings.Contains(body, fmt.Sprintf(`aria-label="Environment %d"`, candidate.Number)) {
				numbers = append(numbers, candidate.Number)
			}
		}
		return numbers
	}
	all := []env.Session{committed, agent, noted}
	for query, want := range map[string]env.Session{"frobnicate widget": committed, "9a8b7c6d": agent, "quarterly migration": noted} {
		body := dashboardGet(t, s, "/?q="+url.QueryEscape(query))
		if got := shown(body, all...); len(got) != 1 || got[0] != want.Number {
			t.Errorf("search %q showed environments %v, want #%d", query, got, want.Number)
		}
	}
	body := dashboardGet(t, s, "/?q=frobnicate&exclude=committed")
	if got := shown(body, all...); len(got) != 0 {
		t.Errorf("exclude should still remove a search match: %v", got)
	}
	body = dashboardGet(t, s, "/?q=frobnicate&repo=absent")
	if got := shown(body, all...); len(got) != 0 {
		t.Errorf("repository facet should still apply to search: %v", got)
	}
}

func TestDashboardCatalogSearchRanksBetterMatchesFirst(t *testing.T) {
	s, _ := dashboardDerivedHome(t)
	exact, _, err := env.CreateSession("harbor", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	prefix, _, err := env.CreateSession("harbor lights", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	position := func(body string, s env.Session) int {
		return strings.Index(body, fmt.Sprintf(`aria-label="Environment %d"`, s.Number))
	}
	body := dashboardGet(t, s, "/")
	if position(body, prefix) > position(body, exact) {
		t.Fatalf("without a search the newest environment should come first")
	}
	body = dashboardGet(t, s, "/?q=harbor")
	if a, b := position(body, exact), position(body, prefix); a < 0 || b < 0 || a > b {
		t.Fatalf("the exact name match should rank above the word-prefix match: exact=%d prefix=%d", a, b)
	}
}
