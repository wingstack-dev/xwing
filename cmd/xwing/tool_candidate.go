package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"

	"github.com/wingstack-dev/xwing/internal/candidate"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/ndjson"
	"github.com/wingstack-dev/xwing/internal/processowner"
	"github.com/wingstack-dev/xwing/internal/projectenv"
	"github.com/wingstack-dev/xwing/internal/toolruntime"
)

type candidateView struct {
	candidate.Record
	Runtime toolruntime.Description `json:"runtime"`
}

func candidateStore() (candidate.Store, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return candidate.Store{}, err
	}
	manager, err := os.Executable()
	if err != nil {
		return candidate.Store{}, err
	}
	if runtime.GOOS == "linux" {
		manager = "/proc/self/exe"
	} else {
		resolved, resolveErr := filepath.EvalSymlinks(manager)
		if resolveErr != nil {
			return candidate.Store{}, resolveErr
		}
		manager = resolved
	}

	return candidate.Store{Root: filepath.Join(env.Home(), "candidates"), LauncherDir: filepath.Join(home, ".local", "bin"), Manager: manager}, nil
}

func candidateSession(s env.Session) candidate.Session {
	return candidate.Session{ID: s.ID, Number: s.Number, Root: env.SessionPath(s.ID)}
}

func runtimeSpec(s env.Session, r candidate.Record) toolruntime.Spec {
	contract := r.RuntimeContract
	if r.FormatVersion != 2 {
		contract = candidate.LegacyRuntimeContract
	}
	if r.Binary == "" {
		r.Binary = filepath.Join(r.RuntimeRoot, "unbuilt", r.Tool)
	}
	return toolruntime.Spec{Tool: r.Tool, Profile: r.Profile, RuntimeContract: contract, SessionID: s.ID, SessionRoot: env.SessionPath(s.ID), RuntimeRoot: r.RuntimeRoot, Source: r.Source, Binary: r.Binary, Bin: r.Bin, SharedCache: filepath.Join(env.Home(), "candidates", ".shared")}
}

func candidateViews(s env.Session, store candidate.Store) ([]candidateView, error) {
	unlock, err := store.ReadLock(candidateSession(s))
	if err != nil {
		return nil, err
	}
	defer unlock()
	rows, err := store.List(candidateSession(s), true)
	if err != nil {
		return nil, err
	}
	views := make([]candidateView, 0, len(rows))
	for _, r := range rows {
		description, e := describeCandidate(s, r)
		if e != nil {
			return nil, e
		}
		views = append(views, candidateView{r, description})
	}
	return views, nil
}

func candidateArgs(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--session" || strings.HasPrefix(arg, "--session=") {
			return true
		}
	}
	return false
}

