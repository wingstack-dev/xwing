package main

import (
	"context"
	"encoding/json"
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

func dashboardLifecycleServer(t *testing.T) *dashboardServer {
	t.Helper()
	h, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	return h.(*dashboardServer)
}

func TestDashboardShowsLifecycleDatesAndFiltersBlockedCleanup(t *testing.T) {
	repo := archiveCLIHome(t)
	active := activeCLIEnvironment(t, repo, "lifecycle-active")
	blockedActive := activeCLIEnvironment(t, repo, "lifecycle-blocked")
	if err := os.WriteFile(filepath.Join(blockedActive.Repositories[0].Path, "draft.txt"), []byte("unsaved\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	blocked, err := env.ArchiveSession(blockedActive.ID)
	if err != nil {
		t.Fatal(err)
	}
	soon := archivedCLIEnvironment(t, repo, "lifecycle-soon")
	backdateArchive(t, soon, env.AutoDeleteAfter-12*time.Hour)
	s := dashboardLifecycleServer(t)

	body := dashboardGet(t, s, "/?view=all")
	archiveDue := env.ScheduleLifecycle(active, time.Now()).DueAt
	deleteDue := env.ScheduleLifecycle(blocked, time.Now()).DueAt
	for _, want := range []string{
		"Auto-archive", `datetime="` + archiveDue + `"`,
		"Auto-delete", `datetime="` + deleteDue + `"`,
		"Deletion blocked", blocked.Repositories[0].Name + " has uncommitted or untracked changes",
		`class="card env-row catalog-row cleanup-blocked"`, `data-state="cleanup-blocked"`,
		`data-state="due-soon"`, `value="cleanup-blocked"`, `value="due-soon"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("catalog is missing %q", want)
		}
	}

	for _, tc := range []struct {
		query     string
		want, not []string
	}{
		{"view=all&status=cleanup-blocked", []string{blocked.ID}, []string{active.ID, soon.ID}},
		{"view=all&status=due-soon", []string{soon.ID}, []string{active.ID, blocked.ID}},
		{"view=all&status=healthy&status=cleanup-blocked", []string{active.ID, blocked.ID}, []string{soon.ID}},
		{"view=all&exclude_state=cleanup-blocked", []string{active.ID, soon.ID}, []string{blocked.ID}},
	} {
		body := dashboardGet(t, s, "/?"+tc.query)
		for _, id := range tc.want {
			if !strings.Contains(body, id) {
				t.Errorf("%s: missing %s", tc.query, id)
			}
		}
		for _, id := range tc.not {
			if strings.Contains(body, id) {
				t.Errorf("%s: listed %s", tc.query, id)
			}
		}
	}
}

func TestDashboardKeepActiveDefersAutomaticArchive(t *testing.T) {
	archiveCLIHome(t)
	session, _, err := env.CreateSession("idle-dashboard", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	backdateManifest(t, filepath.Join(env.SessionPath(session.ID), ".xwing"), archiveWindow(t)+24*time.Hour, "created_at", "updated_at", "last_entered_at")
	s := dashboardLifecycleServer(t)
	detail := "/?session=" + session.ID + "&tab=overview"
	if body := dashboardGet(t, s, detail); !strings.Contains(body, "due now") || !strings.Contains(body, `value="keep-active"`) {
		t.Fatalf("idle environment is not shown as due: %s", body)
	}
	job, location := dashboardPost(t, s, url.Values{"action": {"keep-active"}, "session": {session.ID}, "tab": {"overview"}})
	if job.State != "succeeded" || !strings.Contains(job.Output, "archives automatically after") {
		t.Fatalf("keep active: %+v", job)
	}
	if location.Query().Get("session") != session.ID {
		t.Fatalf("keep active returned to %s", location)
	}
	current, err := env.FindSession("id:" + session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if l := env.AssessLifecycle(current, time.Now()); l.Due {
		t.Fatalf("recorded activity did not defer archiving: %+v", l)
	}
	if body := dashboardGet(t, s, detail); strings.Contains(body, "due now") || (!strings.Contains(body, "in 13d") && !strings.Contains(body, "in 14d")) {
		t.Fatalf("detail does not show the deferred archive: %s", body)
	}
	events, err := env.ReadEvents(session.ID, time.Time{}, 1)
	if err != nil || len(events) != 1 || events[0].Details["via"] != "dashboard.keep-active" {
		t.Fatalf("keep active event: %+v %v", events, err)
	}
}

func TestDashboardCleanupPreviewsThenAppliesAfterConfirmation(t *testing.T) {
	repo := archiveCLIHome(t)
	safe := archivedCLIEnvironment(t, repo, "cleanup-safe")
	dirtyActive := activeCLIEnvironment(t, repo, "cleanup-dirty")
	if err := os.WriteFile(filepath.Join(dirtyActive.Repositories[0].Path, "notes.txt"), []byte("draft\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirty, err := env.ArchiveSession(dirtyActive.ID)
	if err != nil {
		t.Fatal(err)
	}
	recent := archivedCLIEnvironment(t, repo, "cleanup-recent")
	backdateArchive(t, safe, env.AutoDeleteAfter+time.Hour)
	backdateArchive(t, dirty, env.AutoDeleteAfter+time.Hour)
	binary := buildXwing(t)
	s := dashboardLifecycleServer(t)
	s.previewBinary = binary
	s.run = func(ctx context.Context, args []string) (string, error) {
		return dashboardCLIOutput(ctx, binary, args)
	}

	var preview dashboardGCPreview
	if err := json.Unmarshal([]byte(dashboardGet(t, s, "/gc-preview")), &preview); err != nil {
		t.Fatal(err)
	}
	byID := map[string]env.LifecycleCandidate{}
	for _, c := range preview.Candidates {
		byID[c.SessionID] = c
	}
	if preview.Summary.Scanned != 3 || preview.Summary.Eligible != 1 || preview.Summary.Blocked != 1 || preview.Summary.Applied {
		t.Fatalf("preview summary: %+v", preview.Summary)
	}
	if c := byID[safe.ID]; c.Action != env.LifecycleDelete || !c.Eligible() {
		t.Fatalf("safe archive: %+v", c)
	}
	if c := byID[dirty.ID]; c.Blocked != env.BlockedDirty || len(c.Blockers) == 0 {
		t.Fatalf("dirty archive: %+v", c)
	}
	if _, listed := byID[recent.ID]; listed {
		t.Fatal("recent archive is listed as due")
	}
	if _, err := os.Stat(safe.Path); err != nil {
		t.Fatalf("preview changed the safe archive: %v", err)
	}

	for _, confirmation := range []string{"", "apply", "DELETE"} {
		values := url.Values{"csrf": {s.csrf}, "action": {"gc"}, "confirmation": {confirmation}}
		r := httptest.NewRequest(http.MethodPost, "http://localhost/actions", strings.NewReader(values.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("confirmation %q: %d", confirmation, w.Code)
		}
	}
	if _, err := os.Stat(safe.Path); err != nil {
		t.Fatalf("unconfirmed cleanup changed the safe archive: %v", err)
	}

	job, location := dashboardPost(t, s, url.Values{"action": {"gc"}, "confirmation": {"APPLY"}, "return": {"/?view=archived"}})
	if job.State != "succeeded" || !strings.Contains(job.Output, "deleted") || !strings.Contains(job.Output, "blocked delete") {
		t.Fatalf("cleanup job: %+v", job)
	}
	if location.Query().Get("view") != "archived" {
		t.Fatalf("cleanup returned to %s", location)
	}
	if _, err := os.Stat(safe.Path); !os.IsNotExist(err) {
		t.Fatalf("safe archive remains: %v", err)
	}
	for _, kept := range []env.Session{dirty, recent} {
		if _, err := os.Stat(kept.Path); err != nil {
			t.Fatalf("cleanup removed %s: %v", kept.Name, err)
		}
	}
}
