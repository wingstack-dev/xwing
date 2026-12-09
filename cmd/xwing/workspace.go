package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/ndjson"
)

type setOptions struct {
	referencesSet                                            bool
	tickets, prs, notes                                      []string
	profile, output, joinRef, references, session            string
	current, newSession, join, profileOnly, offline, install bool
	agent                                                    bool
}

func parseSet(args []string) (setOptions, error) {
	o := setOptions{references: "all"}
	// safety: an absent -o and an explicitly empty one both leave o.output empty, so only
	// the parser can tell them apart.
	sawOutput := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		value := func() (string, error) {
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				return arg[eq+1:], nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("flag %s needs a value", arg)
			}
			i++
			return args[i], nil
		}
		key := strings.TrimLeft(strings.SplitN(arg, "=", 2)[0], "-")
		switch key {
		case "ticket", "pr", "description", "profile", "references", "session", "o", "output":
			v, err := value()
			if err != nil {
				return o, err
			}
			switch key {
			case "ticket":
				o.tickets = append(o.tickets, v)
			case "pr":
				o.prs = append(o.prs, v)
			case "description":
				o.notes = append(o.notes, v)
			case "session":
				o.session = v
			case "profile":
				o.profile = v
			case "references":
				o.references = v
				o.referencesSet = true
			case "o", "output":
				o.output, sawOutput = v, true
			}
		case "current":
			o.current = true
		case "new":
			o.newSession = true
		case "join":
			o.join = true
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				o.joinRef = arg[eq+1:]
			} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
				i++
				o.joinRef = args[i]
			}
		case "profile-only":
			o.profileOnly = true
		case "offline":
			o.offline = true
		case "agent":
			o.agent = true
		case "install":
			if arg != "--install" {
				return o, fmt.Errorf("unknown flag %q", arg)
			}
			o.install = true
		case "h", "help":
			return o, fmt.Errorf("usage: xwing env set [--session environment] [--ticket value] [--pr value] [--description text] [--profile name] [--references all|none|repo,repo] [--new|--join] [--current] [--install] [-o pretty|json|plain]")
		default:
			return o, fmt.Errorf("unknown flag %q", arg)
		}
	}
	if sawOutput {
		mode, err := resolveExplicitMode(o.output)
		if err != nil {
			return o, err
		}
		o.output = mode
	}
	if o.referencesSet && o.join {
		return o, fmt.Errorf("--references selects new environment references; pass --new instead of --join")
	}
	if o.newSession && o.join {
		return o, fmt.Errorf("--new and --join are mutually exclusive")
	}
	if o.agent && !o.join {
		o.newSession = true
	}
	return o, nil
}

func currentRepo() (string, error) {
	command := gitenv.Command("", "rev-parse", "--show-toplevel")
	command.Stderr = nil
	out, err := command.Output()
	if err != nil {
		return "", nil
	}
	return strings.TrimSpace(string(out)), nil
}

func matchingSessions(values []string) ([]env.Session, error) {
	sessions, err := env.ListSessions("")
	if err != nil {
		return nil, err
	}
	var matches []env.Session
	for _, s := range sessions {
		for _, wanted := range values {
			for _, ticket := range s.Tickets {
				if strings.EqualFold(ticket.Value, wanted) {
					matches = append(matches, s)
					goto next
				}
			}
			if strings.EqualFold(s.Ticket, wanted) {
				matches = append(matches, s)
				goto next
			}
		}
	next:
	}
	return matches, nil
}

func immutableSessionRef(id string) string { return "id:" + id }

