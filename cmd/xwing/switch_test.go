package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestSwitchRowMarksCurrentAndOrdersColumns(t *testing.T) {
	repo := t.TempDir()
	s := env.Session{
		Number: 7, Name: "search-filters", Ticket: "BW-8",
		LastEnteredAt: time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339),
		Repositories:  []env.RepositoryState{{Name: "app", Path: repo, Branch: "bw-8-search"}, {Name: "infra", Path: repo, Branch: "xwing/abc123"}},
	}
	row := switchRow(s, env.Lifecycle{}, true, "relative")
	for _, want := range []string{"* #007", "2h ago", "ok", "BW-8", "search-filters", "app:bw-8-search infra"} {
		if !strings.Contains(row, want) {
			t.Errorf("row %q lacks %q", row, want)
		}
	}
	if !strings.HasPrefix(switchRow(s, env.Lifecycle{}, false, "relative"), "  #007") {
		t.Errorf("non-current row should start with a blank mark: %q", switchRow(s, env.Lifecycle{}, false, "relative"))
	}
	if header, used := strings.Index(switchHeader, "USED"), strings.Index(row, "2h ago"); header != used {
		t.Errorf("USED header at %d but the column starts at %d", header, used)
	}
	if got := clip("abcdefghij", 5); got != "abcd…" {
		t.Errorf("clip = %q", got)
	}
}

func TestSwitchJumpsToAReferencedEnvironment(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	session, _, err := env.CreateSession("switch-target", "BW-1", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"switch-target", "BW-1", session.ID} {
		out, err := applicationCLI(t, bin, "switch", ref, "-o", "plain")
		if err != nil || strings.TrimSpace(string(out)) != env.SessionPath(session.ID) {
			t.Fatalf("switch %s: %v: %s", ref, err, out)
		}
	}
	out, err := applicationCLI(t, bin, "switch", "switch-target", "-o", "json")
	if err != nil {
		t.Fatalf("switch json: %v: %s", err, out)
	}
	var listed []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		var item map[string]any
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			t.Fatalf("json line %q: %v", line, err)
		}
		listed = append(listed, item)
	}
	if len(listed) != 1 || listed[0]["name"] != "switch-target" {
		t.Fatalf("json output should list the one candidate: %s", out)
	}
	events, err := env.ReadEvents(session.ID, time.Time{}, 0)
	entered := false
	for _, event := range events {
		entered = entered || event.Type == "environment.entered" && event.Details["via"] == "switch"
	}
	if err != nil || !entered {
		t.Fatalf("switch should mark the environment entered: %+v %v", events, err)
	}
}

func TestSwitchEntersWithoutRefreshingRepositories(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	source := initWorkspaceRepoWithOrigin(t, filepath.Join(t.TempDir(), "source"), filepath.Join(t.TempDir(), "origin.git"))
	session, _, err := env.CreateSession("switch-target", "", env.FreshnessFetch, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = env.AddRepository(session.ID, source, "switch-target", "main")
	if err != nil {
		t.Fatal(err)
	}
	before := session.Repositories[0]

	out, err := applicationCLI(t, bin, "switch", session.ID, "-o", "plain")
	if err != nil || strings.TrimSpace(string(out)) != env.SessionPath(session.ID) {
		t.Fatalf("switch: %v: %s", err, out)
	}
	after, err := env.StatusSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Repositories[0]; got.RefreshResult != before.RefreshResult || got.LastFetch != before.LastFetch {
		t.Fatalf("switch refreshed repository: before=%+v after=%+v", before, got)
	}
}

func TestSwitchDashReturnsToThePreviousEnvironment(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	previous, _, err := env.CreateSession("switch-previous", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "switch", "-", "-o", "plain")
	cmd.Env = append(os.Environ(), previousEnvironmentVariable+"="+previous.ID)
	out, err := cmd.CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != env.SessionPath(previous.ID) {
		t.Fatalf("switch -: %v: %s", err, out)
	}
	cmd = exec.Command(bin, "switch", "-", "-o", "plain")
	cmd.Env = append(os.Environ(), previousEnvironmentVariable+"=")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "no previous environment") {
		t.Fatalf("switch - without a previous environment should refuse: %v: %s", err, out)
	}
}

