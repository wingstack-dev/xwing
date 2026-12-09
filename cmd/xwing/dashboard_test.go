package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/env"
)

func dashboardTestServer(t *testing.T) *dashboardServer {
	t.Helper()
	h, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	s := h.(*dashboardServer)
	s.read = func(context.Context, url.Values) (dashboardPage, error) {
		return dashboardPage{Tab: "overview", Page: 1}, nil
	}
	return s
}

func TestDashboardRendersViewsAndEscapesStoredContent(t *testing.T) {
	s := dashboardTestServer(t)
	item := dashboardSession{Session: env.Session{ID: "abc123", Number: 3, Name: "<script>alert(1)</script>", Path: "/tmp/example", Status: "ready"}, Health: "ready"}
	for _, tab := range []string{"home", "overview", "repositories", "apps", "tools", "activity"} {
		t.Run(tab, func(t *testing.T) {
			s.read = func(context.Context, url.Values) (dashboardPage, error) {
				page := dashboardPage{Visible: []dashboardSession{item}, View: "active", Sort: "newest", CatalogURL: "/", Sessions: []dashboardSession{item}, Archived: []dashboardSession{item}, Tab: tab, Page: 1, Total: 1, ArchivedTotal: 1}
				if tab != "home" {
					page.Selected = &dashboardDetail{dashboardSession: item, SelectedRun: "test", Commands: []dashboardCommand{{Name: "run", Repository: "app"}}, Runs: []apprun.Record{{ID: "test", Name: "test", Status: "running", StartedAt: time.Now(), URLs: map[string]string{"web": "javascript:alert(1)"}}}}
				}
				return page, nil
			}
			w := httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/", nil))
			if w.Code != 200 {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			body := w.Body.String()
			if strings.Contains(body, "<script>alert(1)</script>") || strings.Contains(body, `href="javascript:`) {
				t.Fatal("stored content rendered as executable HTML")
			}
			if !strings.Contains(body, "Xwing") {
				t.Fatal("missing dashboard shell or action token")
			}
			if !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
				t.Fatal("missing CSP")
			}
			if w.Header().Get("Referrer-Policy") != "same-origin" {
				t.Fatal("form posts must retain their same-origin Origin header")
			}
		})
	}
}

func TestDashboardRejectsForeignRequestsBeforeMutation(t *testing.T) {
	s := dashboardTestServer(t)
	s.run = func(context.Context, []string) (string, error) { t.Error("unexpected mutation"); return "", nil }
	for _, tt := range []struct{ name, host, origin, site, token string }{
		{"foreign host", "evil.example", "", "", s.csrf},
		{"foreign origin", "127.0.0.1", "https://evil.example", "", s.csrf},
		{"foreign site", "127.0.0.1", "", "cross-site", s.csrf},
		{"missing token", "127.0.0.1", "", "", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			values := url.Values{"action": {"create"}, "name": {"example"}, "csrf": {tt.token}}
			r := httptest.NewRequest(http.MethodPost, "http://"+tt.host+"/actions", strings.NewReader(values.Encode()))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			r.Header.Set("Origin", tt.origin)
			r.Header.Set("Sec-Fetch-Site", tt.site)
			w := httptest.NewRecorder()
			s.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("status %d", w.Code)
			}
		})
	}
}

