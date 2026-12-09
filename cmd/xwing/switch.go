package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/ndjson"
)

const switchUsage = `Jump to an environment, or pick one.

Usage:
  xwing switch                        pick from every environment, most recently used first
  xwing switch <#n|name|ticket|id>    jump straight there
  xwing switch -                      return to the environment you left
  xwing switch <query>                search metadata when nothing matches exactly

Flags:
  --repo <name>   land in that repository's worktree instead of the root
  --all           include archived environments; choosing one restores it
  -o, --output    pretty|json|plain (json lists candidates instead of choosing)

The shell function from "xwing config shell-init" changes directory to the
printed path and remembers the environment you left for "switch -". Switch
does not fetch repositories or prepare dependencies; run "xwing env refresh"
when you want that work. A query matches every term against the handle, ID,
name, profile, status, tickets and
pull requests with their titles, notes, agent sessions, commit subjects on
each branch, and
each repository, reference, and pending repository's name, source, branch,
and base; exact values rank first. Rows
lead with * on the current environment, then the handle, last use, health,
ticket, name, and each repository with its branch. The preview pane carries
links, repository paths, and note history, then under a divider the agent
sessions and commit subjects that search reads from the activity log and Git. Enter opens; ctrl-e edits, ctrl-r
refreshes, ctrl-a archives, and ctrl-y copies the root path.
`

// previousEnvironmentVariable carries the immutable session ID the shell
// function recorded before the last change of directory.
const previousEnvironmentVariable = "XWING_PREVIOUS"

func cmdSwitch(args []string) error {
	if helpRequested(args) {
		fmt.Print(switchUsage)
		return nil
	}
	var repo, output string
	var all bool
	rest, err := extractFlags(args, map[string]*string{"repo": &repo, "o": &output}, map[string]*bool{"all": &all})
	if err != nil {
		return err
	}
	if len(rest) > 1 {
		return fmt.Errorf("usage: xwing switch [<environment>|-] [--repo <name>] [--all]")
	}
	ref := ""
	if len(rest) == 1 {
		ref = strings.TrimSpace(rest[0])
	}
	if ref == "-" {
		previous := os.Getenv(previousEnvironmentVariable)
		if previous == "" {
			return fmt.Errorf("no previous environment; switch to one first")
		}
		s, err := env.FindSession("id:" + previous)
		if err != nil {
			return fmt.Errorf("previous environment: %w", err)
		}
		return switchTo(s, repo, output, "previous")
	}
	if ref != "" && !wantJSON(output) {
		if s, err := env.FindSession(ref); err == nil {
			return switchTo(s, repo, output, "reference")
		}
	}
	candidates, err := switchCandidates(all)
	if err != nil {
		return err
	}
	query := strings.ToLower(ref)
	index := buildSwitchIndex(candidates)
	matches := rankSessions(candidates, index.fields, query)
	if len(matches) == 0 {
		return fmt.Errorf("no matching environments")
	}
	if wantJSON(output) {
		return ndjson.Write(os.Stdout, matches)
	}
	if len(matches) == 1 {
		return switchTo(matches[0], repo, output, "match")
	}
	return switchPicker(candidates, index, query, repo, output)
}

// switchCandidates lists environments most recently used first, so the
// picker's top rows are the ones a human is most likely to return to.
func switchCandidates(includeArchived bool) ([]env.Session, error) {
	sessions, err := env.ListSessions("")
	if err != nil {
		return nil, err
	}
	if includeArchived {
		archived, err := env.ListArchived()
		if err != nil {
			return nil, err
		}
		sessions = append(sessions, archived...)
	}
	env.AssignSessionNumbers(sessions)
	sort.SliceStable(sessions, func(i, j int) bool {
		if sessions[i].LastEnteredAt != sessions[j].LastEnteredAt {
			return sessions[i].LastEnteredAt > sessions[j].LastEnteredAt
		}
		return sessions[i].CreatedAt > sessions[j].CreatedAt
	})
	return sessions, nil
}

