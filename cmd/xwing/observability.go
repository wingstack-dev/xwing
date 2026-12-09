package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/ndjson"
)

type healthCheck struct {
	Status     string `json:"status"`
	Code       string `json:"code"`
	Repository string `json:"repository,omitempty"`
	Message    string `json:"message"`
}

type healthReport struct {
	Status                string        `json:"status"`
	Environment           string        `json:"environment"`
	Number                int           `json:"number"`
	Dirty                 int           `json:"dirty"`
	Behind                int           `json:"behind"`
	Missing               int           `json:"missing"`
	Pending               int           `json:"pending"`
	DependencyIssues      int           `json:"dependency_issues"`
	InterruptedOperations int           `json:"interrupted_operations"`
	Checks                []healthCheck `json:"checks,omitempty"`
}

type workspaceContext struct {
	CandidateTools candidateDiscovery `json:"candidate_tools"`
	Candidates     []candidateView    `json:"candidates"`
	Session        env.Session        `json:"session"`
	Health         healthReport       `json:"health"`
	Links          []workspaceLink    `json:"links"`
	RecentEvents   []env.Event        `json:"recent_events"`
	AgentSessions  []env.AgentSession `json:"agent_sessions"`
}

func cmdActivity(args []string) error {
	var sessionRef, sinceValue, limitValue, output string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "since": &sinceValue, "limit": &limitValue, "o": &output}, nil)
	if err != nil {
		return err
	}
	if len(rest) != 0 {
		return fmt.Errorf("usage: xwing env activity [environment] [--session environment] [--since duration|time] [--limit count] [-o pretty|json|plain]")
	}
	s, err := resolveObservedSession(env.LookupSession, sessionRef)
	if err != nil {
		return err
	}
	since, err := parseSince(sinceValue)
	if err != nil {
		return err
	}
	limit := 50
	if limitValue != "" {
		limit, err = strconv.Atoi(limitValue)
		if err != nil || limit < 1 {
			return fmt.Errorf("--limit must be a positive integer")
		}
	}
	events, err := env.ReadEvents(s.ID, since, limit)
	if err != nil {
		return err
	}
	if wantJSON(output) {
		return ndjson.Write(os.Stdout, events)
	}
	for _, event := range events {
		if output == "plain" {
			fmt.Println(event.Type)
			continue
		}
		fmt.Printf("%s  %-24s", event.At, event.Type)
		if event.Repository != "" {
			fmt.Printf("  %s", event.Repository)
		}
		if len(event.Details) > 0 {
			fmt.Printf("  %s", formatEventDetails(event.Details))
		}
		if event.Agent != nil {
			fmt.Printf("  agent=%s", event.Agent.Harness)
			if event.Agent.Session != "" {
				fmt.Printf(" session=%s", event.Agent.Session)
			}
		}
		fmt.Println()
	}
	return nil
}

func cmdHealth(args []string) error {
	s, output, err := parseObservedCommand(args, "health", false)
	if err != nil {
		return err
	}
	report := inspectHealth(s)
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if output == "plain" {
		fmt.Println(report.Status)
		return nil
	}
	fmt.Printf("environment #%03d health=%s dirty=%d behind=%d missing=%d pending=%d dependencies=%d interrupted=%d\n", report.Number, report.Status, report.Dirty, report.Behind, report.Missing, report.Pending, report.DependencyIssues, report.InterruptedOperations)
	return nil
}

func cmdDoctor(args []string) error {
	s, output, err := parseObservedCommand(args, "doctor", false)
	if err != nil {
		return err
	}
	report := inspectHealth(s)
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if output == "plain" {
		for _, check := range report.Checks {
			if check.Status != "ok" {
				fmt.Printf("%s\t%s\t%s\n", check.Code, check.Repository, check.Message)
			}
		}
		return nil
	}
	fmt.Printf("Xwing doctor - environment #%03d (%s)\n", report.Number, report.Status)
	for _, check := range report.Checks {
		glyph := "✓"
		if check.Status == "attention" {
			glyph = "!"
		} else if check.Status == "error" {
			glyph = "✗"
		}
		label := check.Code
		if check.Repository != "" {
			label = check.Repository + ": " + label
		}
		fmt.Printf("  %s %-28s %s\n", glyph, label, check.Message)
	}
	return nil
}

