package main

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

type dashboardPage struct {
	CatalogURL           string
	SelectedStates       []string
	SelectedRepositories []string
	Sort                 string
	View                 string
	Repository           string
	Branch               string
	Ticket               string
	Updated              string
	Repositories         []string
	Visible              []dashboardSession
	ActiveCount          int
	ArchivedCount        int
	VisibleTotal         int
	First                int
	Last                 int
	ClearURL             string
	FilterChips          []dashboardFilterChip
	ExcludedState        string
	RepositoryCount      int
	Excluded             string
	States               []string
	Query                string
	Status               string
	Page                 int
	Total                int
	ArchivedTotal        int
	PreviousURL          string
	NextURL              string
	Sessions             []dashboardSession
	Archived             []dashboardSession
	Selected             *dashboardDetail
	Tab                  string
	Warnings             []string
}

type dashboardSession struct {
	env.Session
	Health string
}

type dashboardDetail struct {
	ActualBranches map[string]string
	dashboardSession
	Report      healthReport
	Candidates  []candidateView
	Installers  []candidateInstaller
	Commands    []dashboardCommand
	Runs        []apprun.Record
	Events      []env.Event
	Logs        []apprun.LogRecord
	SelectedRun string
	Links       []workspaceLink
	// Notes lists the note journal newest first.
	Notes []env.Annotation
	// Derived holds the agent sessions and branch commits read from the
	// activity log and Git.
	Derived derivedMetadata
}

type dashboardCommand struct {
	Repository  string
	Name        string
	Description string
	Profiles    []string
}

func dashboardRead(ctx context.Context, values url.Values) (dashboardPage, error) {
	page := dashboardPage{Tab: values.Get("tab")}
	switch page.Tab {
	case "overview", "repositories", "apps", "tools", "activity":
	case "":
		page.Tab = "overview"
	default:
		return page, fmt.Errorf("unknown dashboard tab")
	}
	sessions, err := env.InspectSessions()
	if err != nil {
		return page, err
	}
	archived, err := env.ListArchived()
	if err != nil {
		page.Warnings = append(page.Warnings, err.Error())
	}
	if err := dashboardCatalog(&page, values, sessions, archived, time.Now()); err != nil {
		return page, err
	}
	ref := values.Get("session")
	if ref == "" {
		return page, nil
	}
	if err := ctx.Err(); err != nil {
		return page, err
	}
	session, err := env.InspectSessionStatus(ref)
	if err != nil {
		return page, err
	}
	session.Path = env.SessionStoragePath(session)
	session.ExchangePath = filepath.Join(session.Path, ".exchange")
	session.EvidencePath = env.ResolveSessionEvidencePath(session.ID)
	session.ScratchPath = filepath.Join(session.Path, env.EnvScratchDirName)
	detail := &dashboardDetail{dashboardSession: dashboardSession{session, sessionHealth(session)}}
	page.Selected = detail
	warn := func(err error) {
		if err != nil {
			page.Warnings = append(page.Warnings, err.Error())
		}
	}
	if page.Tab == "overview" || page.Tab == "repositories" {
		detail.Report = inspectHealth(session)
		detail.ActualBranches = make(map[string]string)
		for _, repo := range session.Repositories {
			branch, e := gitOutput(repo.Path, "branch", "--show-current")
			if e != nil {
				warn(fmt.Errorf("%s: read current branch: %w", repo.Name, e))
				continue
			}
			if branch == "" {
				branch = "detached HEAD"
			}
			detail.ActualBranches[repo.Path] = branch
		}
	}
	if page.Tab == "overview" {
		cfg, e := config.Load()
		warn(e)
		detail.Links = resolveWorkspaceLinks(session, cfg)
		detail.Notes = slices.Clone(session.Notes)
		slices.Reverse(detail.Notes)
		detail.Derived = buildSwitchIndex([]env.Session{session}).derived[session.ID]
		lifecycle := env.AssessLifecycle(session, time.Now())
		detail.Lifecycle = &lifecycle
	}
	if page.Tab == "overview" || page.Tab == "activity" {
		detail.Events, err = env.ReadEvents(session.ID, time.Time{}, 50)
		warn(err)
	}
	if page.Tab == "tools" {
		store, e := candidateStore()
		if e != nil {
			warn(e)
		} else {
			detail.Candidates, err = candidateViews(session, store)
			warn(err)
		}
		discovery := discoverCandidateInstallers(session)
		detail.Installers = discovery.Installers
		page.Warnings = append(page.Warnings, discovery.Warnings...)
		if discovery.Omitted > 0 {
			page.Warnings = append(page.Warnings, fmt.Sprintf("%d more tool installers are available in attached repository declarations.", discovery.Omitted))
		}
	}
	if page.Tab == "apps" || page.Tab == "overview" {
		detail.Runs, err = appRunStore().List(session.ID)
		warn(err)
		sort.Slice(detail.Runs, func(i, j int) bool { return detail.Runs[i].CreatedAt.After(detail.Runs[j].CreatedAt) })
		if len(detail.Runs) > 40 {
			detail.Runs = detail.Runs[:40]
			page.Warnings = append(page.Warnings, "Showing the 40 most recent application runs.")
		}
	}
	if page.Tab == "apps" {
		for _, repo := range session.Repositories {
			if err := ctx.Err(); err != nil {
				return page, err
			}
			present, e := projectenv.ManifestPresent(repo.Path)
			if e != nil {
				warn(e)
				continue
			}
			if !present {
				continue
			}
			project, e := projectenv.Open(repo.Path, "", "")
			if e != nil {
				warn(e)
				continue
			}
			names := make([]string, 0, len(project.Manifest.Commands))
			for name := range project.Manifest.Commands {
				names = append(names, name)
			}
			sort.Strings(names)
			for _, name := range names {
				detail.Commands = append(detail.Commands, dashboardCommand{repo.Name, name, project.Manifest.Commands[name].Description, project.Manifest.Profiles})
			}
		}
		if run := values.Get("run"); run != "" {
			record, e := appRunStore().Status(session.ID, run)
			if e != nil {
				warn(e)
			} else {
				detail.SelectedRun = record.ID
				warn(apprun.ReadLogs(ctx, record.LogPath, apprun.LogOptions{Limit: 80}, func(line apprun.LogRecord) error { detail.Logs = append(detail.Logs, line); return nil }))
			}
		}
	}
	return page, nil
}
