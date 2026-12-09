package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestDashboardCatalogCombinesFacetsAndKeepsChoices(t *testing.T) {
	repo := archiveCLIHome(t)
	alpha, _, err := env.CreateSession("Alpha work", "bw-12", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	alpha, _, err = env.AddRepository(alpha.ID, repo, "feature-one", "main")
	if err != nil {
		t.Fatal(err)
	}
	beta, _, err := env.CreateSession("Beta work", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = env.ArchiveSession(beta.ID); err != nil {
		t.Fatal(err)
	}
	values := url.Values{"view": {"all"}, "q": {"WORK alpha"}, "repo": {"absent", alpha.Repositories[0].Name}, "status": {"healthy", "dirty"}, "branch": {"FEATURE"}, "ticket": {"linked"}, "updated": {"day"}}
	page, err := dashboardRead(context.Background(), values)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Visible) != 1 || page.Visible[0].ID != alpha.ID || page.ActiveCount != 1 || page.ArchivedCount != 1 || page.VisibleTotal != 1 {
		t.Fatalf("catalog: %+v", page)
	}
	if !dashboardContains(page.States, "archived") || !dashboardContains(page.Repositories, alpha.Repositories[0].Name) {
		t.Fatalf("facets: %+v", page)
	}
	for _, chip := range page.FilterChips {
		if chip.Label == "State: healthy" {
			u, err := url.Parse(chip.URL)
			if err != nil {
				t.Fatal(err)
			}
			if got := u.Query()["status"]; len(got) != 1 || got[0] != "dirty" {
				t.Fatalf("removing one state: %s", chip.URL)
			}
			if len(u.Query()["repo"]) != 2 {
				t.Fatalf("removed unrelated facet: %s", chip.URL)
			}
		}
	}
	page, err = dashboardRead(context.Background(), url.Values{"view": {"archived"}, "ticket": {"unlinked"}})
	if err != nil || len(page.Visible) != 1 || page.Visible[0].ID != beta.ID {
		t.Fatalf("archive scope: %+v err=%v", page, err)
	}
	page, err = dashboardRead(context.Background(), url.Values{"q": {"alpha nonexistent"}})
	if err != nil || page.VisibleTotal != 0 || page.First != 0 || page.Last != 0 {
		t.Fatalf("all terms must match: %+v err=%v", page, err)
	}
}

func TestDashboardCatalogOrdersInstantsAndPaginatesCombinedScope(t *testing.T) {
	now := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	sessions := []env.Session{
		{ID: "one", Number: 1, Name: "Zulu", CreatedAt: "2026-09-13T11:00:00Z", UpdatedAt: "invalid", LastEnteredAt: "2026-09-13T11:50:00Z"},
		{ID: "two", Number: 2, Name: "alpha", CreatedAt: "2026-09-13T12:00:00+02:00", UpdatedAt: "2026-09-13T11:55:00Z"},
		{ID: "three", Number: 3, Name: "Alpha", CreatedAt: "2026-09-13T11:00:00Z", UpdatedAt: "2026-09-10T10:00:00Z", LastEnteredAt: "2026-09-13T11:59:00Z"},
	}
	for _, tc := range []struct{ sort, want string }{{"newest", "three one two"}, {"oldest", "two three one"}, {"updated", "two one three"}, {"recent", "three two one"}, {"name", "three two one"}} {
		t.Run(tc.sort, func(t *testing.T) {
			var page dashboardPage
			if err := dashboardCatalog(&page, url.Values{"sort": {tc.sort}}, sessions, nil, now); err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, s := range page.Visible {
				ids = append(ids, s.ID)
			}
			if strings.Join(ids, " ") != tc.want {
				t.Fatalf("order %v want %s", ids, tc.want)
			}
		})
	}
	var page dashboardPage
	if err := dashboardCatalog(&page, url.Values{"updated": {"day"}}, sessions, nil, now); err != nil {
		t.Fatal(err)
	}
	if page.VisibleTotal != 2 {
		t.Fatalf("updated window: %+v", page)
	}
	var active, archived []env.Session
	for i := 1; i <= 63; i++ {
		s := env.Session{ID: fmt.Sprint(i), Number: i, Name: "work", CreatedAt: now.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)}
		if i%2 == 0 {
			active = append(active, s)
		} else {
			archived = append(archived, s)
		}
	}
	values := url.Values{"view": {"all"}, "sort": {"oldest"}, "q": {"work"}, "status": {"healthy", "archived"}, "session": {"selected"}, "tab": {"apps"}}
	page = dashboardPage{}
	if err := dashboardCatalog(&page, values, active, archived, now); err != nil {
		t.Fatal(err)
	}
	if len(page.Visible) != 50 || page.VisibleTotal != 63 || page.First != 1 || page.Last != 50 || page.Visible[0].Number != 1 {
		t.Fatalf("first page: %+v", page)
	}
	catalogURL, err := url.Parse(page.CatalogURL)
	if err != nil {
		t.Fatal(err)
	}
	if catalogURL.Query().Get("session") != "" || catalogURL.Query().Get("tab") != "" || len(catalogURL.Query()["status"]) != 2 {
		t.Fatalf("catalog link: %s", page.CatalogURL)
	}
	clearURL, err := url.Parse(page.ClearURL)
	if err != nil {
		t.Fatal(err)
	}
	if clearURL.Query().Get("q") != "" || clearURL.Query().Get("status") != "" || clearURL.Query().Get("view") != "all" || clearURL.Query().Get("sort") != "oldest" {
		t.Fatalf("clear link: %s", page.ClearURL)
	}
	next, err := url.Parse(page.NextURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Query()["status"]) != 2 || next.Query().Get("session") != "selected" || next.Query().Get("tab") != "apps" {
		t.Fatalf("lost query: %s", page.NextURL)
	}
	page = dashboardPage{}
	if err := dashboardCatalog(&page, next.Query(), active, archived, now); err != nil {
		t.Fatal(err)
	}
	if len(page.Visible) != 13 || page.Visible[0].Number != 51 || page.First != 51 || page.Last != 63 || page.NextURL != "" || page.PreviousURL == "" {
		t.Fatalf("second page: %+v", page)
	}
}

