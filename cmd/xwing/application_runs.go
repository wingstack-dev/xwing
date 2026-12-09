package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/appnet"
	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

func appRunStore() apprun.Store { return apprun.Store{Root: env.ApplicationRunsRoot()} }

func superviseApplicationRun(args []string) error {
	var root, session, run string
	rest, err := extractFlags(args, map[string]*string{"root": &root, "session": &session, "run": &run}, nil)
	if err != nil {
		return err
	}
	if len(rest) != 0 || root == "" || session == "" || run == "" {
		return fmt.Errorf("invalid supervisor invocation")
	}
	return (apprun.Store{Root: root}).Supervise(projectCommandContext, os.Stdin)
}

const applicationRunsHelp = `Managed application runs in an Xwing environment.

Usage:
  xwing app run [--all] [--session <environment>] [--repo <name>]
  xwing app run --detach [--name api] [--session <environment>] [--repo <name>] [--profile <profile>] [-- <arguments>]
  xwing app list [--session <environment>] [--repo <name>] [--limit 40]
  xwing app show --run <id-or-name> [--session <environment>]
  xwing app stop --run <id-or-name> [--session <environment>]
  xwing app stop --all [--session <environment>]
  xwing app logs --run <id-or-name> [--session <environment>] [--follow]
                  [--since <duration-or-RFC3339>] [--stream stdout|stderr]
                  [--level <level>] [--search <literal-text>] [--limit 40]

Without --session, use the enclosing environment. Detached runs require an
active environment; ordinary foreground commands also work in main checkouts.
A name identifies the latest run using it. An active name cannot be replaced;
stop it first. Immutable run IDs select older runs. show exposes full metadata.
Archived environments remain readable by immutable ID or number.

Configured applications run detached and receive their declared local ports and
connections automatically. Their URLs appear in run output and listings. Ordinary
commands use profile values and need --detach for managed execution.
Running means the process started, not that an application is ready.
Commands must remain in the foreground; Xwing owns detachment.
Stop managed runs before archiving or removing their environment.

Logs retain stdout/stderr with capture timestamps, in two files of at most
10 MiB each. Oversized lines are split into bounded records. Filters run before
the tail limit; --limit 0 reads all retained records. --since uses capture time.
--level matches an explicit JSON level/severity, never an inferred plain-text
severity. --search is a case-sensitive substring. Follow drains final output
when the run ends, or stops on interruption. Rotated-away history is unavailable.

Run metadata and logs are private files outside worktrees. Resolved environment
values are not stored. Arguments and application output may contain sensitive
values; pass secrets through profiles and keep them out of application logs.
-o, --output pretty|json|plain overrides terminal detection. Plain listings and
mutations print run IDs; plain logs print application output. JSON is NDJSON.
`

func printRunsHelp(output string) error {
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": applicationRunsHelp})
	}
	_, err := fmt.Fprint(os.Stdout, applicationRunsHelp)
	return err
}

func runSession(ref string) (env.Session, error) {
	if ref == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return env.Session{}, err
		}
		s, err := env.SessionForPath(cwd)
		if err != nil {
			return s, fmt.Errorf("select an environment with --session: %w", err)
		}
		return s, nil
	}
	s, err := env.FindSession(ref)
	if err == nil {
		return s, nil
	}
	archives, listErr := env.ListArchived()
	if listErr != nil {
		return env.Session{}, listErr
	}
	id := strings.TrimPrefix(ref, "id:")
	for _, item := range archives {
		if item.ID == id || strconv.Itoa(item.Number) == ref {
			recordArchivedAgentPresence(item)
			return item, nil
		}
	}
	return env.Session{}, err
}

