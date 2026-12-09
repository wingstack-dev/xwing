package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestDashboardReadsLiveRepositoryAndDeclaredCommands(t *testing.T) {
	repo := archiveCLIHome(t)
	session, _, err := env.CreateSession("dashboard-read", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = env.AddRepository(session.ID, repo, "dashboard-read", "main")
	if err != nil {
		t.Fatal(err)
	}
	worktree := session.Repositories[0].Path
	manifest := "project: fixture\nprofiles: [local]\ncommands:\n  check:\n    argv: [\"true\"]\n    description: Check fixture\n"
	if err := os.WriteFile(filepath.Join(worktree, ".xwing-env.yaml"), []byte(manifest), 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := dashboardRead(context.Background(), url.Values{"session": {session.ID}, "tab": {"repositories"}})
	if err != nil {
		t.Fatal(err)
	}
	if page.Selected == nil || !page.Selected.Repositories[0].Dirty || page.Selected.Report.Dirty != 1 || page.Selected.ActualBranches[worktree] != "dashboard-read" {
		t.Fatalf("live status: %+v", page.Selected)
	}
	gitForEnvCLI(t, worktree, "switch", "-c", "changed-outside-xwing")
	page, err = dashboardRead(context.Background(), url.Values{"session": {session.ID}, "tab": {"repositories"}})
	if err != nil {
		t.Fatal(err)
	}
	if page.Selected.ActualBranches[worktree] != "changed-outside-xwing" || page.Selected.Repositories[0].Branch != "dashboard-read" || page.Selected.Path != env.SessionPath(session.ID) {
		t.Fatalf("expected and actual branches or path were lost: %+v", page.Selected)
	}
	page, err = dashboardRead(context.Background(), url.Values{"session": {session.ID}, "tab": {"apps"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Selected.Commands) != 1 || page.Selected.Commands[0].Name != "check" || page.Selected.Commands[0].Repository != session.Repositories[0].Name {
		t.Fatalf("commands: %+v warnings=%v", page.Selected.Commands, page.Warnings)
	}
	if len(page.Selected.Candidates) != 0 || len(page.Selected.Report.Checks) != 0 {
		t.Fatal("apps page loaded unrelated detail")
	}
}

func TestDashboardSeparatesArchivedEnvironments(t *testing.T) {
	archiveCLIHome(t)
	s, _, err := env.CreateSession("archived-dashboard", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = env.ArchiveSession(s.ID); err != nil {
		t.Fatal(err)
	}
	page, err := dashboardRead(context.Background(), url.Values{"view": {"archived"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Sessions) != 0 || len(page.Archived) != 1 || page.Archived[0].ID != s.ID {
		t.Fatalf("page: %+v", page)
	}
	if _, err = dashboardRead(context.Background(), url.Values{"tab": {"arbitrary"}}); err == nil {
		t.Fatal("accepted unknown tab")
	}
}

func TestDashboardPagesAndFiltersEnvironmentCatalog(t *testing.T) {
	archiveCLIHome(t)
	for i := 0; i < 53; i++ {
		name := fmt.Sprintf("dashboard-%02d", i)
		if _, _, err := env.CreateSession(name, "", env.FreshnessOff, env.PublishedDeny); err != nil {
			t.Fatal(err)
		}
	}
	page, err := dashboardRead(context.Background(), url.Values{})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 53 || len(page.Sessions) != 50 || page.NextURL == "" || page.PreviousURL != "" {
		t.Fatalf("first page: %+v", page)
	}
	page, err = dashboardRead(context.Background(), url.Values{"page": {"2"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Sessions) != 3 || page.PreviousURL == "" || page.NextURL != "" {
		t.Fatalf("second page: %+v", page)
	}
	page, err = dashboardRead(context.Background(), url.Values{"q": {"dashboard-52"}, "status": {"healthy"}})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || page.Sessions[0].Name != "dashboard-52" {
		t.Fatalf("filtered: %+v", page)
	}
}