func TestSwitchWithoutFzfRefusesAnAmbiguousQuery(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	for _, name := range []string{"alpha-one", "alpha-two"} {
		if _, _, err := env.CreateSession(name, "", env.FreshnessOff, env.PublishedDeny); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(bin, "switch", "alpha", "-o", "plain")
	cmd.Env = append(os.Environ(), "PATH="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "install fzf") {
		t.Fatalf("expected an fzf hint: %v: %s", err, out)
	}
	if out, err := applicationCLI(t, bin, "switch", "nothing-like-this", "-o", "plain"); err == nil || !strings.Contains(string(out), "no matching environments") {
		t.Fatalf("expected no match: %v: %s", err, out)
	}
}

func TestSwitchSearchMatchesEveryMetadataField(t *testing.T) {
	sessions := []env.Session{
		{ID: "aaaa", Number: 12, Name: "billing", Notes: []env.Annotation{{Value: "Stripe webhook retries"}}},
		{
			ID: "bbbb", Number: 3, Name: "search", PullRequests: []env.Annotation{{Value: "https://github.com/o/r/pull/88"}},
			Repositories: []env.RepositoryState{{Name: "api", Source: "/src/api", Branch: "gh-9-index", Base: "release/2.4"}},
		},
		{
			ID: "cccc", Name: "docs", Status: "archived",
			References:          []env.RepositoryState{{Name: "handbook", Source: "/src/handbook"}},
			PendingRepositories: []env.PendingRepository{{Name: "worker", Source: "/src/worker", Branch: "queue-drain"}},
		},
	}
	for query, want := range map[string]string{
		"webhook": "aaaa", "#012": "aaaa", "pull/88": "bbbb", "release/2.4": "bbbb",
		"handbook": "cccc", "queue-drain": "cccc", "archived": "cccc", "api index": "bbbb",
	} {
		got := rankSessions(sessions, fieldsFor(sessions), query)
		if len(got) == 0 || got[0].ID != want {
			t.Errorf("query %q ranked %v first, want %s", query, got, want)
		}
	}
	if got := rankSessions(sessions, fieldsFor(sessions), "webhook handbook"); len(got) != 0 {
		t.Errorf("every term must match one environment: %v", got)
	}
	if got := rankSessions(sessions, fieldsFor(sessions), ""); len(got) != len(sessions) || got[0].ID != "aaaa" {
		t.Errorf("an empty query keeps every environment in order: %v", got)
	}
	exact := []env.Session{{ID: "one", Name: "api-gateway"}, {ID: "two", Name: "api"}}
	if got := rankSessions(exact, fieldsFor(exact), "api"); len(got) != 2 || got[0].ID != "two" {
		t.Errorf("an exact value should outrank a prefix: %v", got)
	}
}

func TestSwitchFilterCommandRanksIndexedRows(t *testing.T) {
	bin := buildXwing(t)
	index := filepath.Join(t.TempDir(), "index.json")
	data, err := json.Marshal([]switchEntry{
		{ID: "aaaa", Row: "#001 notes", Fields: []string{"aaaa", "retry the stripe webhook"}},
		{ID: "bbbb", Row: "#002 other", Fields: []string{"bbbb", "unrelated"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(index, data, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := applicationCLI(t, bin, switchFilterCommand, index, "stripe")
	if err != nil || string(out) != "aaaa\t#001 notes\n" {
		t.Fatalf("filter output %q: %v", out, err)
	}
}

func TestSwitchQueryFindsAnEnvironmentByNote(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	for _, name := range []string{"first", "second"} {
		if _, _, err := env.CreateSession(name, "", env.FreshnessOff, env.PublishedDeny); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := env.Annotate("second", nil, nil, []string{"rotate the staging certificates"}); err != nil {
		t.Fatal(err)
	}
	out, err := applicationCLI(t, bin, "switch", "staging certificates", "-o", "json")
	if err != nil || strings.Count(strings.TrimSpace(string(out)), "\n") != 0 || !strings.Contains(string(out), `"name":"second"`) {
		t.Fatalf("switch should list only the annotated environment: %v: %s", err, out)
	}
}

func TestShellInitRoutesSwitchThroughTheDirectoryChange(t *testing.T) {
	bin := buildXwing(t)
	out, err := applicationCLI(t, bin, "config", "shell-init", "--shell", "zsh", "--output", "plain")
	if err != nil {
		t.Fatalf("shell-init: %v: %s", err, out)
	}
	for _, want := range []string{"'switch '*", "XWING_PREVIOUS", "xwing env current --id"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("shell-init lacks %q:\n%s", want, out)
		}
	}
}

func fieldsFor(sessions []env.Session) map[string][]string {
	fields := map[string][]string{}
	for _, s := range sessions {
		fields[s.ID] = searchFields(s)
	}
	return fields
}
