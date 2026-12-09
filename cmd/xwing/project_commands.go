package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/appnet"
	"github.com/wingstack-dev/xwing/internal/candidate"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

type projectSelection struct {
	path, session, repo, profile string
}

func (s *projectSelection) flags(output *string) map[string]*string {
	return map[string]*string{"path": &s.path, "session": &s.session, "repo": &s.repo, "profile": &s.profile, "o": output}
}

func (s projectSelection) open() (projectenv.Project, error) {
	if s.path != "" && s.session != "" {
		return projectenv.Project{}, fmt.Errorf("choose --path or --session, not both")
	}
	if s.repo != "" && s.session == "" {
		return projectenv.Project{}, fmt.Errorf("--repo requires --session")
	}
	path := s.path
	if s.session != "" {
		session, err := env.FindSession(s.session)
		if err != nil {
			return projectenv.Project{}, err
		}
		repo, err := selectSessionRepo(session, s.repo)
		if err != nil {
			return projectenv.Project{}, err
		}
		path = repo.Path
	}
	root, err := projectenv.Discover(path)
	if err != nil {
		return projectenv.Project{}, err
	}
	return projectenv.Open(root, "", s.profile)
}

func (s projectSelection) commandSession(project string) (env.Session, bool, error) {
	var session env.Session
	var err error
	if s.session != "" {
		session, err = env.FindSession(s.session)
	} else {
		found := false
		for dir := project; ; dir = filepath.Dir(dir) {
			if info, statErr := os.Lstat(filepath.Join(dir, ".xwing")); statErr == nil && info.Mode().IsRegular() {
				found = true
				break
			} else if statErr != nil && !os.IsNotExist(statErr) {
				return session, false, statErr
			}
			if dir == filepath.Dir(dir) {
				break
			}
		}
		if !found {
			return session, false, nil
		}
		session, err = env.SessionForPath(project)
	}
	if err != nil {
		return session, false, fmt.Errorf("resolve active environment (restore archived environments before execution): %w", err)
	}
	if session.Status == "archived" {
		return session, false, fmt.Errorf("environment is archived; restore it before execution")
	}
	for _, repo := range session.Repositories {
		real, resolveErr := filepath.EvalSymlinks(repo.Path)
		if resolveErr == nil && sameOrInside(project, real) {
			return session, true, nil
		}
	}
	return session, false, fmt.Errorf("project is no longer attached to the selected environment")
}

func projectSessionLease(session env.Session) (func(), error) {
	store := candidate.Store{Root: filepath.Join(env.Home(), "candidates")}
	return store.Lock(candidateSession(session), false)
}

func applicationArgs(args []string) (options, child []string) {
	for i, arg := range args {
		if arg == "--" {
			return append([]string(nil), args[:i]...), append([]string(nil), args[i+1:]...)
		}
	}
	return append([]string(nil), args...), nil
}

const projectCommandsHelp = `Repository commands declared in .xwing-env.yaml.

Usage:
  xwing app install|build|test|run [--path <project> | --session <environment> [--repo <name>]] [--profile <profile>] [--dry-run] [-- <arguments...>]
  xwing app run --command <name> [selection flags] [--dry-run] [-- <arguments...>]
  xwing app run --detach [--name <name>] [selection flags] [-- <arguments...>]
  xwing app run --all [--session <environment>] [--profile <profile>]
  xwing app commands [selection flags] [--name <name>] [--limit <number>]

Selection flags are --path, --session, --repo and --profile. Without --path
or --session, use the nearest project declaration within the current repository.
--repo selects one repository in a multi-repository environment.

Common verbs invoke the matching declared command. Custom names use
run --command. Arguments after -- are appended literally to the declared argv.
Commands use their project-relative dir and the selected profile environment.
Required profile values must be available. Execution does not implicitly
refresh dependencies or install a candidate tool.

--detach starts an owned background process in an active environment. Its name
defaults to the project name (plus the command name for custom commands). Use
xwing app list to discover it, and xwing app --help for inspection, stop, and logs.

--dry-run resolves the command and configuration without executing it.
Declared app settings supply local ports and connections in an environment.
Those applications run detached by default. At an environment root, or with
--session and no --repo, run starts all declared applications. --all also
selects them from a repository directory. Existing matching runs are reused.
Application previews do not allocate ports; URLs are reported after startup.
commands lists at most 40 definitions; --limit 0 lists all. --name shows one
definition including its argv. Keep secrets in the profile environment.
-o, --output pretty|json|plain selects output. JSON execution streams output
and exit records; plain and terminal execution preserve child streams.
`