func cmdSet(args []string) error {
	o, err := parseSet(args)
	if err != nil {
		return err
	}
	if o.session != "" {
		if o.newSession || o.join || o.profile != "" || o.profileOnly || o.agent || o.referencesSet || o.current || o.install {
			return fmt.Errorf("--session selects an existing environment; creation and join flags cannot be combined with it")
		}
		ref, err := resolveSessionReference("set", o.session, nil)
		if err != nil {
			return err
		}
		updated, err := annotateSession(ref, o.tickets, o.prs, o.notes, o.offline)
		if err != nil {
			return err
		}
		recordWorkspaceEvent(updated, "metadata.appended", "", annotationEventDetails(o))
		return printWorkspaceResult(updated, o.output, nil, nil)
	}

	if current, currentErr := env.SessionForPath("."); currentErr == nil && !o.newSession && o.joinRef == "" {
		if o.profile != "" || o.profileOnly || o.agent || o.referencesSet || o.install {
			return fmt.Errorf("--profile, --profile-only, --agent, --references, and --install only apply when creating or joining; drop them to add links or notes to environment #%03d, or pass --new to create another", current.Number)
		}
		updated, err := annotateSession(immutableSessionRef(current.ID), o.tickets, o.prs, o.notes, o.offline)
		if err != nil {
			return err
		}
		recordWorkspaceEvent(updated, "metadata.appended", "", annotationEventDetails(o))
		return printWorkspaceResult(updated, o.output, nil, nil)
	}
	if o.joinRef != "" {
		selected, err := env.FindSession(o.joinRef)
		if err != nil {
			return err
		}
		updated, err := annotateSession(immutableSessionRef(selected.ID), o.tickets, o.prs, o.notes, o.offline)
		if err != nil {
			return err
		}
		recordWorkspaceEvent(updated, "metadata.appended", "", annotationEventDetails(o))
		if o.install {
			updated, err = env.RefreshSession(immutableSessionRef(updated.ID), configuredDependencies())
		} else {
			updated, err = env.RefreshSessionWithoutInstall(immutableSessionRef(updated.ID), configuredDependencies())
		}
		if err != nil && !env.IsDependencyRefreshError(err) {
			return err
		}
		updated, _ = env.MarkEntered(immutableSessionRef(updated.ID))
		recordWorkspaceEvent(updated, "environment.entered", "", map[string]string{"via": "set.join"})
		return printWorkspaceResult(updated, o.output, nil, sessionDependencyWarnings(updated, o.install))
	}
	var matches []env.Session
	if len(o.tickets) > 0 {
		matches, err = matchingSessions(o.tickets)
		if err != nil {
			return err
		}
	}
	if len(matches) > 0 && !o.newSession {
		if !o.join {
			selected, createNew, chooseErr := chooseJoinOrCreate(matches)
			if chooseErr != nil {
				return chooseErr
			}
			if createNew {
				o.newSession = true
			} else {
				matches = []env.Session{selected}
				o.join = true
			}
		}
		if !o.newSession && len(matches) != 1 {
			return fmt.Errorf("%d environments match; select one with xwing switch, or pass --new", len(matches))
		}
		if !o.newSession {
			if o.referencesSet {
				return fmt.Errorf("--references selects new environment references; pass --new")
			}
			updated, err := annotateSession(immutableSessionRef(matches[0].ID), o.tickets, o.prs, o.notes, o.offline)
			if err != nil {
				return err
			}
			recordWorkspaceEvent(updated, "metadata.appended", "", annotationEventDetails(o))
			if o.install {
				updated, err = env.RefreshSession(immutableSessionRef(updated.ID), configuredDependencies())
			} else {
				updated, err = env.RefreshSessionWithoutInstall(immutableSessionRef(updated.ID), configuredDependencies())
			}
			if err != nil && !env.IsDependencyRefreshError(err) {
				return err
			}
			updated, _ = env.MarkEntered(immutableSessionRef(updated.ID))
			recordWorkspaceEvent(updated, "environment.entered", "", map[string]string{"via": "set.match"})
			return printWorkspaceResult(updated, o.output, nil, sessionDependencyWarnings(updated, o.install))
		}
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	profile, hasProfile := cfg.Profiles[o.profile]
	if o.profile != "" && !hasProfile {
		return fmt.Errorf("profile %q not found in %s", o.profile, config.Path())
	}
	referenceNames, err := selectedReferences(cfg, o.references)
	if err != nil {
		return err
	}
	freshness := env.FreshnessPolicy(profile.Freshness)
	command := "xwing env " + strings.Join(append([]string{"set"}, args...), " ")
	s, err := env.CreateWorkspace(command, o.profile, freshness, "")
	if err != nil {
		return err
	}
	recordWorkspaceEvent(s, "environment.created", "", map[string]string{"command": command, "profile": o.profile})
	if o.agent || len(profile.Hooks.Enter)+len(profile.Hooks.Refresh)+len(profile.Hooks.Archive) > 0 {
		s, err = env.SetWorkspaceOptions(immutableSessionRef(s.ID), o.agent, env.Hooks{Enter: profile.Hooks.Enter, Refresh: profile.Hooks.Refresh, Archive: profile.Hooks.Archive})
		if err != nil {
			return err
		}
	}
	sessionIncludes := append(append([]string{}, cfg.Copy.Include...), profile.Copy.Include...)
	sessionExcludes := append(append([]string{}, cfg.Copy.Exclude...), profile.Copy.Exclude...)
	s, err = env.SetCopyPolicy(immutableSessionRef(s.ID), env.CopyPolicy{Include: sessionIncludes, Exclude: sessionExcludes})
	if err != nil {
		return err
	}
	s, err = annotateSession(immutableSessionRef(s.ID), o.tickets, o.prs, o.notes, o.offline)
	if err != nil {
		return err
	}
	repos := append([]string(nil), profile.Repositories...)
	current, err := currentRepo()
	if err != nil {
		return err
	}
	if current != "" && !o.profileOnly {
		found := false
		for _, name := range repos {
			resolved, _, _ := cfg.ResolveRepository(name)
			if sameCleanPath(resolved, current) {
				found = true
			}
		}
		if !found {
			repos = append(repos, current)
		}
	}
	branch := "xwing/" + s.ID[:8]
	var warnings []string
	var dependencyWarnings []string
	incomplete := false
	for _, name := range repos {
		source, repoCfg, configured, resolveErr := resolveRepositorySetup(cfg, name)
		if resolveErr != nil {
			// safety: preserve an absolute source so refresh can retry after the repo is cloned or
			// repaired, and so no later working directory can redefine which repository it
			// names.
			source, repoCfg = pendingRepositorySource(cfg, name)
			warnings = append(warnings, fmt.Sprintf("%s: %v", name, resolveErr))
			if recordErr := env.RecordPending(immutableSessionRef(s.ID), name, source, branch, repoCfg.DefaultBranch, resolveErr); recordErr != nil {
				warnings = append(warnings, fmt.Sprintf("%s: record pending setup: %v", name, recordErr))
			}
			incomplete = true
			continue
		}
		base := repoCfg.DefaultBranch
		if o.current && current != "" && sameCleanPath(source, current) {
			base = "HEAD"
		}
		var result env.Result
		var addErr error
		if configured {
			_, result, addErr = env.AddRepositoryWithDependencies(immutableSessionRef(s.ID), source, branch, base, dependencySpecs(repoCfg), o.install)
		} else {
			_, result, addErr = env.AddRepository(immutableSessionRef(s.ID), source, branch, base)
		}
		if addErr == nil && result.Stale && !o.offline {
			_, _ = env.Remove(result.Path, false, true)
			addErr = fmt.Errorf("fetch origin failed; pass --offline to use the cached default branch")
		}
		if addErr != nil {
			warnings = append(warnings, fmt.Sprintf("%s: %v", name, addErr))
			if recordErr := env.RecordPending(immutableSessionRef(s.ID), name, source, branch, base, addErr); recordErr != nil {
				warnings = append(warnings, fmt.Sprintf("%s: record pending setup: %v", name, recordErr))
			}
			incomplete = true
			continue
		}
		for _, warning := range result.DependencyWarnings {
			dependencyWarnings = append(dependencyWarnings, name+": "+warning)
		}
		_ = env.ClearPending(immutableSessionRef(s.ID), source)
		if o.current && current != "" && sameCleanPath(source, current) {
			_, _ = env.SetRepositoryBase(immutableSessionRef(s.ID), source, repoCfg.DefaultBranch)
		}
		_, _ = env.SetRepositoryCopyPolicy(immutableSessionRef(s.ID), source, env.CopyPolicy{Include: append([]string{}, repoCfg.Copy.Include...), Exclude: append([]string{}, repoCfg.Copy.Exclude...)})
		latest, _ := env.FindSession(immutableSessionRef(s.ID))
		for _, added := range latest.Repositories {
			if sameCleanPath(added.Source, source) {
				if copyErr := copyConfiguredForRepo(latest, added, cfg, repoCfg); copyErr != nil {
					warnings = append(warnings, fmt.Sprintf("copy %s: %v", name, copyErr))
					incomplete = true
				}
			}
		}
	}
	for _, name := range referenceNames {
		source, repoCfg, _, resolveErr := resolveRepositorySetup(cfg, name)
		if resolveErr != nil {
			warnings = append(warnings, fmt.Sprintf("reference %s: %v", name, resolveErr))
			continue
		}
		if _, referenceErr := env.AddReference(immutableSessionRef(s.ID), source, repoCfg.DefaultBranch); referenceErr != nil {
			warnings = append(warnings, fmt.Sprintf("reference %s: %v", name, referenceErr))
		}
	}
	s, _ = env.MarkEntered(immutableSessionRef(s.ID))
	recordWorkspaceEvent(s, "environment.entered", "", map[string]string{"via": "set.create"})
	if err := printWorkspaceResult(s, o.output, warnings, dependencyWarnings); err != nil {
		return err
	}
	if incomplete {
		return fmt.Errorf("environment %s is incomplete; run xwing env repair to retry", s.ID)
	}
	cleanupArchivedAfterCreate()
	return nil
}

func chooseJoinOrCreate(matches []env.Session) (env.Session, bool, error) {
	if !isTerminal(os.Stdin) {
		return env.Session{}, false, fmt.Errorf("%d environment(s) already match; pass --join or --new", len(matches))
	}
	if _, err := exec.LookPath("fzf"); err != nil {
		return env.Session{}, false, fmt.Errorf("%d environment(s) already match; install fzf or pass --join or --new", len(matches))
	}
	lines := []string{"__new__\tCreate a new environment"}
	byID := map[string]env.Session{}
	for _, s := range matches {
		lines = append(lines, s.ID+"\tJoin "+searchable(s))
		byID[s.ID] = s
	}
	picker := exec.Command("fzf", "--delimiter=\\t", "--with-nth=2..", "--prompt", "Join or create > ")
	picker.Stdin = strings.NewReader(strings.Join(lines, "\n"))
	picker.Stderr = os.Stderr
	out, err := picker.Output()
	if err != nil {
		return env.Session{}, false, fmt.Errorf("selection canceled")
	}
	id := strings.SplitN(strings.TrimSpace(string(out)), "\t", 2)[0]
	if id == "__new__" {
		return env.Session{}, true, nil
	}
	return byID[id], false, nil
}

func sameCleanPath(a, b string) bool {
	aa, _ := filepath.Abs(a)
	bb, _ := filepath.Abs(b)
	if real, err := filepath.EvalSymlinks(aa); err == nil {
		aa = real
	}
	if real, err := filepath.EvalSymlinks(bb); err == nil {
		bb = real
	}
	return filepath.Clean(aa) == filepath.Clean(bb)
}

func writeWorkspaceSummary(w io.Writer, s env.Session) {
	fmt.Fprintf(w, "environment %s\nroot: %s\n", s.ID, env.SessionPath(s.ID))
	for _, repo := range s.Repositories {
		fmt.Fprintf(w, "  ✓ %s (%s)\n", repo.Name, repo.Branch)
	}
	for _, pending := range s.PendingRepositories {
		fmt.Fprintf(w, "  ✗ %s: %s\n", pending.Name, pending.Error)
	}
}

func printWorkspaceResult(s env.Session, output string, warnings, dependencyWarnings []string) error {
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"environment": s, "root": env.SessionPath(s.ID), "manifest": filepath.Join(env.SessionPath(s.ID), ".xwing"),
			"warnings": warnings, "dependency_warnings": dependencyWarnings,
		})
	}
	for _, warning := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
	printDependencyWarnings(dependencyWarnings)
	if output == "plain" {
		// safety: the shell wrapper consumes stdout for `cd`, so the human summary goes to stderr.
		writeWorkspaceSummary(os.Stderr, s)
		fmt.Println(env.SessionPath(s.ID))
		return nil
	}
	writeWorkspaceSummary(os.Stdout, s)
	if os.Getenv("XWING_SHELL_ACTIVE") == "" {
		fmt.Fprintln(os.Stderr, `note: shell navigation is not active; run eval "$(xwing config shell-init --shell zsh --output plain)"`)
		fmt.Fprintf(os.Stderr, "then run: xwing env open --session %s\n", s.ID)
	}
	return nil
}