func TestDashboardSerializesJobsAndRetainsTheirResult(t *testing.T) {
	s := dashboardTestServer(t)
	finish := make(chan struct{})
	s.run = func(ctx context.Context, args []string) (string, error) { <-finish; return "environment created", nil }
	post := func() *httptest.ResponseRecorder {
		values := url.Values{"action": {"create"}, "name": {"example"}, "csrf": {s.csrf}}
		r := httptest.NewRequest(http.MethodPost, "http://localhost/actions", strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	w := post()
	if w.Code != http.StatusSeeOther {
		close(finish)
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	location, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		close(finish)
		t.Fatal(err)
	}
	id := location.Query().Get("job")
	s.read = func(context.Context, url.Values) (dashboardPage, error) {
		t.Error("a running job must not inspect the state it is changing")
		return dashboardPage{}, nil
	}
	pending := httptest.NewRecorder()
	s.ServeHTTP(pending, httptest.NewRequest(http.MethodGet, "http://localhost/?job="+id, nil))
	if pending.Code != 200 || !strings.Contains(pending.Body.String(), "The action is running") {
		close(finish)
		t.Fatalf("pending page: %d %s", pending.Code, pending.Body.String())
	}
	if busy := post(); busy.Code != http.StatusConflict {
		close(finish)
		t.Fatalf("concurrent action status %d", busy.Code)
	}
	close(finish)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		s.mu.Lock()
		job := s.jobs[id]
		s.mu.Unlock()
		if job.State == "succeeded" {
			w = httptest.NewRecorder()
			s.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/jobs/"+id, nil))
			if !strings.Contains(w.Body.String(), "environment created") {
				t.Fatal(w.Body.String())
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("job did not finish")
}

func TestDashboardOutputDrainsBeyondItsVisibleLimit(t *testing.T) {
	var b dashboardOutput
	n, err := io.Copy(&b, strings.NewReader(strings.Repeat("x", 128<<10)))
	if err != nil || n != 128<<10 || b.Len() != 64<<10 || !b.truncated {
		t.Fatalf("n=%d len=%d truncated=%v err=%v", n, b.Len(), b.truncated, err)
	}
}

func TestDashboardStateOptionsSelectExistingEnvironments(t *testing.T) {
	archiveCLIHome(t)
	if _, _, err := env.CreateSession("healthy-workspace", "", env.FreshnessOff, env.PublishedDeny); err != nil {
		t.Fatal(err)
	}
	h, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://localhost/?status=healthy", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), `value="healthy" checked`) || !strings.Contains(w.Body.String(), "healthy-workspace") {
		t.Fatalf("state filter lost the healthy environment: %d %s", w.Code, w.Body.String())
	}
}

func TestDashboardNavigationPreservesCatalogSelection(t *testing.T) {
	base := "/?q=feature&repo=alpha&status=healthy&status=dirty&sort=name&view=all&page=2"
	back, err := dashboardActionReturn(base)
	if err != nil || back != base {
		t.Fatalf("return URL %q: %v", back, err)
	}
	detail, err := url.Parse(dashboardLink("immutable-id", "apps", base))
	if err != nil {
		t.Fatal(err)
	}
	q := detail.Query()
	if q.Get("session") != "immutable-id" || q.Get("tab") != "apps" || q.Get("repo") != "alpha" || q.Get("sort") != "name" || len(q["status"]) != 2 || q.Get("page") != "2" {
		t.Fatalf("detail link lost catalog state: %s", detail)
	}
	for _, invalid := range []string{"https://example.com/", "//example.com/", "/docs", "/?session=another", "/?job=another", "/?q=ok#fragment"} {
		if _, err := dashboardActionReturn(invalid); err == nil {
			t.Errorf("accepted return %q", invalid)
		}
	}
}

func TestDashboardCloseReturnsToFilteredCatalog(t *testing.T) {
	s := dashboardTestServer(t)
	called := make(chan []string, 1)
	s.run = func(_ context.Context, args []string) (string, error) { called <- args; return "closed", nil }
	values := url.Values{"action": {"close"}, "session": {"selected"}, "csrf": {s.csrf}, "return": {"/?repo=alpha&sort=name&view=all"}}
	r := httptest.NewRequest(http.MethodPost, "http://localhost/actions", strings.NewReader(values.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("close status %d: %s", w.Code, w.Body.String())
	}
	u, err := url.Parse(w.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("repo") != "alpha" || u.Query().Get("sort") != "name" || u.Query().Get("session") != "" {
		t.Fatalf("close redirect %s", u)
	}
	select {
	case args := <-called:
		if strings.Join(args, " ") != "env close --session=id:selected -o json" {
			t.Fatalf("close args: %v", args)
		}
	case <-time.After(time.Second):
		t.Fatal("close command did not run")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}