func printProjectCommandsHelp(output string) error {
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": projectCommandsHelp})
	}
	_, err := fmt.Fprint(os.Stdout, projectCommandsHelp)
	return err
}

type projectCommandRecord struct {
	Kind        string   `json:"kind"`
	Name        string   `json:"name"`
	Project     string   `json:"project,omitempty"`
	Profile     string   `json:"profile,omitempty"`
	Description string   `json:"description,omitempty"`
	Dir         string   `json:"dir"`
	Argv        []string `json:"argv,omitempty"`
	DryRun      bool     `json:"dry_run,omitempty"`
	Detached    bool     `json:"detached,omitempty"`
	RunName     string   `json:"run_name,omitempty"`
	Network     string   `json:"network,omitempty"`
}

func printCommandPreview(record projectCommandRecord, output string) error {
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(record)
	}
	_, err := fmt.Fprintf(os.Stdout, "%s (%s/%s) in %s\nargv: %q\n", record.Name, record.Project, record.Profile, record.Dir, record.Argv)
	if err == nil && record.Network != "" {
		_, err = fmt.Fprintln(os.Stdout, "network:", record.Network)
	}
	return err
}

func cmdProjectAction(action string, args []string) error {
	options, extra := applicationArgs(args)
	var selection projectSelection
	var output string
	custom := action
	var help, dryRun, detach, all bool
	var runName string
	flags := selection.flags(&output)
	if action == "run" {
		flags["command"] = &custom
		flags["name"] = &runName
	}
	bools := map[string]*bool{"help": &help, "h": &help, "dry-run": &dryRun}
	if action == "run" {
		bools["detach"] = &detach
		bools["all"] = &all
	}
	rest, err := extractFlags(options, flags, bools)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("%s: application arguments must follow --", action)
	}
	if help {
		return printProjectCommandsHelp(output)
	}
	if custom == "" {
		return fmt.Errorf("--command needs a declared command name")
	}
	name := custom
	if all && name != "run" {
		return fmt.Errorf("--all starts declared applications; it cannot select a custom command")
	}
	if action == "run" && name == "run" {
		session, group, err := applicationGroupSession(selection, all)
		if err != nil {
			return err
		}
		if group {
			projects, err := environmentApplications(session, selection.profile)
			if err != nil {
				return err
			}
			if len(projects) > 0 || all {
				if runName != "" {
					return fmt.Errorf("configured applications use their project names; --name is for other detached commands")
				}
				return runConfiguredApplications(session, projects, selection.profile, extra, output, dryRun)
			}
		}
	}
	project, err := selection.open()
	if err != nil {
		return err
	}
	if action == "run" && name == "run" && project.AppEnabled() {
		session, managed, err := selection.commandSession(project.Path)
		if err != nil {
			return err
		}
		if !managed {
			return fmt.Errorf("configured applications need an active Xwing environment; select one with --session")
		}
		if runName != "" {
			return fmt.Errorf("configured applications use their project names; --name is for other detached commands")
		}
		return runConfiguredApplications(session, []projectenv.Project{project}, selection.profile, extra, output, dryRun)
	}
	if runName != "" && !detach {
		return fmt.Errorf("--name requires --detach")
	}
	dir, argv, err := project.Command(name, extra)
	if err != nil {
		return err
	}
	resolved, err := project.Resolve(projectenv.Environment(gitenv.Environ()))
	if err != nil {
		return err
	}
	networkBuild := name == "build" && project.AppEnabled()
	if networkBuild {
		if err := checkApplicationRequirements(resolved, project.Manifest.App); err != nil {
			return err
		}
	}
	if err := resolved.Check(); err != nil && !networkBuild {
		return err
	}
	if detach {
		session, managed, err := selection.commandSession(project.Path)
		if err != nil {
			return err
		}
		if !managed || session.Status == "archived" {
			return fmt.Errorf("detached runs require an active Xwing environment")
		}
	}
	if dryRun {
		record := projectCommandRecord{Kind: "command", Name: name, Project: project.Manifest.Project, Profile: project.Profile, Dir: dir, Argv: argv, DryRun: true, Detached: detach, RunName: runName}
		if networkBuild {
			record.Network = "allocate on execution in an environment"
		}
		return printCommandPreview(record, output)
	}
	mode := output
	if mode == "" {
		mode = "pretty"
		if wantJSON(output) {
			mode = "json"
		}
	}
	session, managed, err := selection.commandSession(project.Path)
	if err != nil {
		return err
	}
	if managed {
		unlock, err := projectSessionLease(session)
		if err != nil {
			return err
		}
		defer unlock()
		if _, _, err := (projectSelection{session: "id:" + session.ID}).commandSession(project.Path); err != nil {
			return err
		}
	}
	var network *appnet.Plan
	if networkBuild && managed {
		projects, err := environmentApplications(session, selection.profile)
		if err != nil {
			return err
		}
		plan, err := resolveApplicationNetwork(session, projects)
		if err != nil {
			return err
		}
		if err := applyApplicationNetwork(&resolved, plan.Environment[project.Manifest.Project]); err != nil {
			return err
		}
		network = &plan
	}
	if err := resolved.Check(); err != nil {
		return err
	}
	if detach {
		record, err := startApplicationRun(session, project, name, runName, dir, argv, resolved.Environ(), network)
		if record.ID != "" {
			if writeErr := printApplicationRun(record, output, true); writeErr != nil {
				return writeErr
			}
		}
		return err
	}
	start := time.Now()
	execErr := executeProjectCommand(projectCommandContext, dir, resolved.Environ(), argv, mode, !managed)
	if managed && (action == "test" || action == "build" || action == "run") {
		recordForegroundAppCommand(session, project, action, name, time.Since(start), execErr)
	}
	return execErr
}