func resolveCurrentOrArg(args []string) (env.Session, string, error) {
	var ref, output string
	rest, err := extractFlags(args, map[string]*string{"session": &ref, "o": &output}, nil)
	if err != nil {
		return env.Session{}, "", err
	}
	if len(rest) != 0 {
		return env.Session{}, "", fmt.Errorf("select an environment with --session")
	}
	ref, err = resolveSessionReference("environment command", ref, rest)
	if err != nil {
		return env.Session{}, output, err
	}
	result, err := env.FindSession(ref)
	return result, output, err
}

func cmdShow(args []string) error {
	s, out, err := resolveCurrentOrArg(args)
	if err != nil {
		return err
	}
	s, err = env.StatusSession(s.ID)
	if err != nil {
		return err
	}
	lifecycle := env.AssessLifecycle(s, time.Now())
	s.Lifecycle = &lifecycle
	return printSession(s, out)
}

func cmdCurrent(args []string) error {
	var output, session string
	pathOnly, idOnly := false, false
	rest, err := extractFlags(args, map[string]*string{"session": &session, "o": &output}, map[string]*bool{"path": &pathOnly, "id": &idOnly})
	if err != nil {
		return err
	}
	if len(rest) != 0 || pathOnly && idOnly {
		return fmt.Errorf("usage: xwing env current [--session environment] [--path|--id] [-o pretty|json|plain]")
	}
	session, err = resolveSessionReference("current", session, nil)
	if err != nil {
		return err
	}
	s, err := env.FindSession(session)
	if err != nil {
		return err
	}
	if pathOnly {
		fmt.Println(env.SessionPath(s.ID))
		return nil
	}
	if idOnly {
		fmt.Println(s.ID)
		return nil
	}
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"number": s.Number, "handle": fmt.Sprintf("#%03d", s.Number), "id": s.ID, "name": s.Name, "path": env.SessionPath(s.ID), "agent": s.Agent})
	}
	if output == "plain" {
		fmt.Printf("#%03d\n", s.Number)
		return nil
	}
	fmt.Printf("#%03d", s.Number)
	if s.Name != "" && s.Name != s.ID {
		fmt.Printf("  %s", s.Name)
	}
	fmt.Printf("  %s\n", env.SessionPath(s.ID))
	return nil
}