func cmdToolCandidate(action string, args []string) error {
	var ref, repo, tool, output string
	var child []string
	if action == "run" {
		for i, arg := range args {
			if arg == "--" {
				child = append([]string{}, args[i+1:]...)
				args = args[:i]
				break
			}
		}
	}
	flags := map[string]*string{"session": &ref, "tool": &tool}
	if action != "run" {
		flags["o"] = &output
		flags["output"] = &output
	}
	if action == "install" {
		flags["repo"] = &repo
	}
	help := false

	rest, err := extractFlags(args, flags, map[string]*bool{"help": &help, "h": &help})
	if err != nil {
		return err
	}
	if help {
		usage := "xwing tool " + action + " [--session <environment>] [--tool <name>]"
		if action == "install" {
			usage += " --repo <attached-repository>"
		}
		if action == "run" {
			usage += " -- <arguments>"
		} else {
			usage += " [-o pretty|json|plain]"
		}
		const installGuidance = "Run xwing tool install --session <environment> --repo <attached-repository> directly, outside xwing env exec --scratch. The installer owns its staging directory and process cleanup. Nested installation conflicts with the environment lock held by exec."
		contract := ".xwing-env.yaml tools.<name>: install argv; runtime defaults to build-only; install keeps two generations; remove clears scratch and retains other runtime data"
		if action == "install" {
			contract += "\n" + installGuidance
		}
		if wantJSON(output) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "usage": usage, "contract": contract})
		}
		fmt.Println(usage)
		fmt.Println("Session tools use repository-owned install argv. Runtime defaults to build-only.")
		if action == "install" {
			fmt.Println(installGuidance)
		}
		return nil
	}
	if action == "resolve" && len(rest) == 1 && tool == "" {
		tool = rest[0]
		rest = nil
	}
	if len(rest) != 0 {
		return fmt.Errorf("unexpected arguments: %s", strings.Join(rest, " "))
	}
	if action == "run" && child == nil {
		return fmt.Errorf("tool run requires -- before child arguments")
	}
	if action != "install" && action != "list" && tool == "" {
		return fmt.Errorf("%s requires a tool name", action)
	}
	ref, err = resolveSessionReference("tool "+action, ref, nil)
	if err != nil {
		return err
	}
	s, err := env.InspectSession(ref)
	if err != nil {
		return err
	}
	store, err := candidateStore()
	if err != nil {
		return err
	}
	if action == "run" {
		prior, e := store.Load(candidateSession(s), tool, false)
		if e != nil {
			return e
		}
		if prior.PendingInstall != nil {
			return pendingCandidateExecutionError(prior)
		}
		if prior.NeedsRefresh() {
			return legacyCandidateExecutionError(s, prior)
		}
	}
	exclusive := action == "install" || action == "remove"
	var unlock func()
	if action == "list" || action == "resolve" {
		unlock, err = store.ReadLock(candidateSession(s))
	} else {
		unlock, err = store.Lock(candidateSession(s), exclusive)
	}
	if err != nil {
		return err
	}
	defer unlock()
	// safety: cleanup may invalidate membership between the first lookup and the lock.
	s, err = env.InspectSession("id:" + s.ID)
	if err != nil {
		return err
	}
	switch action {
	case "install":
		var selected *env.RepositoryState
		for _, r := range s.Repositories {
			if r.Name == repo || r.Path == repo || r.Source == repo {
				copy := r
				if selected != nil {
					return fmt.Errorf("repository %q is ambiguous", repo)
				}
				selected = &copy
			}
		}
		if selected == nil {
			return fmt.Errorf("--repo must select a repository attached to environment %d", s.Number)
		}
		project, e := projectenv.Open(selected.Path, "", "")
		if e != nil {
			return e
		}
		if tool == "" {
			if len(project.Manifest.Tools) != 1 {
				names := make([]string, 0, len(project.Manifest.Tools))
				for name := range project.Manifest.Tools {
					names = append(names, name)
				}
				sort.Strings(names)
				return fmt.Errorf("choose --tool from declared installers: %s", strings.Join(names, ", "))
			}
			for name := range project.Manifest.Tools {
				tool = name
			}
		}
		hook, ok := project.Manifest.Tools[tool]
		if !ok {
			return fmt.Errorf("tool %q has no .xwing-env.yaml install contract", tool)
		}
		preview := candidate.Record{FormatVersion: 2, RuntimeContract: candidate.CurrentRuntimeContract, Tool: tool, Profile: hook.Runtime, Source: selected.Path, RuntimeRoot: filepath.Join(store.Root, s.ID, tool, "runtime"), Binary: filepath.Join(store.Root, s.ID, tool, "preview", tool), Bin: filepath.Join(store.Root, s.ID, tool, "bin")}
		if _, e = toolruntime.Describe(runtimeSpec(s, preview)); e != nil {
			return e
		}

		prior, priorErr := store.Load(candidateSession(s), tool, false)
		if priorErr != nil && !os.IsNotExist(priorErr) {
			return priorErr
		}
		if priorErr == nil && prior.PendingInstall != nil {
			if e = store.RetirePending(context.Background(), candidateSession(s), tool); e != nil {
				return &candidateExitError{err: e, code: 2}
			}
			prior, priorErr = store.Load(candidateSession(s), tool, false)
			if priorErr != nil && !os.IsNotExist(priorErr) {
				return priorErr
			}
		}
		if priorErr == nil && prior.Binary != "" {
			if prior.Profile != "build-only" {
				if e = toolruntime.Stop(runtimeSpec(s, prior)); e != nil {
					return fmt.Errorf("candidate runtime is not verified inactive; no legacy cleanup was invoked: %w", e)
				}
			}
			if prior.FormatVersion == 1 {
				if _, _, e = store.Fence(candidateSession(s), tool); e != nil {
					return e
				}
			}
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		r, e := store.Install(ctx, candidateSession(s), selected.Path, tool, hook, os.Stderr)
		if e != nil {
			var incomplete *processowner.IncompleteError
			if errors.As(e, &incomplete) {
				return &candidateExitError{err: e, code: 2}
			}
			return e
		}
		return printCandidate(s, r, output)
	case "list":
		views, e := candidateViews(s, store)
		if e != nil {
			return e
		}
		if tool != "" {
			filtered := views[:0]
			for _, v := range views {
				if v.Tool == tool {
					filtered = append(filtered, v)
				}
			}
			views = filtered
		}
		if wantJSON(output) {
			return ndjson.Write(os.Stdout, views)
		}
		for _, v := range views {
			if e = printCandidate(s, v.Record, output); e != nil {
				return e
			}
		}
		if len(views) == 0 {
			fmt.Println("no candidate tools; declare .xwing-env.yaml tools and run xwing tool install --session <environment> --repo <repository>")
		}
		return nil
	case "resolve", "run", "remove":
		r, e := store.Load(candidateSession(s), tool, action == "resolve")
		if e != nil {
			return e
		}
		attached := false
		for _, repository := range s.Repositories {
			attached = attached || repository.Path == r.Source
		}
		if !attached {
			return fmt.Errorf("candidate source is no longer attached to its environment")
		}
		spec := runtimeSpec(s, r)
		if action == "remove" {
			if e = store.RetirePending(context.Background(), candidateSession(s), tool); e != nil {
				return &candidateExitError{err: e, code: 2}
			}
			if r.Binary != "" && r.Profile != "build-only" {
				if e = toolruntime.Stop(spec); e != nil {
					return e
				}
			}
			if action == "remove" {
				if e = store.Remove(candidateSession(s), tool); e != nil {
					return e
				}
			}
			if wantJSON(output) {
				return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "candidate_lifecycle", "tool": tool, "action": action, "runtime_retained": r.RuntimeRoot})
			}
			fmt.Printf("removed %s; runtime retained: %s\n", tool, r.RuntimeRoot)
			return nil
		}
		if r.PendingInstall != nil {
			return pendingCandidateExecutionError(r)
		}
		if (action == "run" || action == "resolve") && r.NeedsRefresh() {
			return legacyCandidateExecutionError(s, r)
		}
		if r.Status == "missing" || r.Status == "damaged" {
			return fmt.Errorf("candidate %s is %s: %s; reinstall through xwing tool install", tool, r.Status, r.Problem)
		}
		if action == "resolve" {
			return printCandidate(s, r, output)
		}
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		spec.WorkDir, err = os.Getwd()
		if err != nil {
			return err
		}
		runErr := toolruntime.Run(ctx, spec, child, os.Stdin, os.Stdout, os.Stderr)
		return candidateRunError(runErr)
	default:
		return fmt.Errorf("unknown candidate action %s", action)
	}
}

