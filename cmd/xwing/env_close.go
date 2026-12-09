package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/toolruntime"
)

const envCloseHelp = `Close an environment and retain its work for restoration.

Usage:
  xwing env close [--session <environment>] [-o pretty|json|plain]

Stops owned managed apps and candidate services, removes candidate launchers,
then archives worktrees, including modified and untracked files. Branches,
logs, and candidate runtime data remain. Restore with xwing env restore.
Active foreground commands, unverified process ownership, and external holds
(xwing env hold list) prevent closure before anything stops.
Failures report completed steps; retry after resolving the reported blocker.
Closing an already archived environment succeeds without changing it.
Plain output prints the archive path; JSON includes app and tool outcomes.
`

type envCloseAppOutcome struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

type envCloseResult struct {
	Kind         string               `json:"kind"`
	ID           string               `json:"id"`
	Number       int                  `json:"number"`
	Name         string               `json:"name"`
	Status       string               `json:"status"`
	Path         string               `json:"path"`
	Apps         []envCloseAppOutcome `json:"apps"`
	RemovedTools []string             `json:"removed_tools"`
	Error        string               `json:"error,omitempty"`
}

func cmdEnvClose(args []string) error {
	var ref, output string
	var help bool
	rest, err := extractFlags(args, map[string]*string{"session": &ref, "o": &output}, map[string]*bool{"help": &help, "h": &help})
	if err != nil {
		return err
	}
	if help {
		if wantJSON(output) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": envCloseHelp})
		}
		_, err := fmt.Fprint(os.Stdout, envCloseHelp)
		return err
	}
	ref, err = resolveSessionReference("close", ref, rest)
	if err != nil {
		return err
	}
	session, err := resolveCloseSession(ref)
	if err != nil {
		return err
	}
	result := envCloseResult{Kind: "environment", ID: session.ID, Number: session.Number, Name: session.Name, Status: session.Status, Path: env.SessionPath(session.ID), Apps: []envCloseAppOutcome{}, RemovedTools: []string{}}
	closeErr := closeEnvironment(session, &result)
	if closeErr != nil {
		result.Error = closeErr.Error()
	}
	if wantJSON(output) {
		return errors.Join(closeErr, json.NewEncoder(os.Stdout).Encode(result))
	}
	if closeErr != nil {
		fmt.Fprintf(os.Stderr, "close incomplete: %d app outcomes, %d candidate tools removed; %s\n", len(result.Apps), len(result.RemovedTools), result.Path)
		return closeErr
	}
	if output == "plain" {
		fmt.Println(result.Path)
	} else {
		fmt.Printf("closed %s at %s (%d apps stopped, %d candidate tools removed)\n", result.ID, result.Path, len(result.Apps), len(result.RemovedTools))
	}
	return nil
}

func closeEnvironment(session env.Session, result *envCloseResult) error {
	if session.Status == "archived" {
		result.Path = env.SessionStoragePath(session)
		return nil
	}
	retirement, err := env.BeginRetirement(session.ID)
	if err != nil {
		return err
	}
	defer retirement.Release()
	if err := stopEnvironment(retirement.Session, result); err != nil {
		return err
	}

	recordWorkspaceEvent(session, "environment.closing", "", nil)
	archived, err := retirement.Archive()
	if archived.Status == "archived" {
		result.Status, result.Path = archived.Status, env.SessionStoragePath(archived)
	}
	if err != nil {
		return fmt.Errorf("archive environment: %w", err)
	}
	return nil
}

func resolveCloseSession(ref string) (env.Session, error) {
	session, findErr := env.FindSession(ref)
	if findErr == nil {
		return session, nil
	}
	ref = strings.TrimSpace(ref)
	exactID, isID := strings.CutPrefix(ref, "id:")
	active, err := env.ListSessions("")
	if err != nil {
		return env.Session{}, errors.Join(findErr, err)
	}
	// safety: an ambiguous active reference cannot become a successful archived close.
	for _, session := range active {
		if isID && exactID == session.ID || !isID && (session.Name == ref || session.Ticket != "" && session.Ticket == ref || strconv.Itoa(session.Number) == strings.TrimPrefix(ref, "#") || strings.HasPrefix(session.ID, ref)) {
			return env.Session{}, findErr
		}
	}
	archives, err := env.ListArchived()
	if err != nil {
		return env.Session{}, errors.Join(findErr, err)
	}
	var matches []env.Session
	for _, archived := range archives {
		matchesID := isID && archived.ID == exactID
		matchesRef := !isID && (archived.ID == ref || archived.Name == ref || archived.Ticket != "" && archived.Ticket == ref || strconv.Itoa(archived.Number) == strings.TrimPrefix(ref, "#"))
		if matchesID || matchesRef {
			matches = append(matches, archived)
		}
	}
	if len(matches) == 1 {
		recordArchivedAgentPresence(matches[0])
		return matches[0], nil
	}
	if len(matches) > 1 {
		return env.Session{}, fmt.Errorf("archived environment reference %q is ambiguous; use its ID", ref)
	}
	return env.Session{}, findErr
}

func stopEnvironment(session env.Session, result *envCloseResult) error {
	apps, err := appRunStore().StopSession(projectCommandContext, session.ID)
	for _, app := range apps {
		result.Apps = append(result.Apps, envCloseAppOutcome{ID: app.ID, Name: app.Name, Status: app.Status, Error: app.Error})
	}
	if err != nil {
		return fmt.Errorf("stop environment apps: %w", err)
	}
	removed, err := retireCandidateTools(session)
	result.RemovedTools = append(result.RemovedTools, removed...)
	return err
}

// retireCandidateTools stops, unpublishes, and removes an environment's
// candidate tools, reporting the ones it removed.
func retireCandidateTools(session env.Session) ([]string, error) {
	store, err := candidateStore()
	if err != nil {
		return nil, err
	}
	unlock, err := store.Lock(candidateSession(session), true)
	if err != nil {
		return nil, fmt.Errorf("active commands prevent closure: %w", err)
	}
	defer unlock()
	records, err := store.List(candidateSession(session), false)
	if err != nil {
		return nil, fmt.Errorf("retire candidate tools: %w", err)
	}
	var removed []string
	for _, record := range records {
		if err := store.RetirePending(projectCommandContext, candidateSession(session), record.Tool); err != nil {
			return removed, fmt.Errorf("retire candidate tools: %w", err)
		}
		if record.Binary != "" && record.Profile != "build-only" {
			if err := toolruntime.Stop(runtimeSpec(session, record)); err != nil {
				return removed, fmt.Errorf("retire candidate tools: %w", err)
			}
		}
		if err := store.Remove(candidateSession(session), record.Tool); err != nil {
			return removed, fmt.Errorf("retire candidate tools: %w", err)
		}
		removed = append(removed, record.Tool)
	}
	return removed, nil
}