func startApplicationRun(session env.Session, project projectenv.Project, command, name, dir string, argv, environment []string, network *appnet.Plan) (apprun.Record, error) {
	if name == "" {
		name = project.Manifest.Project
		if command != "run" {
			name += "-" + command
		}
	}
	var repository string
	for _, repo := range session.Repositories {
		real, err := filepath.EvalSymlinks(repo.Path)
		if err == nil && sameOrInside(project.Path, real) {
			repository = repo.Name
			break
		}
	}
	if repository == "" {
		return apprun.Record{}, fmt.Errorf("project is no longer attached to the environment")
	}
	manager, err := os.Executable()
	if err != nil {
		return apprun.Record{}, err
	}
	envRoot, err := filepath.EvalSymlinks(env.SessionPath(session.ID))
	if err != nil {
		return apprun.Record{}, err
	}
	spec := apprun.Spec{Name: name, SessionID: session.ID, SessionNumber: session.Number, EnvRoot: envRoot, Repo: repository, Project: project.Manifest.Project, Profile: project.Profile, Command: command, Dir: dir, Argv: argv, Environment: environment, LeaseRoot: filepath.Join(env.Home(), "candidates")}
	if network != nil {
		spec.NetworkPlan = network.ID
		spec.URLs = applicationURLs(network, project.Manifest.Project)
	}
	return appRunStore().Start(projectCommandContext, manager, spec)
}

func printApplicationRun(record apprun.Record, output string, detail bool) error {
	if wantJSON(output) {
		if detail {
			return json.NewEncoder(os.Stdout).Encode(struct {
				Kind string `json:"kind"`
				apprun.Record
			}{"application_run", record})
		}
		return json.NewEncoder(os.Stdout).Encode(struct {
			Kind      string            `json:"kind"`
			ID        string            `json:"id"`
			Name      string            `json:"name"`
			Repo      string            `json:"repo"`
			Status    string            `json:"status"`
			PID       int               `json:"pid,omitempty"`
			ExitCode  *int              `json:"exit_code,omitempty"`
			StartedAt time.Time         `json:"started_at,omitzero"`
			URLs      map[string]string `json:"urls,omitempty"`
		}{"application_run", record.ID, record.Name, record.Repo, record.Status, record.PID, record.ExitCode, record.StartedAt, record.URLs})
	}
	if output == "plain" {
		_, err := fmt.Fprintln(os.Stdout, record.ID)
		return err
	}
	_, err := fmt.Fprintf(os.Stdout, "%s\t%s\t%s\t%s\n", record.ID, record.Name, record.Status, record.Repo)
	names := make([]string, 0, len(record.URLs))
	for name := range record.URLs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(os.Stdout, "%s: %s\n", name, record.URLs[name])
	}
	if err == nil && detail {
		_, err = fmt.Fprintf(os.Stdout, "logs: %s\n", record.LogPath)
		if record.Error != "" {
			fmt.Fprintln(os.Stdout, record.Error)
		}
	}
	return err
}