func printCandidate(s env.Session, r candidate.Record, output string) error {
	description, err := describeCandidate(s, r)
	if err != nil {
		return err
	}
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(candidateView{r, description})
	}
	if output == "plain" {
		fmt.Println(r.Launcher)
		return nil
	}
	fmt.Printf("%s  %s  generation=%s dirty=%t\n  source: %s\n  binary: %s\n  runtime: %s\n", r.Tool, r.Status, r.Generation, r.Identity.Dirty, r.Source, r.Binary, r.RuntimeRoot)
	fmt.Printf("  launcher: %s\n", r.Launcher)
	if !description.Supported {
		fmt.Println("  execution: unavailable (build-only)")
	} else {
		fmt.Printf("  execution: %s (%s)\n", description.Activity, description.Profile)
	}
	if r.Problem != "" {
		fmt.Printf("  problem: %s\n", r.Problem)
	}
	if r.BuildLog != "" {
		fmt.Printf("  build log: %s\n", r.BuildLog)
	}
	if r.LastFailed != "" {
		fmt.Printf("  last failed: %s\n", r.LastFailed)
	}
	return nil
}

type candidateExitError struct {
	err    error
	code   int
	signal syscall.Signal
}

func (e *candidateExitError) Error() string { return e.err.Error() }

func legacyCandidateExecutionError(s env.Session, r candidate.Record) error {
	return &candidateExitError{code: 2, err: fmt.Errorf("candidate %s in environment %d requires a protected-runtime refresh; run current xwing init to fence legacy launchers, then xwing tool install --session %d --repo %s after its runtime is verified inactive; do not execute the retained legacy manager", r.Tool, s.Number, s.Number, r.Source)}
}

func describeCandidate(s env.Session, r candidate.Record) (toolruntime.Description, error) {
	if r.PendingInstall != nil {
		return toolruntime.Description{Profile: r.Profile, Activity: "cleanup_unverified", ProcessScope: "installer cleanup pending", Unsupported: []string{"retry current xwing tool install or remove to verify owner cleanup"}}, nil
	}
	if r.NeedsRefresh() {
		return toolruntime.Description{Profile: r.Profile, Activity: "refresh_required", ProcessScope: "legacy runtime; execution refused", Unsupported: []string{"refresh through current Xwing before execution"}}, nil
	}
	return toolruntime.Describe(runtimeSpec(s, r))
}

func pendingCandidateExecutionError(r candidate.Record) error {
	return &candidateExitError{code: 2, err: fmt.Errorf("candidate %s has unverified installer cleanup; retry current xwing tool install or remove before running it", r.Tool)}
}

func candidateRunError(runErr error) error {
	var incomplete *processowner.IncompleteError
	if errors.As(runErr, &incomplete) {
		return &candidateExitError{err: runErr, code: 2}
	}
	var exited *exec.ExitError
	if errors.As(runErr, &exited) {
		status := exited.ExitCode()
		var sig syscall.Signal
		if wait, ok := exited.Sys().(syscall.WaitStatus); ok && wait.Signaled() {
			sig = wait.Signal()
			status = 128 + int(sig)
		}
		return &candidateExitError{err: runErr, code: status, signal: sig}
	}
	var status interface{ ExitCode() int }
	if errors.As(runErr, &status) {
		var signaled interface{ SignalCode() int }
		var sig syscall.Signal
		if errors.As(runErr, &signaled) {
			sig = syscall.Signal(signaled.SignalCode())
		}
		return &candidateExitError{err: runErr, code: status.ExitCode(), signal: sig}
	}
	return runErr
}
