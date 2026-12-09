package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func dashboardLinksHome(t *testing.T) *dashboardServer {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XWING_HOME", filepath.Join(root, "xwing"))
	t.Setenv("XWING_CONFIG", filepath.Join(root, "config.yaml"))
	config := "trackers:\n  BW:\n    kind: bitwing\n    link: https://tracker.example/{key}\n"
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	return h.(*dashboardServer)
}

func dashboardGet(t *testing.T, s *dashboardServer, target string) string {
	t.Helper()
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost"+target, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", target, w.Code, w.Body.String())
	}
	return w.Body.String()
}

// dashboardPost submits an action and waits for its job to finish.
func dashboardPost(t *testing.T, s *dashboardServer, values url.Values) (dashboardJob, *url.URL) {
	t.Helper()
	values.Set("csrf", s.csrf)
	r := httptest.NewRequest(http.MethodPost, "http://localhost/actions", strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("action status %d: %s", w.Code, w.Body.String())
	}
	location, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	done := s.jobDone
	s.mu.Unlock()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("action did not finish")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobs[location.Query().Get("job")], location
}

func TestDashboardShowsLinksAndNotesNewestFirst(t *testing.T) {
	s := dashboardLinksHome(t)
	session, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	empty := dashboardGet(t, s, "/?session="+session.ID+"&tab=overview")
	if !strings.Contains(empty, "No tickets or pull requests are linked.") || !strings.Contains(empty, "No notes recorded.") {
		t.Fatalf("missing empty states: %s", empty)
	}
	ref := immutableSessionRef(session.ID)
	if _, err := env.Annotate(ref, []string{"BW-3", "ENG-9"}, []string{"https://github.com/acme/widget/pull/2"}, []string{"first note"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Annotate(ref, nil, nil, []string{"second <b>note</b>"}); err != nil {
		t.Fatal(err)
	}
	if _, err := env.SetLinkTitles(ref, map[string]string{"BW-3": "Reap <script>x</script> leases"}, nil); err != nil {
		t.Fatal(err)
	}
	body := dashboardGet(t, s, "/?session="+session.ID+"&tab=overview")
	for _, want := range []string{
		"Tickets and pull requests",
		"Reap &lt;script&gt;x&lt;/script&gt; leases",
		`href="https://tracker.example/BW-3" target="_blank" rel="noopener noreferrer"`,
		`href="https://github.com/acme/widget/pull/2" target="_blank" rel="noopener noreferrer"`,
		`<span class="mono">ENG-9</span> · <span class="faint">No link configured</span>`,
		"second &lt;b&gt;note&lt;/b&gt;",
		`value="refresh-links"`,
		`value="add-links"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("detail page is missing %q", want)
		}
	}
	newer, older := strings.Index(body, `<p class="note-text">second &lt;b&gt;`), strings.Index(body, `<p class="note-text">first note`)
	if strings.Contains(body, "<script>x") || newer < 0 || older < newer {
		t.Errorf("notes must be escaped and newest first")
	}
	catalog := dashboardGet(t, s, "/")
	for _, want := range []string{`">Reap &lt;script&gt;x&lt;/script&gt; leases</a>`, `data-value="BW-3"`, `data-value="ENG-9"`} {
		if !strings.Contains(catalog, want) {
			t.Errorf("catalog is missing %q", want)
		}
	}
}

func TestDashboardAddsLinksAndNotesInProcess(t *testing.T) {
	s := dashboardLinksHome(t)
	s.run = func(context.Context, []string) (string, error) {
		t.Error("link actions must not run the CLI from the server's working directory")
		return "", nil
	}
	tools := fakeToolPath(t)
	fakeTool(t, tools, "bitwing", `printf '{"title":"Title for %s","status":"todo"}' "$4"`)
	fakeTool(t, tools, "gh", `echo "gh unavailable" >&2; exit 1`)
	session, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	job, location := dashboardPost(t, s, url.Values{"action": {"add-links"}, "session": {session.ID}, "tab": {"overview"}, "ticket": {"BW-7"}, "pr": {"https://github.com/acme/widget/pull/5"}, "note": {"Investigate the reaper"}})
	if job.State != "succeeded" || len(job.Warnings) != 1 || !strings.Contains(job.Warnings[0], "gh unavailable") {
		t.Fatalf("job = %+v", job)
	}
	if location.Query().Get("session") != session.ID || location.Query().Get("tab") != "overview" {
		t.Fatalf("add returned to %s", location)
	}
	updated, err := env.FindSession(immutableSessionRef(session.ID))
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Tickets) != 1 || updated.Tickets[0].Title != "Title for BW-7" || len(updated.PullRequests) != 1 || len(updated.Notes) != 1 || updated.Notes[0].Value != "Investigate the reaper" {
		t.Fatalf("annotations: %+v %+v %+v", updated.Tickets, updated.PullRequests, updated.Notes)
	}
	events, err := env.ReadEvents(session.ID, time.Time{}, 10)
	if err != nil || len(events) == 0 || events[len(events)-1].Type != "metadata.appended" {
		t.Fatalf("events: %+v %v", events, err)
	}
	page := dashboardGet(t, s, location.String())
	if !strings.Contains(page, "Action completed with warnings.") || !strings.Contains(page, `<div class="notice job-warning" role="status">Title lookup failed:`) {
		t.Fatalf("warning notice missing: %s", page)
	}

	failed, _ := dashboardPost(t, s, url.Values{"action": {"add-links"}, "session": {session.ID}, "ticket": {" "}})
	if failed.State != "failed" || !strings.Contains(failed.Output, "enter a ticket, pull request, or note") {
		t.Fatalf("empty add = %+v", failed)
	}
	repo := workflowTestRepo(t)
	gitForEnvCLI(t, repo, "remote", "add", "origin", "git@github.com:acme/widget.git")
	t.Chdir(repo)
	bare, _ := dashboardPost(t, s, url.Values{"action": {"add-links"}, "session": {session.ID}, "pr": {"12"}})
	if bare.State != "failed" || !strings.Contains(bare.Output, "needs a repository") {
		t.Fatalf("a bare number must not resolve against the server's working directory: %+v", bare)
	}
}

func TestDashboardRefreshesLinkTitles(t *testing.T) {
	s := dashboardLinksHome(t)
	tools := fakeToolPath(t)
	fakeTool(t, tools, "bitwing", `printf '{"title":"Refreshed %s","status":"todo"}' "$4"`)
	session, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.Annotate(immutableSessionRef(session.ID), []string{"BW-3"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	job, _ := dashboardPost(t, s, url.Values{"action": {"refresh-links"}, "session": {"id:" + session.ID}, "tab": {"overview"}})
	if job.State != "succeeded" || !strings.Contains(job.Output, "1 of 1 tickets") {
		t.Fatalf("job = %+v", job)
	}
	updated, err := env.FindSession(immutableSessionRef(session.ID))
	if err != nil || updated.Tickets[0].Title != "Refreshed BW-3" {
		t.Fatalf("refreshed tickets: %+v %v", updated.Tickets, err)
	}
}