func cmdRename(args []string) error {
	var session, name string
	rest, err := extractFlags(args, map[string]*string{"session": &session, "name": &name}, nil)
	if err != nil {
		return err
	}
	if name == "" {
		return fmt.Errorf("usage: xwing env rename [--session <environment>] --name <name>")
	}
	session, err = resolveSessionReference("rename", session, rest)
	if err != nil {
		return err
	}
	s, err := env.RenameSession(session, name)
	if err != nil {
		return err
	}
	recordWorkspaceEvent(s, "environment.renamed", "", map[string]string{"name": s.Name})
	fmt.Printf("renamed #%03d to %s\n", s.Number, s.Name)
	return nil
}

type profileIndex struct {
	Name         string   `json:"name"`
	Repositories []string `json:"repositories,omitempty"`
}

func cmdProfile(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: xwing config profile list|show|create|edit")
	}
	var name, output string
	var fromCurrent bool
	rest, err := extractFlags(args[1:], map[string]*string{"name": &name, "o": &output}, map[string]*bool{"from-current": &fromCurrent})
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("select a profile with --name")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	switch args[0] {
	case "list":
		names := make([]string, 0, len(cfg.Profiles))
		for name := range cfg.Profiles {
			names = append(names, name)
		}
		sort.Strings(names)
		index := make([]profileIndex, 0, len(names))
		for _, name := range names {
			index = append(index, profileIndex{Name: name, Repositories: cfg.Profiles[name].Repositories})
		}
		if wantJSON(output) {
			return ndjson.Write(os.Stdout, index)
		}
		for _, p := range index {
			fmt.Printf("%s\t%s\n", p.Name, strings.Join(p.Repositories, ","))
		}
		return nil
	case "show":
		if name == "" {
			return fmt.Errorf("usage: xwing config profile show --name <name>")
		}
		profile, ok := cfg.Profiles[name]
		if !ok {
			return fmt.Errorf("profile %q not found", name)
		}
		return json.NewEncoder(os.Stdout).Encode(profile)
	case "create":
		if name == "" || !fromCurrent {
			return fmt.Errorf("usage: xwing config profile create --name <name> --from-current")
		}
		name := strings.TrimSpace(name)
		if name == "" {
			return fmt.Errorf("profile name is required")
		}
		if _, exists := cfg.Profiles[name]; exists {
			return fmt.Errorf("profile %q already exists", name)
		}
		s, err := env.SessionForPath(".")
		if err != nil {
			return err
		}
		profile := config.Profile{Freshness: string(s.Freshness), Copy: config.CopyRule{Include: append([]string{}, s.Copy.Include...), Exclude: append([]string{}, s.Copy.Exclude...)}, Hooks: config.Hooks{Enter: append([]string{}, s.Hooks.Enter...), Refresh: append([]string{}, s.Hooks.Refresh...), Archive: append([]string{}, s.Hooks.Archive...)}}
		for _, repo := range s.Repositories {
			alias := repo.Name
			for configured := range cfg.Repositories {
				resolved, _, _ := cfg.ResolveRepository(configured)
				if sameCleanPath(resolved, repo.Source) {
					alias = configured
					break
				}
			}
			if _, exists := cfg.Repositories[alias]; !exists {
				cfg.Repositories[alias] = config.Repository{
					Path: repo.Source, DefaultBranch: repo.Base,
					Copy:         config.CopyRule{Include: append([]string{}, repo.Copy.Include...), Exclude: append([]string{}, repo.Copy.Exclude...)},
					Dependencies: configDependencyRules(repo.Dependencies),
				}
			}
			profile.Repositories = append(profile.Repositories, alias)
		}
		cfg.Profiles[name] = profile
		if err := config.Save(cfg); err != nil {
			return err
		}
		fmt.Printf("created profile %s from #%03d\n", name, s.Number)
		return nil
	case "edit":
		if name == "" {
			return fmt.Errorf("usage: xwing config profile edit --name <name>")
		}
		if _, ok := cfg.Profiles[name]; !ok {
			return fmt.Errorf("profile %q not found", name)
		}
		return cmdConfig([]string{"edit"})
	default:
		return fmt.Errorf("unknown profile command %q", args[0])
	}
}

func cmdRefresh(args []string) error {
	runHooks := false
	for i := 0; i < len(args); i++ {
		if args[i] == "--run-hooks" {
			runHooks = true
			args = append(args[:i], args[i+1:]...)
			i--
		}
	}
	s, output, err := resolveCurrentOrArg(args)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var failures []error
	for _, pending := range append([]env.PendingRepository(nil), s.PendingRepositories...) {
		source, repoCfg, configured, resolveErr := resolvePendingRepository(cfg, pending)
		if resolveErr != nil {
			failures = append(failures, recordPendingRetry(s.ID, pending, resolveErr))
			continue
		}
		var result env.Result
		var addErr error
		if configured {
			_, result, addErr = env.AddRepositoryWithDependencies(s.ID, source, pending.Branch, pending.Base, dependencySpecs(repoCfg), false)
		} else {
			_, result, addErr = env.AddRepository(s.ID, source, pending.Branch, pending.Base)
		}
		if addErr != nil {
			failures = append(failures, recordPendingRetry(s.ID, pending, addErr))
		} else if result.Stale {
			_, _ = env.Remove(result.Path, false, true)
			failures = append(failures, recordPendingRetry(s.ID, pending, fmt.Errorf("fetch origin failed")))
		} else {
			_ = env.ClearPending(s.ID, pending.Source)
		}
	}
	s, err = env.RefreshSession(s.ID, configuredDependencies())
	if err != nil && !env.IsDependencyRefreshError(err) {
		return err
	}
	s, linkErrs := syncLinkTitles(cfg, s, linkSyncOptions{discover: true})
	printLinkWarnings(linkErrs)
	recordWorkspaceEvent(s, "environment.refreshed", "", nil)
	if runHooks {
		if err := runSessionHooks(s, "refresh", s.Hooks.Refresh); err != nil {
			return err
		}
	}
	if printErr := printSession(s, output); printErr != nil {
		return printErr
	}
	return errors.Join(append(failures, pendingRepositoriesError(s), err)...)
}

// recordPendingRetry reports a failed write rather than dropping it: losing the
// record would hide the member from the next refresh and call the environment
// ready.
func recordPendingRetry(id string, pending env.PendingRepository, cause error) error {
	if err := env.RecordPending(id, pending.Name, pending.Source, pending.Branch, pending.Base, cause); err != nil {
		return fmt.Errorf("record pending %s: %w", pending.Name, err)
	}
	return nil
}