func cmdContext(args []string) error {
	s, output, err := parseObservedCommand(args, "context", true)
	if err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var (
		events         []env.Event
		eventsErr      error
		candidates     []candidateView
		candidatesErr  error
		agents         []env.AgentSession
		agentsErr      error
		lifecycle      env.Lifecycle
		report         healthReport
		links          []workspaceLink
		candidateTools candidateDiscovery
		wg             sync.WaitGroup
	)
	now := time.Now()
	wg.Add(6)
	go func() {
		defer wg.Done()
		events, eventsErr = env.ReadEvents(s.ID, time.Time{}, 10)
	}()
	go func() {
		defer wg.Done()
		// safety: candidateViews takes a shared candidate flock while AssessLifecycle
		// takes an exclusive one when due; serialize them to prevent self-contention.
		store, storeErr := candidateStore()
		if storeErr != nil {
			candidatesErr = storeErr
		} else {
			candidates, candidatesErr = candidateViews(s, store)
		}
		lifecycle = env.AssessLifecycle(s, now)
	}()
	go func() {
		defer wg.Done()
		agents, agentsErr = env.AgentSessions(s.ID)
	}()
	go func() {
		defer wg.Done()
		report = inspectHealthWithoutLifecycle(s)
	}()
	go func() {
		defer wg.Done()
		links = resolveWorkspaceLinks(s, cfg)
	}()
	go func() {
		defer wg.Done()
		candidateTools = discoverCandidateInstallers(s)
	}()
	wg.Wait()
	if eventsErr != nil {
		return eventsErr
	}
	if candidatesErr != nil {
		return candidatesErr
	}
	if agentsErr != nil {
		return agentsErr
	}
	appendLifecycleHealth(&report, lifecycle)
	s.Lifecycle = &lifecycle
	projection := workspaceContext{Session: s, Health: report, Links: links, RecentEvents: events, AgentSessions: agents, Candidates: candidates, CandidateTools: candidateTools}
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(projection)
	}
	if output == "plain" {
		printCandidateDiscovery(os.Stderr, os.Stderr, projection.CandidateTools)
		fmt.Println(env.SessionPath(s.ID))
		return nil
	}
	fmt.Printf("Environment #%03d - %s\nHealth: %s\nLifecycle: %s\nRoot: %s\nRepositories: %d  References: %d  Links: %d  Recent events: %d\n", s.Number, s.Name, projection.Health.Status, lifecycleSummary(lifecycle), env.SessionPath(s.ID), len(s.Repositories), len(s.References), len(projection.Links), len(events))
	for _, blocker := range lifecycle.Blockers {
		fmt.Printf("Lifecycle blocked: %s\n", blocker)
	}
	for _, reference := range s.References {
		fmt.Printf("Reference: %s (detached) %s\n", reference.Name, reference.Path)
	}
	for _, candidate := range projection.Candidates {
		fmt.Printf("Candidate: %s %s %s\n", candidate.Tool, candidate.Status, candidate.Launcher)
	}
	for _, agent := range agents {
		fmt.Printf("Agent: %s", agent.Harness)
		if agent.Session != "" {
			fmt.Printf(" %s", agent.Session)
		}
		fmt.Printf(" last seen %s", agent.LastSeen)
		if resume := agentResumeCommand(agent); resume != "" {
			fmt.Printf(" (resume: %s)", resume)
		}
		fmt.Println()
	}
	printCandidateDiscovery(os.Stdout, os.Stderr, projection.CandidateTools)
	return nil
}

// parseObservedCommand resolves the observed environment. Health checks pass
// recordPresence false because diagnosing an environment is not an agent
// working in it.
func parseObservedCommand(args []string, name string, recordPresence bool) (env.Session, string, error) {
	var sessionRef, output string
	rest, err := extractFlags(args, map[string]*string{"session": &sessionRef, "o": &output}, nil)
	if err != nil {
		return env.Session{}, "", err
	}
	if len(rest) != 0 {
		return env.Session{}, "", fmt.Errorf("usage: xwing %s [environment] [--session environment] [-o pretty|json|plain]", name)
	}
	resolve, status := env.FindSession, env.StatusSession
	if !recordPresence {
		resolve, status = env.LookupSession, env.LookupStatusSession
	}
	s, err := resolveObservedSession(resolve, sessionRef)
	if err != nil {
		return env.Session{}, "", err
	}
	s, err = status(immutableSessionRef(s.ID))
	return s, output, err
}