func cmdApplicationRuns(args []string) error {
	action := "list"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		action, args = args[0], args[1:]
	}
	if action != "list" && action != "show" && action != "stop" && action != "logs" {
		return fmt.Errorf("app supports list, show, stop, and logs")
	}
	args = append([]string{}, args...)
	var ref, repo, run, output, since, stream, level, search string
	limitText := "40"
	var help, all, follow bool
	values := map[string]*string{"session": &ref, "repo": &repo, "o": &output}
	bools := map[string]*bool{"h": &help, "help": &help}
	if action != "list" {
		values["run"] = &run
	}
	if action == "stop" {
		bools["all"] = &all
	}
	if action == "logs" {
		values["since"] = &since
		values["stream"] = &stream
		values["level"] = &level
		values["search"] = &search
		bools["follow"] = &follow
	}
	if action == "list" || action == "logs" {
		values["limit"] = &limitText
	}
	rest, err := extractFlags(args, values, bools)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("select runs with --run and environments with --session")
	}
	if help {
		return printRunsHelp(output)
	}
	limit, err := strconv.Atoi(limitText)
	if err != nil || limit < 0 || limit > 10000 {
		return fmt.Errorf("--limit must be between 0 and 10000")
	}
	if action != "list" && ((run == "" && !all) || (run != "" && all)) {
		return fmt.Errorf("select --run, or --all for stop")
	}
	options := apprun.LogOptions{Limit: limit, Stream: stream, Level: level, Search: search, Follow: follow}
	if since != "" {
		if d, e := time.ParseDuration(since); e == nil {
			if d < 0 {
				return fmt.Errorf("--since duration must be nonnegative")
			}
			options.Since = time.Now().Add(-d)
		} else {
			options.Since, err = time.Parse(time.RFC3339Nano, since)
			if err != nil {
				return fmt.Errorf("--since needs a duration or RFC3339 timestamp")
			}
		}
	}
	if err := apprun.ValidateLogOptions(options); err != nil {
		return err
	}
	session, err := runSession(ref)
	if err != nil {
		return err
	}
	if repo != "" {
		selected, err := selectSessionRepo(session, repo)
		if err != nil {
			return err
		}
		repo = selected.Name
	}
	store := appRunStore()
	if action == "list" {
		records, err := store.List(session.ID)
		if err != nil {
			return err
		}
		filtered := records[:0]
		for _, record := range records {
			if repo == "" || record.Repo == repo {
				filtered = append(filtered, record)
			}
		}
		sort.Slice(filtered, func(i, j int) bool { return filtered[i].CreatedAt.After(filtered[j].CreatedAt) })
		total := len(filtered)
		if limit > 0 && len(filtered) > limit {
			filtered = filtered[:limit]
		}
		for _, record := range filtered {
			if err := printApplicationRun(record, output, false); err != nil {
				return err
			}
		}
		if total > len(filtered) {
			if wantJSON(output) {
				return json.NewEncoder(os.Stdout).Encode(map[string]any{"kind": "page", "total": total, "returned": len(filtered), "truncated": true, "hint": "increase --limit; --limit 0 lists all retained runs"})
			}
			if output != "plain" {
				fmt.Fprintln(os.Stdout, "More runs retained; increase --limit or use --limit 0.")
			}
		}
		return nil
	}
	if all {
		if repo != "" {
			return fmt.Errorf("--all stops the whole environment; select --run when using --repo")
		}
		records, err := store.StopSession(projectCommandContext, session.ID)
		for _, record := range records {
			if writeErr := printApplicationRun(record, output, true); writeErr != nil {
				return writeErr
			}
		}
		return err
	}
	record, err := store.Status(session.ID, run)
	if err != nil {
		return err
	}
	if repo != "" && record.Repo != repo {
		return fmt.Errorf("run does not belong to selected repository")
	}
	switch action {
	case "show":
		return printApplicationRun(record, output, true)
	case "stop":
		record, err = store.Stop(projectCommandContext, session.ID, record.ID)
		if record.ID != "" {
			if writeErr := printApplicationRun(record, output, true); writeErr != nil {
				return writeErr
			}
		}
		return err
	case "logs":
		summary := apprun.LogSummary{}
		options.Summary = &summary
		options.Done = func() (bool, error) { latest, err := store.Status(session.ID, record.ID); return !latest.Active(), err }
		encoder := json.NewEncoder(os.Stdout)
		err = apprun.ReadLogs(projectCommandContext, record.LogPath, options, func(line apprun.LogRecord) error {
			if wantJSON(output) {
				return encoder.Encode(struct {
					Kind  string `json:"kind"`
					RunID string `json:"run_id"`
					apprun.LogRecord
				}{"application_log", record.ID, line})
			}
			text := line.Text
			if line.Encoding == "base64" {
				data, err := base64.StdEncoding.DecodeString(line.Data)
				if err != nil {
					return err
				}
				text = string(data)
			}
			if output == "plain" {
				_, err := fmt.Fprint(os.Stdout, text)
				return err
			}
			_, err := fmt.Fprintf(os.Stdout, "%s [%s] %s", line.Time.Format(time.RFC3339), line.Stream, text)
			if err == nil && !strings.HasSuffix(text, "\n") {
				_, err = fmt.Fprintln(os.Stdout)
			}
			return err
		})
		if err != nil {
			return err
		}
		if !follow && summary.Truncated {
			if wantJSON(output) {
				return encoder.Encode(struct {
					Kind string `json:"kind"`
					apprun.LogSummary
				}{"log_summary", summary})
			}
			if output != "plain" {
				fmt.Fprintln(os.Stdout, "Earlier matching logs retained; increase --limit or use --limit 0.")
			}
		}
		return nil
	}
	return nil
}