func TestDashboardCatalogRejectsInvalidControls(t *testing.T) {
	for _, key := range []string{"sort", "view", "ticket", "updated", "status", "exclude_state", "page"} {
		t.Run(key, func(t *testing.T) {
			var page dashboardPage
			if err := dashboardCatalog(&page, url.Values{key: {"invalid"}}, nil, nil, time.Now()); err == nil {
				t.Fatal("accepted invalid control")
			}
		})
	}
}

func TestDashboardSavedFacetsSurviveSortFormSubmission(t *testing.T) {
	archiveCLIHome(t)
	handler, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	query := url.Values{"repo": {"absent"}, "status": {"dependencies-missing"}, "ticket": {"linked"}, "updated": {"week"}}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://localhost/?"+query.Encode(), nil))
	if response.Code != http.StatusOK {
		t.Fatalf("response: %d %s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	submitted := url.Values{"sort": {"name"}}
	checked := regexp.MustCompile(`<input type="checkbox" name="(status|repo)" value="([^"]+)" checked>`)
	for _, input := range checked.FindAllStringSubmatch(body, -1) {
		submitted.Add(input[1], input[2])
	}
	if submitted.Get("repo") != "absent" || submitted.Get("status") != "dependencies-missing" {
		t.Fatalf("missing selected controls: %v", submitted)
	}
	for _, label := range []string{"Has a ticket", "Last 7d"} {
		if !strings.Contains(body, label) {
			t.Fatalf("missing chip label %s", label)
		}
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "http://localhost/?"+submitted.Encode(), nil))
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `name="repo" value="absent" checked`) || !strings.Contains(response.Body.String(), `name="status" value="dependencies-missing" checked`) {
		t.Fatalf("sort lost selected controls: %d %s", response.Code, response.Body.String())
	}
}