func resolveObservedSession(resolve func(string) (env.Session, error), ref string) (env.Session, error) {
	if strings.TrimSpace(ref) == "" || ref == "current" {
		return env.SessionForPath(".")
	}
	return resolve(ref)
}

func parseSince(value string) (time.Time, error) {
	if strings.TrimSpace(value) == "" {
		return time.Time{}, nil
	}
	if duration, err := time.ParseDuration(value); err == nil {
		return time.Now().Add(-duration), nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("--since must be a duration such as 2h or an RFC3339 timestamp")
	}
	return parsed, nil
}

var interruptedGitOps = []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD"}

type repoHealthResult struct {
	dirty                 int
	behind                int
	missing               int
	dependencyIssues      int
	interruptedOperations int
	checks                []healthCheck
}

func (r *repoHealthResult) add(status, code, repository, message string) {
	r.checks = append(r.checks, healthCheck{Status: status, Code: code, Repository: repository, Message: message})
}

func inspectHealth(s env.Session) healthReport {
	var (
		report    healthReport
		lifecycle env.Lifecycle
		wg        sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		report = inspectHealthWithoutLifecycle(s)
	}()
	go func() {
		defer wg.Done()
		lifecycle = env.AssessLifecycle(s, time.Now())
	}()
	wg.Wait()
	appendLifecycleHealth(&report, lifecycle)
	return report
}

func appendLifecycleHealth(report *healthReport, lifecycle env.Lifecycle) {
	message := lifecycleSummary(lifecycle)
	if len(lifecycle.Blockers) > 0 {
		message += ": " + strings.Join(lifecycle.Blockers, "; ")
	}
	addHealthCheck(report, "ok", "lifecycle."+lifecycle.Action, "", message)
}

func addHealthCheck(report *healthReport, status, code, repository, message string) {
	report.Checks = append(report.Checks, healthCheck{Status: status, Code: code, Repository: repository, Message: message})
	if status == "error" {
		report.Status = "error"
	} else if status == "attention" && report.Status == "healthy" {
		report.Status = "attention"
	}
}

func inspectHealthWithoutLifecycle(s env.Session) healthReport {
	report := healthReport{Status: "healthy", Environment: s.ID, Number: s.Number, Pending: len(s.PendingRepositories), Checks: []healthCheck{}}
	if len(s.PendingRepositories) > 0 {
		addHealthCheck(&report, "attention", "repositories.pending", "", fmt.Sprintf("%d repository setup attempt(s) need retry", len(s.PendingRepositories)))
	} else {
		addHealthCheck(&report, "ok", "repositories.pending", "", "none")
	}
	for _, repo := range s.References {
		if _, err := os.Stat(repo.Path); err != nil {
			report.Missing++
			addHealthCheck(&report, "attention", "reference.missing", repo.Name, repo.Path)
			continue
		}
		if repo.Dirty {
			report.Dirty++
			addHealthCheck(&report, "attention", "reference.dirty", repo.Name, "reference contains local work; attach it before editing or cleanup")
		}
		if repo.RefreshReason != "" {
			addHealthCheck(&report, "attention", "reference.refresh", repo.Name, repo.RefreshReason)
		}
	}
	repoResults := make([]repoHealthResult, len(s.Repositories))
	if len(s.Repositories) == 1 {
		repoResults[0] = inspectRepositoryHealth(s.Repositories[0])
	} else if len(s.Repositories) > 1 {
		workers := min(len(s.Repositories), 8)
		jobs := make(chan int, len(s.Repositories))
		for i := range s.Repositories {
			jobs <- i
		}
		close(jobs)
		var wg sync.WaitGroup
		wg.Add(workers)
		for range workers {
			go func() {
				defer wg.Done()
				for i := range jobs {
					repoResults[i] = inspectRepositoryHealth(s.Repositories[i])
				}
			}()
		}
		wg.Wait()
	}
	for _, res := range repoResults {
		report.Dirty += res.dirty
		report.Behind += res.behind
		report.Missing += res.missing
		report.DependencyIssues += res.dependencyIssues
		report.InterruptedOperations += res.interruptedOperations
		for _, check := range res.checks {
			addHealthCheck(&report, check.Status, check.Code, check.Repository, check.Message)
		}
	}
	hookGroups := []struct {
		kind  string
		hooks []string
	}{
		{"enter", s.Hooks.Enter},
		{"refresh", s.Hooks.Refresh},
		{"archive", s.Hooks.Archive},
	}
	for _, group := range hookGroups {
		for _, hook := range group.hooks {
			command := exec.Command("/bin/sh", "-n", "-c", hook)
			if err := command.Run(); err != nil {
				addHealthCheck(&report, "attention", "hook.invalid", "", fmt.Sprintf("%s: %s", group.kind, hook))
			}
		}
	}
	if len(report.Checks) == 0 {
		addHealthCheck(&report, "ok", "environment.empty", "", "no repositories")
	}
	return report
}