func finderTime(value, format string) string {
	if value == "" {
		return "-"
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	if format == "absolute" {
		return parsed.Local().Format("2006-01-02")
	}
	age := time.Since(parsed)
	if age < time.Minute {
		return "just now"
	}
	if age < time.Hour {
		return fmt.Sprintf("%dm ago", int(age.Minutes()))
	}
	if age < 24*time.Hour {
		return fmt.Sprintf("%dh ago", int(age.Hours()))
	}
	if age < 30*24*time.Hour {
		return fmt.Sprintf("%dd ago", int(age.Hours()/24))
	}
	if age < 365*24*time.Hour {
		return fmt.Sprintf("%dmo ago", int(age.Hours()/(24*30)))
	}
	return fmt.Sprintf("%dy ago", int(age.Hours()/(24*365)))
}

func uniqueValues(values []string) []string {
	seen := map[string]bool{}
	var result []string
	for _, value := range values {
		key := strings.ToLower(strings.TrimSpace(value))
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		result = append(result, strings.TrimSpace(value))
	}
	return result
}

func sessionHealth(s env.Session) string {
	if s.Status == "archived" {
		return "archived"
	}
	if len(s.PendingRepositories) > 0 {
		return "incomplete"
	}
	for _, repo := range s.Repositories {
		if _, err := os.Stat(repo.Path); err != nil {
			return "missing"
		}
		for _, dependency := range repo.Dependencies {
			if dependency.Status != "ready" {
				return "dependencies-" + dependency.Status
			}
		}
		if repo.Dirty {
			return "dirty"
		}
		if repo.RefreshResult == "failed" || repo.RefreshReason != "" && repo.RefreshResult == "" {
			return "refresh-failed"
		}
		if repo.Behind > 0 {
			return "behind"
		}
	}
	return "healthy"
}

func finderPreview(s env.Session, cfg config.Config) string {
	var body strings.Builder
	fmt.Fprintf(&body, "Environment #%03d\nID: %s\nName: %s\nStatus: %s\nHealth: %s\nCreated: %s\nLast used: %s\n", s.Number, s.ID, s.Name, s.Status, sessionHealth(s), s.CreatedAt, s.LastEnteredAt)
	if s.Agent {
		body.WriteString("Mode: agent (publishing denied by default)\n")
	}
	if s.Profile != "" {
		fmt.Fprintf(&body, "Profile: %s\n", s.Profile)
	}
	var tickets []string
	if s.Ticket != "" {
		tickets = append(tickets, s.Ticket)
	}
	for _, ticket := range s.Tickets {
		tickets = append(tickets, ticket.Value)
	}
	if tickets = uniqueValues(tickets); len(tickets) > 0 {
		body.WriteString("\nTickets\n")
		for _, ticket := range tickets {
			fmt.Fprintf(&body, "  %s\n", ticket)
			for _, link := range s.Tickets {
				if strings.EqualFold(link.Value, ticket) && link.Title != "" {
					fmt.Fprintf(&body, "    %s\n", link.Title)
				}
			}
		}
	}
	if len(s.PullRequests) > 0 {
		body.WriteString("\nPull requests\n")
		for _, pr := range s.PullRequests {
			fmt.Fprintf(&body, "  %s\n", pr.Value)
			if pr.Title != "" {
				fmt.Fprintf(&body, "    %s\n", pr.Title)
			}
		}
	}
	links := resolveWorkspaceLinks(s, cfg)
	if urls := resolvedURLs(links); len(urls) > 0 {
		body.WriteString("\nLinks\n")
		for _, link := range urls {
			fmt.Fprintf(&body, "  %s\n", link)
		}
	}
	if len(s.Repositories) > 0 {
		body.WriteString("\nRepositories\n")
		for _, repo := range s.Repositories {
			fmt.Fprintf(&body, "  %s\n    branch: %s\n    path: %s\n", repo.Name, repo.Branch, repo.Path)
		}
	}
	if len(s.References) > 0 {
		body.WriteString("\nReferences (detached)\n")
		for _, repo := range s.References {
			fmt.Fprintf(&body, "  %s\n    path: %s\n", repo.Name, repo.Path)
		}
	}
	if len(s.Notes) > 0 {
		body.WriteString("\nNotes\n")
		for i := len(s.Notes) - 1; i >= 0; i-- {
			fmt.Fprintf(&body, "  [%s] %s\n", s.Notes[i].CreatedAt, s.Notes[i].Value)
		}
	}
	return body.String()
}

func cmdEdit(args []string) error {
	s, _, err := resolveCurrentOrArg(args)
	if err != nil {
		return err
	}
	path, err := env.ManifestPath(s.ID)
	if err != nil {
		return err
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	original, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	parts := strings.Fields(editor)
	command := exec.Command(parts[0], append(parts[1:], path)...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		return err
	}
	if err := env.ValidateManifest(path); err != nil {
		if restoreErr := os.WriteFile(path, original, 0o644); restoreErr != nil {
			return errors.Join(err, fmt.Errorf("restore previous manifest: %w", restoreErr))
		}
		return fmt.Errorf("%w; restored the previous manifest", err)
	}
	return nil
}

func cmdArchive(args []string) error {
	var ref, output string
	var runHooks, help bool
	rest, err := extractFlags(args, map[string]*string{"session": &ref, "o": &output}, map[string]*bool{"run-hooks": &runHooks, "help": &help, "h": &help})
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("select an environment with --session")
	}
	if help {
		text := "Archive an environment and retain its worktrees and logs.\n\nUsage:\n  xwing env archive [--session <environment>] [--run-hooks] [-o pretty|json|plain]\n\nWithout --session, use the enclosing environment. Active or unverified owned\nprocesses and external holds (xwing env hold list) prevent archival. --run-hooks runs declared archive hooks first,\nwhile the environment is locked, so a hook command that changes the same\nenvironment waits for the lock and fails.\nPlain output prints the archive path; JSON reports its identity and path.\n"
		if wantJSON(output) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": text})
		}
		_, err := fmt.Fprint(os.Stdout, text)
		return err
	}
	s, _, err := resolveCurrentOrArg([]string{"--session", ref})
	if err != nil {
		return err
	}
	retirement, err := env.BeginRetirement(s.ID)
	if err != nil {
		return err
	}
	defer retirement.Release()
	if runHooks {
		if err := runSessionHooks(retirement.Session, "archive", retirement.Session.Hooks.Archive); err != nil {
			return err
		}
	}
	recordWorkspaceEvent(s, "environment.archived", "", nil)
	archived, err := retirement.Archive()
	if err != nil {
		return err
	}
	path := env.SessionStoragePath(archived)
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"kind": "environment", "id": archived.ID, "number": archived.Number, "name": archived.Name, "status": "archived", "path": path})
	}
	if output == "plain" {
		fmt.Println(path)
		return nil
	}
	fmt.Printf("archived %s at %s\n", archived.ID, path)
	return nil
}