func switchPicker(candidates []env.Session, index switchIndex, query, repo, output string) error {
	if _, err := exec.LookPath("fzf"); err != nil {
		return fmt.Errorf("%d environments match; install fzf to choose interactively, narrow the reference, or use -o json", len(candidates))
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	previewDir, err := os.MkdirTemp("", "xwing-switch-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(previewDir) }()
	currentID := ""
	if current, err := env.SessionForPath("."); err == nil {
		currentID = current.ID
	}
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	entries := make([]switchEntry, 0, len(candidates))
	byID := map[string]env.Session{}
	lifecycles := sessionLifecycles(candidates, time.Now())
	for _, s := range candidates {
		entries = append(entries, switchEntry{ID: s.ID, Row: switchRow(s, lifecycles[s.ID], s.ID == currentID, cfg.Finder.TimeFormat), Fields: index.fields[s.ID]})
		byID[s.ID] = s
		if err := os.WriteFile(filepath.Join(previewDir, s.ID), []byte(finderPreview(s, cfg)+lifecyclePreview(lifecycles[s.ID])+derivedPreview(index.derived[s.ID])), 0o600); err != nil {
			return err
		}
	}
	indexJSON, err := json.Marshal(entries)
	if err != nil {
		return err
	}
	indexPath := filepath.Join(previewDir, "search-index.json")
	if err := os.WriteFile(indexPath, indexJSON, 0o600); err != nil {
		return err
	}
	previewCommand := fmt.Sprintf("cat %q/{1}", previewDir)
	reload := fmt.Sprintf("change:reload(%s {q})", discoveryCommand([]string{executable, switchFilterCommand, indexPath}))
	picker := exec.Command("fzf", "--delimiter=\\t", "--with-nth=2", "--disabled", "--bind", reload,
		"--header="+switchHeader+"  | enter: open  ctrl-e: edit  ctrl-r: refresh  ctrl-a: archive  ctrl-y: copy path",
		"--query", query,
		"--expect=enter,ctrl-e,ctrl-r,ctrl-a,ctrl-y",
		"--preview", previewCommand, "--preview-window=right:50%:wrap")
	picker.Stdin = strings.NewReader(switchPickerLines(rankSwitchEntries(entries, query)))
	picker.Stderr = os.Stderr
	out, err := picker.Output()
	if err != nil {
		return nil
	}
	selected := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(selected) < 2 {
		return nil
	}
	action := selected[0]
	s := byID[strings.SplitN(selected[1], "\t", 2)[0]]
	switch action {
	case "ctrl-e":
		return cmdEdit([]string{"--session", s.ID})
	case "ctrl-a":
		if s.Status == "archived" {
			return fmt.Errorf("environment #%03d is already archived", s.Number)
		}
		archived, err := env.ArchiveSession(s.ID)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "archived #%03d\n", archived.Number)
		return nil
	case "ctrl-y":
		copyCommand := exec.Command("pbcopy")
		copyCommand.Stdin = strings.NewReader(env.SessionPath(s.ID))
		if err := copyCommand.Run(); err != nil {
			return fmt.Errorf("copy path: %w", err)
		}
		fmt.Fprintf(os.Stderr, "copied %s\n", env.SessionPath(s.ID))
		return nil
	}
	return switchTo(s, repo, output, "picker")
}

// switchTo restores and enters s, then prints the destination. Navigation does
// not refresh repositories or dependencies.
func switchTo(s env.Session, repo, output, via string) error {
	var err error
	if s.Status == "archived" {
		if s, err = env.RestoreSession(s.ID); err != nil {
			return err
		}
		_ = restoreInstalls(os.Stderr, s, false)
	}
	path := env.SessionPath(s.ID)
	if repo != "" {
		if path, err = sessionRepositoryPath(s, repo); err != nil {
			return err
		}
	}
	_, _ = env.MarkEntered(s.ID)
	recordWorkspaceEvent(s, "environment.entered", "", map[string]string{"via": "switch", "selection": via})
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{"number": s.Number, "handle": fmt.Sprintf("#%03d", s.Number), "id": s.ID, "name": s.Name, "path": path})
	}
	fmt.Println(path)
	return nil
}

var switchHeader = fmt.Sprintf("  %-4s  %-10s  %-10s  %-10s  %-24s  %s", "ENV", "USED", "HEALTH", "TICKET", "NAME", "REPOS")

// switchRow renders one picker line in the column order switchHeader names.
func switchRow(s env.Session, lifecycle env.Lifecycle, current bool, timeFormat string) string {
	mark := " "
	if current {
		mark = "*"
	}
	health := lifecycleHealth(sessionHealth(s), lifecycle)
	if health == "healthy" {
		health = "ok"
	}
	ticket := s.Ticket
	if ticket == "" && len(s.Tickets) > 0 {
		ticket = s.Tickets[0].Value
	}
	name := s.Name
	if name == s.ID {
		name = linkTitle(s)
	}
	var repos []string
	for _, repo := range s.Repositories {
		if repo.Branch == "" || strings.HasPrefix(repo.Branch, "xwing/") {
			repos = append(repos, repo.Name)
			continue
		}
		repos = append(repos, repo.Name+":"+repo.Branch)
	}
	return fmt.Sprintf("%s #%03d  %-10s  %-10s  %-10s  %-24s  %s",
		mark, s.Number, clip(finderTime(s.LastEnteredAt, timeFormat), 10), clip(health, 10),
		clip(ticket, 10), clip(name, 24), strings.Join(repos, " "))
}

// linkTitle describes an unnamed environment by its first titled ticket or
// pull request.
func linkTitle(s env.Session) string {
	for _, link := range append(append([]env.Annotation{}, s.Tickets...), s.PullRequests...) {
		if link.Title != "" {
			return link.Title
		}
	}
	return ""
}

func clip(value string, width int) string {
	runes := []rune(value)
	if len(runes) <= width {
		return value
	}
	if width <= 1 {
		return string(runes[:width])
	}
	return string(runes[:width-1]) + "…"
}