func inspectRepositoryHealth(repo env.RepositoryState) repoHealthResult {
	var res repoHealthResult
	if _, err := os.Stat(repo.Source); err != nil {
		res.missing++
		res.add("error", "source.missing", repo.Name, repo.Source)
		return res
	}
	if _, err := os.Stat(repo.Path); err != nil {
		res.missing++
		res.add("error", "worktree.missing", repo.Name, repo.Path)
		return res
	}

	var (
		bound        string
		boundErr     error
		hasOrigin    bool
		actualBranch string
		branchErr    error
		count        string
		countErr     error
		unconfigured []env.DependencyRoot
		interrupted  []string
		wg           sync.WaitGroup
	)
	wg.Add(5)
	go func() {
		defer wg.Done()
		bound, boundErr, hasOrigin = inspectSourceConfig(repo.Source)
	}()
	go func() {
		defer wg.Done()
		actualBranch, branchErr = gitOutput(repo.Path, "branch", "--show-current")
	}()
	go func() {
		defer wg.Done()
		count, countErr = gitOutput(repo.Path, "--no-optional-locks", "rev-list", "--count", "HEAD", "--not", "--remotes")
	}()
	go func() {
		defer wg.Done()
		unconfigured = env.UnconfiguredDependencyRoots(repo.Path, repo.Dependencies)
	}()
	go func() {
		defer wg.Done()
		interrupted = detectInterruptedGitOps(repo.Path)
	}()
	wg.Wait()

	switch {
	case boundErr == nil && bound != "":
		res.add("error", "source.core-worktree", repo.Name,
			fmt.Sprintf("core.worktree makes %s resolve to %s; clear it with: git -C %s config --local --unset core.worktree", repo.Source, bound, repo.Source))
	case boundErr != nil && !configKeyAbsent(boundErr):
		res.add("attention", "source.core-worktree", repo.Name,
			fmt.Sprintf("cannot read core.worktree in %s: %v", repo.Source, boundErr))
	}
	if branchErr != nil {
		res.add("error", "git.unreadable", repo.Name, branchErr.Error())
	} else if actualBranch != repo.Branch {
		res.add("attention", "branch.mismatch", repo.Name, fmt.Sprintf("manifest=%s git=%s", repo.Branch, actualBranch))
	} else {
		res.add("ok", "branch.matches", repo.Name, actualBranch)
	}
	if repo.Dirty {
		res.dirty++
		res.add("attention", "worktree.dirty", repo.Name, "uncommitted changes")
	}
	if repo.Behind > 0 {
		res.behind++
		res.add("attention", "branch.behind", repo.Name, fmt.Sprintf("%d commit(s) behind base", repo.Behind))
	}
	if !hasOrigin {
		res.add("attention", "remote.missing", repo.Name, "origin is not configured")
	}
	if countErr != nil {
		res.add("attention", "branch.portability-unknown", repo.Name, countErr.Error())
	} else if count != "0" {
		res.add("attention", "branch.unpushed", repo.Name, fmt.Sprintf("%s commit(s) on no remote-tracking branch; push before resuming on another machine", count))
	}
	for _, dependency := range repo.Dependencies {
		if dependency.Status == "ready" {
			res.add("ok", "dependencies.ready", repo.Name, dependency.Path+" matches its lockfile and tool identity")
			continue
		}
		res.dependencyIssues++
		status := "attention"
		if dependency.Status == "error" {
			status = "error"
		}
		res.add(status, "dependencies."+dependency.Status, repo.Name, dependency.Path+": "+dependency.Reason)
	}
	for _, root := range unconfigured {
		if root.AppInstall {
			status, code, message := appDependencyHealth(repo.Path, root.Path)
			if status != "ok" {
				res.dependencyIssues++
			}
			res.add(status, code, repo.Name, message)
			continue
		}
		res.add("attention", "dependencies.unconfigured", repo.Name,
			fmt.Sprintf("%s has a %s lockfile that no dependencies entry covers; add \"- path: %s\" with \"manager: %s\" under repositories.%s.dependencies in %s", root.Path, root.Manager, root.Path, root.Manager, repo.Name, config.Path()))
	}
	for _, operation := range interrupted {
		res.interruptedOperations++
		res.add("attention", "git.operation-interrupted", repo.Name, strings.ToLower(strings.ReplaceAll(operation, "_HEAD", "")))
	}
	return res
}