const envRestoreHelp = `Restore an archived environment to the active set.

Usage:
  xwing env restore [--session <environment>] [--install]

Restore rehydrates the environment's worktrees in place and prints its path on
stdout.
Archiving drops rebuildable node_modules installs, so restore names each missing
install on stderr with the command that rebuilds it. --install reinstalls them
instead: declared dependencies through their package manager, then the rest
through xwing app install, with that output on stderr. An install failure leaves
the environment restored and exits nonzero.
`

func cmdRestore(args []string) error {
	if helpRequested(args) {
		fmt.Print(envRestoreHelp)
		return nil
	}
	var ref string
	var install bool
	rest, err := extractFlags(args, map[string]*string{"session": &ref}, map[string]*bool{"install": &install})
	if err != nil {
		return err
	}
	ref, err = resolveSessionReference("restore", ref, rest)
	if err != nil {
		return err
	}
	s, err := env.RestoreSession(ref)
	if err != nil {
		return err
	}
	recordWorkspaceEvent(s, "environment.restored", "", nil)
	fmt.Println(env.SessionPath(s.ID))
	return restoreInstalls(os.Stderr, s, install)
}

// restoreInstalls names the dependency installs a restored environment lacks,
// which archiving drops, or with install rebuilds them. It writes to w so a
// caller's stdout stays the environment path.
func restoreInstalls(w io.Writer, s env.Session, install bool) error {
	missing := env.MissingInstalls(s)
	if !install {
		for _, m := range missing {
			command := "xwing env repair --session id:" + s.ID
			if m.AppInstall {
				command = "xwing app install --session id:" + s.ID + " --repo " + m.Repo
			}
			fmt.Fprintf(w, "note: %s has no %s; restore with --install or run %s\n", m.Repo, m.Path, command)
		}
		return nil
	}
	var failures []error
	declared, apps := false, []string{}
	for _, m := range missing {
		switch {
		case !m.AppInstall:
			declared = true
		case !slices.Contains(apps, m.Repo):
			apps = append(apps, m.Repo)
		}
	}
	if declared {
		if _, err := env.ReinstallDependencies("id:" + s.ID); err != nil {
			failures = append(failures, err)
		}
	}
	self, err := os.Executable()
	if err != nil && len(apps) > 0 {
		failures = append(failures, err)
		apps = nil
	}
	for _, repo := range apps {
		install := exec.Command(self, "app", "install", "--session", "id:"+s.ID, "--repo", repo)
		install.Stdout, install.Stderr = w, w
		if err := install.Run(); err != nil {
			failures = append(failures, fmt.Errorf("%s: xwing app install: %w", repo, err))
		}
	}
	if len(failures) > 0 {
		return fmt.Errorf("restored #%03d, but reinstalling its dependencies failed: %w", s.Number, errors.Join(failures...))
	}
	return nil
}

func cmdAdd(args []string) error {
	if helpRequested(args) {
		fmt.Println("usage: xwing env attach [--session environment] --repo <configured-repository> [--branch <branch>] [--slug <text>] [--install]")
		return nil
	}
	var repoName, slug, branch, session string
	var install bool
	rest, err := extractFlags(args, map[string]*string{"session": &session, "repo": &repoName, "slug": &slug, "branch": &branch}, map[string]*bool{"install": &install})
	if err != nil {
		return err
	}
	if len(rest) != 0 || repoName == "" {
		return fmt.Errorf("usage: xwing env attach [--session environment] --repo <configured-repository> [--branch <branch>] [--slug <text>] [--install]")
	}
	session, err = resolveSessionReference("attach", session, nil)
	if err != nil {
		return err
	}
	s, err := env.FindSession(session)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	source, repoCfg, configured, err := resolveRepositorySetup(cfg, repoName)
	if err != nil {
		return err
	}
	explicitBranch := branch != ""
	if branch == "" {
		branch = "xwing/" + s.ID[:8]
		if s.Ticket != "" {
			branch, err = ownerTicketBranch(cfg, source, s.Ticket, slug)
			if err != nil {
				return err
			}
		}
	}
	if explicitBranch && s.Ticket != "" {
		rule, ruleErr := repositoryWorkflow(cfg, source)
		if ruleErr != nil {
			return ruleErr
		}
		warnTrackerMismatch(rule, s.Ticket)
	}
	var result env.Result
	if configured {
		_, result, err = env.AddRepositoryWithDependencies(s.ID, source, branch, repoCfg.DefaultBranch, dependencySpecs(repoCfg), install)
	} else {
		_, result, err = env.AddRepository(s.ID, source, branch, repoCfg.DefaultBranch)
	}
	if err != nil {
		if recordErr := env.RecordPending(s.ID, repoName, source, branch, repoCfg.DefaultBranch, err); recordErr != nil {
			return errors.Join(err, fmt.Errorf("record pending %s: %w", repoName, recordErr))
		}
		return err
	}
	printDependencyWarnings(result.DependencyWarnings)
	_ = env.ClearPending(s.ID, source)
	_, _ = env.SetRepositoryCopyPolicy(s.ID, source, env.CopyPolicy{Include: append([]string{}, repoCfg.Copy.Include...), Exclude: append([]string{}, repoCfg.Copy.Exclude...)})
	latest, _ := env.FindSession(s.ID)
	for _, added := range latest.Repositories {
		if sameCleanPath(added.Source, source) {
			if err := copyConfiguredForRepo(latest, added, cfg, repoCfg); err != nil {
				return err
			}
		}
	}
	fmt.Printf("added %s at %s\n", result.Repo, result.Path)
	recordWorkspaceEvent(latest, "repository.added", result.Repo, map[string]string{"branch": result.Branch, "path": result.Path})
	return nil
}

