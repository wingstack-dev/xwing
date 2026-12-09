package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/wingstack-dev/xwing/internal/appnet"
	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

func environmentApplications(session env.Session, profile string) ([]projectenv.Project, error) {
	var projects []projectenv.Project
	for _, repo := range session.Repositories {
		present, err := projectenv.ManifestPresent(repo.Path)
		if err != nil {
			return nil, err
		}
		if !present {
			continue
		}
		project, err := projectenv.Open(repo.Path, "", "")
		if err != nil {
			return nil, err
		}
		if project.Manifest.App == nil {
			continue
		}
		if profile != "" {
			project, err = projectenv.Open(repo.Path, "", profile)
			if err != nil {
				return nil, err
			}
		}
		if project.AppEnabled() {
			projects = append(projects, project)
		}
	}
	return projects, nil
}

func applicationGroupSession(selection projectSelection, all bool) (env.Session, bool, error) {
	if all && (selection.repo != "" || selection.path != "") {
		return env.Session{}, false, fmt.Errorf("--all cannot select one --repo or --path")
	}
	if selection.repo != "" || selection.path != "" {
		return env.Session{}, false, nil
	}
	if selection.session != "" {
		session, err := env.FindSession(selection.session)
		return session, true, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return env.Session{}, false, err
	}
	session, err := env.SessionForPath(cwd)
	if err != nil {
		if all {
			return session, false, fmt.Errorf("--all needs an active environment: %w", err)
		}
		return session, false, nil
	}
	root, err := filepath.EvalSymlinks(env.SessionPath(session.ID))
	if err != nil {
		return session, false, err
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	return session, all || cwd == root, err
}

func resolveApplicationNetwork(session env.Session, projects []projectenv.Project) (appnet.Plan, error) {
	root, err := filepath.EvalSymlinks(env.SessionPath(session.ID))
	if err != nil {
		return appnet.Plan{}, err
	}
	store := appnet.Store{
		Root: filepath.Join(filepath.Dir(env.ApplicationRunsRoot()), "appnet"),
		Active: func(sessionID, project string) (bool, error) {
			runs, err := appRunStore().List(sessionID)
			if err != nil {
				return false, err
			}
			active := false
			for _, run := range runs {
				if project != "" && run.Project != project {
					continue
				}
				if run.Status == apprun.StatusUnknown {
					return false, fmt.Errorf("application %s has uncertain ownership; inspect it with xwing app show --run %s", run.Name, run.ID)
				}
				if run.Active() && run.NetworkPlan == "" {
					return false, fmt.Errorf("run %s predates this application's network plan; stop it before starting configured applications", run.ID)
				}
				active = active || run.Active()
			}
			return active, nil
		},
	}
	return store.Resolve(projectCommandContext, appnet.Request{SessionID: session.ID, EnvRoot: root, Projects: projects})
}

func applyApplicationNetwork(resolved *projectenv.Resolution, values map[string]string) error {
	for name, value := range values {
		if ambient, set := resolved.Before[name]; set && ambient != value {
			return fmt.Errorf("%s is managed by the application network; unset the conflicting environment override", name)
		}
		resolved.Values[name] = value
		for i := range resolved.Variables {
			row := &resolved.Variables[i]
			if row.Name == name {
				row.Source, row.Set, row.Missing, row.Secret = "application", true, false, false
				copy := value
				row.Value = &copy
			}
		}
	}
	return resolved.Check()
}

func checkApplicationRequirements(resolved projectenv.Resolution, app *projectenv.Application) error {
	resolved.Variables = slices.Clone(resolved.Variables)
	for i := range resolved.Variables {
		row := &resolved.Variables[i]
		if binding, ok := app.Env[row.Name]; ok && (binding.Literal == nil || *binding.Literal != "") {
			row.Missing = false
		}
		for _, port := range app.Ports {
			if port.Env == row.Name {
				row.Missing = false
			}
		}
	}
	return resolved.Check()
}

func applicationURLs(plan *appnet.Plan, project string) map[string]string {
	if plan == nil {
		return nil
	}
	urls := map[string]string{}
	for _, endpoint := range plan.Endpoints {
		if endpoint.Project == project {
			urls[endpoint.Name] = endpoint.URL
		}
	}
	return urls
}

type preparedApplication struct {
	project  projectenv.Project
	dir      string
	argv     []string
	resolved projectenv.Resolution
}

func runConfiguredApplications(session env.Session, projects []projectenv.Project, profile string, extra []string, output string, dryRun bool) error {
	if len(projects) == 0 {
		return fmt.Errorf("no applications are declared for this profile; add app settings to .xwing-env.yaml or select a repository with --repo")
	}
	if len(projects) > 1 && len(extra) > 0 {
		return fmt.Errorf("application arguments need one selected --repo")
	}
	if !dryRun {
		unlock, err := projectSessionLease(session)
		if err != nil {
			return err
		}
		defer unlock()
	}
	prepared := make([]preparedApplication, 0, len(projects))
	for _, project := range projects {
		if _, _, err := (projectSelection{session: session.ID}).commandSession(project.Path); err != nil {
			return err
		}
		dir, argv, err := project.Command("run", extra)
		if err != nil {
			return err
		}
		resolved, err := project.Resolve(projectenv.Environment(gitenv.Environ()))
		if err != nil {
			return err
		}
		if err := checkApplicationRequirements(resolved, project.Manifest.App); err != nil {
			return err
		}
		prepared = append(prepared, preparedApplication{project, dir, argv, resolved})
		if dryRun {
			if err := printCommandPreview(projectCommandRecord{Kind: "command", Name: "run", Project: project.Manifest.Project, Profile: project.Profile, Dir: dir, Argv: argv, DryRun: true, Detached: true, Network: "allocate on execution"}, output); err != nil {
				return err
			}
		}
	}
	if dryRun {
		return nil
	}
	networkProjects, err := environmentApplications(session, profile)
	if err != nil {
		return err
	}
	plan, err := resolveApplicationNetwork(session, networkProjects)
	if err != nil {
		return err
	}
	for i := range prepared {
		if err := applyApplicationNetwork(&prepared[i].resolved, plan.Environment[prepared[i].project.Manifest.Project]); err != nil {
			return err
		}
	}
	existing, err := appRunStore().List(session.ID)
	if err != nil {
		return err
	}
	var started []string
	rollback := func(cause error) error {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		for _, id := range started {
			_, err := appRunStore().Stop(ctx, session.ID, id)
			cause = errors.Join(cause, err)
		}
		return cause
	}
	for _, app := range prepared {
		var record apprun.Record
		for _, run := range existing {
			if !run.Active() || run.Project != app.project.Manifest.Project {
				continue
			}
			if run.NetworkPlan != plan.ID || run.Profile != app.project.Profile || run.Dir != app.dir || !slices.Equal(run.Argv, app.argv) {
				return rollback(fmt.Errorf("application %s is already running with different settings; stop it before restarting", run.Project))
			}
			record = run
			break
		}
		if record.ID == "" {
			record, err = startApplicationRun(session, app.project, "run", app.project.Manifest.Project, app.dir, app.argv, app.resolved.Environ(), &plan)
			if err != nil {
				if record.ID != "" {
					err = errors.Join(err, printApplicationRun(record, output, true))
				}
				return rollback(err)
			}
			started = append(started, record.ID)
		}
		if err := printApplicationRun(record, output, true); err != nil {
			return rollback(err)
		}
	}
	return nil
}