func inspectSourceConfig(source string) (coreWorktree string, worktreeErr error, hasOrigin bool) {
	out, err := gitOutput(source, "config", "--local", "--get-regexp", `^(core\.worktree|remote\.origin\.url)$`)
	if err == nil {
		for _, line := range strings.Split(out, "\n") {
			key, val, ok := strings.Cut(line, " ")
			if !ok {
				key = strings.TrimSpace(line)
				val = ""
			}
			switch strings.ToLower(key) {
			case "core.worktree":
				coreWorktree = strings.TrimSpace(val)
			case "remote.origin.url":
				if strings.TrimSpace(val) != "" {
					hasOrigin = true
				}
			}
		}
		if !hasOrigin {
			_, remoteErr := gitOutput(source, "remote", "get-url", "origin")
			hasOrigin = remoteErr == nil
		}
		return coreWorktree, nil, hasOrigin
	}
	_, remoteErr := gitOutput(source, "remote", "get-url", "origin")
	return "", err, remoteErr == nil
}

func detectInterruptedGitOps(repoPath string) []string {
	var found []string
	if gitDir, ok := env.GitDir(repoPath); ok {
		for _, operation := range interruptedGitOps {
			if _, err := os.Stat(filepath.Join(gitDir, operation)); err == nil {
				found = append(found, operation)
			}
		}
		return found
	}
	args := make([]string, 0, 1+len(interruptedGitOps)*2)
	args = append(args, "rev-parse")
	for _, operation := range interruptedGitOps {
		args = append(args, "--git-path", operation)
	}
	out, err := gitOutput(repoPath, args...)
	if err != nil {
		return nil
	}
	lines := strings.Split(out, "\n")
	for i, operation := range interruptedGitOps {
		if i >= len(lines) {
			break
		}
		path := strings.TrimSpace(lines[i])
		if path == "" {
			continue
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(repoPath, path)
		}
		if _, statErr := os.Stat(path); statErr == nil {
			found = append(found, operation)
		}
	}
	return found
}

// configKeyAbsent reports whether err is `git config --get` answering that the key
// is not set, which is the healthy case. Every other failure is a repository that
// could not answer -- an empty core.worktree makes git itself refuse -- and silence
// there would report a broken checkout as healthy.
func configKeyAbsent(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}

func gitOutput(dir string, args ...string) (string, error) {
	command := gitenv.Command(dir, args...)
	out, err := command.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return strings.TrimSpace(string(out)), nil
}

func formatEventDetails(details map[string]string) string {
	keys := make([]string, 0, len(details))
	for key := range details {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		if details[key] != "" {
			parts = append(parts, key+"="+details[key])
		}
	}
	return strings.Join(parts, " ")
}

// agentResumeCommand returns the harness command that reopens an agent session,
// or "" when the harness or its session ID is unknown.
func agentResumeCommand(agent env.AgentSession) string {
	if agent.Session == "" {
		return ""
	}
	switch agent.Harness {
	case "claude-code":
		return "claude --resume " + agent.Session
	case "codex":
		return "codex resume " + agent.Session
	}
	return ""
}

func appDependencyHealth(repoPath, root string) (string, string, string) {
	info, err := os.Stat(filepath.Join(repoPath, root, "node_modules"))
	if err != nil || !info.IsDir() {
		return "attention", "dependencies.app-missing", root + ": app-owned node_modules is missing or unreadable; run xwing app install --path " + repoPath
	}
	return "ok", "dependencies.app-managed", root + ": node_modules is present; commands.install owns setup (freshness is not verified)"
}