func cmdEnter(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Refresh an environment's Git state and print its root or repository path.
Pass --install to also install missing or stale configured dependencies.

Usage:
  xwing env open [--session <environment>] [--repo <name>] [--run-hooks] [--install] [-o pretty|json|plain]
`)
		return nil
	}
	var ref, output, repo string
	var runHooks, install bool
	rest, err := extractFlags(args, map[string]*string{"repo": &repo, "session": &ref, "o": &output}, map[string]*bool{"run-hooks": &runHooks, "install": &install})
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("select an environment with --session")
	}
	ref, err = resolveSessionReference("open", ref, rest)
	if err != nil {
		return err
	}
	s, err := env.FindSession(ref)
	if err != nil {
		return err
	}
	if install {
		s, err = env.RefreshSession(s.ID, configuredDependencies())
	} else {
		s, err = env.RefreshSessionWithoutInstall(s.ID, configuredDependencies())
	}
	if err != nil && !env.IsDependencyRefreshError(err) {
		return err
	}
	printDependencyWarnings(sessionDependencyWarnings(s, install))
	if runHooks {
		if err := runSessionHooks(s, "enter", s.Hooks.Enter); err != nil {
			return err
		}
	}
	_, _ = env.MarkEntered(s.ID)
	recordWorkspaceEvent(s, "environment.entered", "", nil)
	printCandidateDiscovery(os.Stderr, os.Stderr, discoverCandidateInstallers(s))
	path := env.SessionPath(s.ID)
	if repo != "" {
		path, err = sessionRepositoryPath(s, repo)
		if err != nil {
			return err
		}
	}
	fmt.Println(path)
	return nil
}

// configuredDependencies maps each configured repository's checkout to the
// dependency declarations it currently carries, so a refresh adopts a
// declaration that changed after the environment was created. Configuration that
// cannot be read yields nothing, which leaves every environment on what it
// already recorded.
func configuredDependencies() map[string][]env.DependencySpec {
	cfg, err := config.Load()
	if err != nil {
		return nil
	}
	declared := map[string][]env.DependencySpec{}
	for _, repo := range cfg.Repositories {
		path, _, err := env.ResolveRepo(repo.Path)
		if err != nil {
			continue
		}
		declared[path] = dependencySpecs(repo)
	}
	return declared
}

func dependencySpecs(repo config.Repository) []env.DependencySpec {
	result := make([]env.DependencySpec, 0, len(repo.Dependencies))
	for _, dependency := range repo.Dependencies {
		result = append(result, env.DependencySpec{
			Path: dependency.Path, Manager: dependency.Manager,
			Lockfile: dependency.Lockfile, Runtime: dependency.Runtime,
		})
	}
	return result
}

func sessionDependencyWarnings(session env.Session, includeMissing bool) []string {
	var warnings []string
	for _, repo := range session.Repositories {
		for _, dependency := range repo.Dependencies {
			if dependency.Status == "ready" || (!includeMissing && dependency.Status == "missing") {
				continue
			}
			warnings = append(warnings, fmt.Sprintf("%s dependencies %s: %s: %s", repo.Name, dependency.Path, dependency.Status, dependency.Reason))
		}
	}
	return warnings
}

func printDependencyWarnings(warnings []string) {
	for _, warning := range warnings {
		fmt.Fprintln(os.Stderr, "dependency warning:", warning)
	}
}

// resolveRepositorySetup recognizes an explicit alias and a path naming a
// configured repository, so adding the current checkout implicitly does not
// silently drop its dependency policy.
func resolveRepositorySetup(cfg config.Config, name string) (string, config.Repository, bool, error) {
	if _, ok := cfg.Repositories[name]; ok {
		path, resolved, err := cfg.ResolveRepository(name)
		if err != nil {
			return "", config.Repository{}, false, err
		}
		canonical, _, err := env.ResolveRepo(path)
		return canonical, resolved, true, err
	}
	path, _, err := env.ResolveRepo(name)
	if err != nil {
		return "", config.Repository{}, false, err
	}
	names := make([]string, 0, len(cfg.Repositories))
	for alias := range cfg.Repositories {
		names = append(names, alias)
	}
	sort.Strings(names)
	for _, alias := range names {
		configuredPath, repo, resolveErr := cfg.ResolveRepository(alias)
		if resolveErr != nil {
			continue
		}
		configuredPath, _, resolveErr = env.ResolveRepo(configuredPath)
		if resolveErr == nil && sameCleanPath(configuredPath, path) {
			return path, repo, true, nil
		}
	}
	return path, config.Repository{}, false, nil
}

// pendingRepositorySource freezes the source for a member Xwing could not set up
// yet. The result is made absolute here, while the working directory that gives a
// bare or relative name its meaning is still this process's own. An argument that
// cannot be anchored is recorded verbatim.
func pendingRepositorySource(cfg config.Config, name string) (string, config.Repository) {
	candidate := name
	repoCfg, configured := cfg.Repositories[name]
	if configured {
		if configuredPath, configuredRepo, err := cfg.ResolveRepository(name); err == nil {
			candidate, repoCfg = configuredPath, configuredRepo
		}
	}
	absolute, err := env.RepoCandidatePath(candidate)
	if err != nil {
		return candidate, repoCfg
	}
	return absolute, repoCfg
}

// resolvePendingRepository retries a pending member without letting the current
// working directory decide what it means. A configured alias may resolve again;
// otherwise only the recorded absolute source is used, because re-resolving a bare
// or relative name elsewhere could adopt an unrelated repository and report the
// environment ready.
func resolvePendingRepository(cfg config.Config, pending env.PendingRepository) (string, config.Repository, bool, error) {
	aliasErr := fmt.Errorf("%q is not a configured repository", pending.Name)
	if _, ok := cfg.Repositories[pending.Name]; ok {
		configuredPath, configuredRepo, err := cfg.ResolveRepository(pending.Name)
		switch {
		case err != nil:
			aliasErr = err
		case filepath.IsAbs(configuredPath):
			source, repo, configured, resolveErr := resolveRepositorySetup(cfg, pending.Name)
			if resolveErr == nil {
				return source, repo, configured, nil
			}
			aliasErr = resolveErr
		default:
			aliasErr = fmt.Errorf("configured path %q is relative; using the recorded source", configuredPath)
			if filepath.IsAbs(pending.Source) {
				source, _, resolveErr := env.ResolveRepo(pending.Source)
				if resolveErr == nil {
					configuredRepo.Path = source
					return source, configuredRepo, true, nil
				}
				aliasErr = resolveErr
			}
		}
	}
	if !filepath.IsAbs(pending.Source) {
		return "", config.Repository{}, false, fmt.Errorf("resolve pending repository %q: alias: %v; recorded source %q is not absolute, so it cannot be retried from here; re-add the repository", pending.Name, aliasErr, pending.Source)
	}
	source, repo, configured, sourceErr := resolveRepositorySetup(cfg, pending.Source)
	if sourceErr == nil {
		return source, repo, configured, nil
	}
	return "", config.Repository{}, false, fmt.Errorf("resolve pending repository %q: alias: %v; source %q: %v", pending.Name, aliasErr, pending.Source, sourceErr)
}

// pendingRepositoriesError keeps refresh from exiting zero when a member has no
// worktree, so automation cannot read incomplete as ready.
func pendingRepositoriesError(s env.Session) error {
	if len(s.PendingRepositories) == 0 {
		return nil
	}
	details := make([]string, 0, len(s.PendingRepositories))
	for _, pending := range s.PendingRepositories {
		details = append(details, fmt.Sprintf("%s: %s", pending.Name, pending.Error))
	}
	return fmt.Errorf("environment %s is still incomplete; pending repositories: %s", s.ID, strings.Join(details, "; "))
}

func configDependencyRules(states []env.DependencyState) []config.DependencyRule {
	result := make([]config.DependencyRule, 0, len(states))
	for _, state := range states {
		result = append(result, config.DependencyRule{
			Path: state.Path, Manager: state.Manager,
			Lockfile: state.Lockfile, Runtime: state.Runtime,
		})
	}
	return result
}

func runSessionHooks(s env.Session, kind string, hooks []string) error {
	for _, hook := range hooks {
		hook = strings.TrimSpace(hook)
		if hook == "" {
			continue
		}
		fmt.Fprintf(os.Stderr, "xwing %s hook: %s\n", kind, hook)
		recordWorkspaceEvent(s, "hook.started", "", map[string]string{"kind": kind, "command": hook})
		command := exec.Command("/bin/sh", "-lc", hook)
		command.Dir = env.SessionPath(s.ID)
		command.Env = append(os.Environ(), "XWING_SESSION_ID="+s.ID, fmt.Sprintf("XWING_SESSION_NUMBER=%d", s.Number), "XWING_SESSION_ROOT="+env.SessionPath(s.ID))
		command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stderr, os.Stderr
		if err := command.Run(); err != nil {
			recordWorkspaceEvent(s, "hook.failed", "", map[string]string{"kind": kind, "command": hook, "error": err.Error()})
			return fmt.Errorf("%s hook %q: %w", kind, hook, err)
		}
		recordWorkspaceEvent(s, "hook.completed", "", map[string]string{"kind": kind, "command": hook})
	}
	return nil
}

func annotationEventDetails(o setOptions) map[string]string {
	return map[string]string{"tickets": strings.Join(o.tickets, ","), "pull_requests": strings.Join(o.prs, ","), "notes": fmt.Sprintf("%d", len(o.notes))}
}

func recordWorkspaceEvent(s env.Session, eventType, repository string, details map[string]string) {
	if _, err := env.RecordEvent(s.ID, eventType, repository, details); err != nil {
		fmt.Fprintf(os.Stderr, "warning: record %s event: %v\n", eventType, err)
	}
}

func cmdShellInit(args []string) error {
	var shell, output string
	rest, err := extractFlags(args, map[string]*string{"shell": &shell, "o": &output}, nil)
	if err != nil {
		return err
	}
	if len(rest) != 0 || (shell != "zsh" && shell != "bash") {
		return fmt.Errorf("usage: xwing config shell-init --shell zsh|bash")
	}
	return printShellArtifact("shell", `xwing() {
  export XWING_SHELL_ACTIVE=1
  case "${1:-} ${2:-}" in
    'switch '*|'env set'|'env adopt'|'env open')
      local xwing_arg
      for xwing_arg in "$@"; do
        case "$xwing_arg" in
          -o|--output|-o=*|--output=*|-h|--help) command xwing "$@"; return $? ;;
        esac
      done
      local xwing_here xwing_path xwing_status
      xwing_here="$(command xwing env current --id 2>/dev/null)"
      xwing_path="$(command xwing "$@" -o plain)"
      xwing_status=$?
      if [[ -n "$xwing_path" ]]; then
        cd "$xwing_path" || return $?
        [[ -n "$xwing_here" ]] && export XWING_PREVIOUS="$xwing_here"
      fi
      return $xwing_status
      ;;
    *) command xwing "$@" ;;
  esac
}
`, output)
}

func cmdConfig(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "profile":
			return cmdProfile(args[1:])
		case "shell-init":
			return cmdShellInit(args[1:])
		case "completion":
			return cmdCompletion(args[1:])
		}
	}
	if len(args) > 0 && args[0] == "env" {
		return cmdProjectEnv(args[1:])
	}
	if helpRequested(args) {
		fmt.Println("usage: xwing config show|edit|env|profile|shell-init|completion (env manages project application profiles)")
		return nil
	}
	if len(args) != 1 || args[0] != "show" && args[0] != "edit" {
		return fmt.Errorf("usage: xwing config show|edit|env|profile|shell-init|completion")
	}
	if args[0] == "show" {
		data, err := os.ReadFile(config.Path())
		if os.IsNotExist(err) {
			fmt.Printf("# %s does not exist yet\nrepositories: {}\nprofiles: {}\nfinder:\n  time_format: relative\ntrackers: {}\nowners: {}\nlinks:\n  default_host: https://github.com\n", config.Path())
			return nil
		}
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(data)
		return err
	}
	if err := os.MkdirAll(filepath.Dir(config.Path()), 0o755); err != nil {
		return err
	}
	if _, err := os.Stat(config.Path()); os.IsNotExist(err) {
		if err := os.WriteFile(config.Path(), []byte("repositories: {}\nprofiles: {}\nfinder:\n  time_format: relative\ntrackers: {}\nowners: {}\nlinks:\n  default_host: https://github.com\ncopy:\n  exclude:\n    - .terraform\n    - node_modules\n    - '*.tfstate*'\n"), 0o644); err != nil {
			return err
		}
	}
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vi"
	}
	parts := strings.Fields(editor)
	command := exec.Command(parts[0], append(parts[1:], config.Path())...)
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		return err
	}
	_, err := config.Load()
	return err
}

func selectedReferences(cfg config.Config, selection string) ([]string, error) {
	var names []string
	switch strings.TrimSpace(selection) {
	case "none":
		return nil, nil
	case "all":
		for name := range cfg.Repositories {
			names = append(names, name)
		}
	default:
		for _, name := range strings.Split(selection, ",") {
			name = strings.TrimSpace(name)
			if _, ok := cfg.Repositories[name]; !ok {
				return nil, fmt.Errorf("reference repository %q is not configured", name)
			}
			names = append(names, name)
		}
	}
	names = uniqueValues(names)
	sort.Strings(names)
	return names, nil
}