func recordForegroundAppCommand(session env.Session, project projectenv.Project, verb, commandName string, duration time.Duration, execErr error) {
	repoName := project.Manifest.Project
	repoPath := project.Path
	for _, repo := range session.Repositories {
		if real, err := filepath.EvalSymlinks(repo.Path); err == nil && sameOrInside(project.Path, real) {
			repoName = repo.Name
			repoPath = repo.Path
			break
		}
	}
	exitCode := 0
	if execErr != nil {
		var code projectCommandExitError
		if errors.As(execErr, &code) {
			exitCode = int(code)
		} else {
			exitCode = -1
		}
	}
	details := map[string]string{
		"verb":        verb,
		"command":     commandName,
		"exit_code":   strconv.Itoa(exitCode),
		"duration_ms": strconv.FormatInt(duration.Milliseconds(), 10),
	}
	if head, dirty, ok := env.InspectWorktreeState(repoPath); ok {
		details["head_revision"] = head
		details["dirty"] = strconv.FormatBool(dirty)
	}
	_, _ = env.RecordEvent(session.ID, "app.command", repoName, details)
}

func cmdProjectCommands(args []string) error {
	options, child := applicationArgs(args)
	var selection projectSelection
	var output, name string
	limitText := "40"
	var help bool
	flags := selection.flags(&output)
	flags["name"], flags["limit"] = &name, &limitText
	rest, err := extractFlags(options, flags, map[string]*bool{"help": &help, "h": &help})
	if err != nil {
		return err
	}
	if len(rest) != 0 || len(child) != 0 {
		return fmt.Errorf("commands does not take application arguments")
	}
	limit, err := strconv.Atoi(limitText)
	if err != nil || limit < 0 {
		return fmt.Errorf("--limit must be a nonnegative integer")
	}
	if help {
		return printProjectCommandsHelp(output)
	}
	project, err := selection.open()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(project.Manifest.Commands))
	if name != "" {
		if _, ok := project.Manifest.Commands[name]; !ok {
			return fmt.Errorf("command %q is not declared in %s", name, projectenv.ManifestName)
		}
		names = append(names, name)
	} else {
		for name := range project.Manifest.Commands {
			names = append(names, name)
		}
		sort.Strings(names)
	}
	total := len(names)
	if limit > 0 && len(names) > limit {
		names = names[:limit]
	}
	encoder := json.NewEncoder(os.Stdout)
	for _, item := range names {
		command := project.Manifest.Commands[item]
		dir := command.Dir
		if dir == "" {
			dir = "."
		}
		record := projectCommandRecord{Kind: "command", Name: item, Description: command.Description, Dir: dir}
		if name != "" {
			record.Argv = command.Argv
		}
		if wantJSON(output) {
			if err := encoder.Encode(record); err != nil {
				return err
			}
		} else if output == "plain" && name == "" {
			fmt.Fprintln(os.Stdout, item)
		} else {
			fmt.Fprintf(os.Stdout, "%s\t%s\t%s\n", item, dir, strings.ReplaceAll(command.Description, "\n", " "))
			if name != "" {
				fmt.Fprintf(os.Stdout, "argv: %q\n", command.Argv)
			}
		}
	}
	if total > len(names) {
		if wantJSON(output) {
			return encoder.Encode(map[string]any{"kind": "command-summary", "total": total, "shown": len(names), "hint": "use --limit 0 to list all commands"})
		}
		fmt.Fprintf(os.Stderr, "showing %d of %d commands; use --limit 0 to list all\n", len(names), total)
	}
	return nil
}
