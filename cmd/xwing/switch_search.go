package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// switchFilterCommand is the hidden command fzf reloads on every keystroke,
// because fzf applies --nth to the --with-nth projection and so cannot search
// metadata the picker row does not display.
const switchFilterCommand = "__switch-filter"

// maxIndexedCommits bounds the subjects indexed per repository so a
// long-lived branch cannot dominate the picker's startup.
const maxIndexedCommits = "50"

// searchFields lists every piece of environment metadata a query can match.
func searchFields(s env.Session) []string {
	fields := []string{s.ID, s.Name, s.Profile, s.Ticket, s.Status}
	if s.Number > 0 {
		fields = append(fields, fmt.Sprintf("#%03d", s.Number))
	}
	if s.Agent {
		fields = append(fields, "agent")
	}
	for _, a := range append(append(append([]env.Annotation{}, s.Tickets...), s.PullRequests...), s.Notes...) {
		fields = append(fields, a.Value, a.Title)
	}
	for _, r := range append(append([]env.RepositoryState{}, s.Repositories...), s.References...) {
		fields = append(fields, r.Name, r.Source, r.Branch, r.Base)
	}
	for _, p := range s.PendingRepositories {
		fields = append(fields, p.Name, p.Source, p.Branch, p.Base)
	}
	var result []string
	for _, field := range fields {
		if field = strings.ToLower(strings.TrimSpace(field)); field != "" {
			result = append(result, field)
		}
	}
	return result
}

func searchable(s env.Session) string {
	return strings.Join(searchFields(s), " ")
}

// searchScore reports how well query matches fields. Every whitespace-separated
// term must match one field; exact values outrank word prefixes, substrings,
// and in-order fuzzy matches. Zero means no match.
func searchScore(fields []string, query string) int {
	total := 0
	for _, term := range strings.Fields(strings.ToLower(query)) {
		best := 0
		for _, field := range fields {
			best = max(best, termScore(field, term))
		}
		if best == 0 {
			return 0
		}
		total += best
	}
	return max(total, 1)
}

func termScore(field, term string) int {
	switch {
	case field == term:
		return 100
	case wordPrefix(field, term):
		return 60
	case strings.Contains(field, term):
		return 40
	case subsequence(field, term):
		return 10
	}
	return 0
}

func wordPrefix(field, term string) bool {
	for i := 0; i < len(field); i++ {
		if (i == 0 || !isWordByte(field[i-1])) && strings.HasPrefix(field[i:], term) {
			return true
		}
	}
	return false
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b >= 0x80
}

func subsequence(field, term string) bool {
	runes := []rune(term)
	position := 0
	for _, r := range field {
		if position < len(runes) && r == runes[position] {
			position++
		}
	}
	return position == len(runes)
}

// switchEntry is one picker candidate as the filter command reads it.
type switchEntry struct {
	ID     string   `json:"id"`
	Row    string   `json:"row"`
	Fields []string `json:"fields"`
}

// rankSwitchEntries keeps entries matching query, best match first. Ties keep
// the input order, which is most recently used first.
func rankSwitchEntries(entries []switchEntry, query string) []switchEntry {
	type ranked struct {
		entry switchEntry
		score int
	}
	var matches []ranked
	for _, entry := range entries {
		if score := searchScore(entry.Fields, query); score > 0 {
			matches = append(matches, ranked{entry, score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	result := make([]switchEntry, len(matches))
	for i, match := range matches {
		result[i] = match.entry
	}
	return result
}

// switchIndex holds what switch searches: manifest fields plus metadata that
// lives elsewhere, which the preview shows separately.
type switchIndex struct {
	fields  map[string][]string
	derived map[string]derivedMetadata
}

// derivedMetadata is searchable context read from Git and the activity log
// rather than the environment manifest.
type derivedMetadata struct {
	Agents  []env.AgentSession
	Commits []repositoryCommits
}

type repositoryCommits struct {
	Repository string
	Subjects   []string
}

func buildSwitchIndex(sessions []env.Session) switchIndex {
	index := switchIndex{fields: make(map[string][]string, len(sessions)), derived: make(map[string]derivedMetadata, len(sessions))}
	commits := branchCommitSubjects(sessions)
	for _, s := range sessions {
		fields := searchFields(s)
		derived := derivedMetadata{Commits: commits[s.ID]}
		for _, repo := range derived.Commits {
			for _, subject := range repo.Subjects {
				fields = append(fields, strings.ToLower(subject))
			}
		}
		derived.Agents, _ = env.AgentSessions(s.ID)
		for _, agent := range derived.Agents {
			fields = append(fields, strings.ToLower(agent.Harness), strings.ToLower(agent.Session))
		}
		index.fields[s.ID] = fields
		index.derived[s.ID] = derived
	}
	return index
}

// branchCommitSubjects reads recent commit subjects past each repository's
// base concurrently, because a picker over hundreds of worktrees would
// otherwise wait on each git process in turn.
func branchCommitSubjects(sessions []env.Session) map[string][]repositoryCommits {
	type job struct {
		id   string
		repo env.RepositoryState
	}
	var jobs []job
	for _, s := range sessions {
		for _, repo := range s.Repositories {
			if base := firstNonEmpty(repo.BaseRevision, repo.Base); base != "" && repo.Path != "" {
				jobs = append(jobs, job{s.ID, repo})
			}
		}
	}
	results := make([][]string, len(jobs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.NumCPU())
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			base := firstNonEmpty(j.repo.BaseRevision, j.repo.Base)
			out, err := gitenv.Command(j.repo.Path, "log", "--format=%s", "-n", maxIndexedCommits, base+"..HEAD").Output()
			if err == nil {
				results[i] = strings.Split(strings.TrimSpace(string(out)), "\n")
			}
		}()
	}
	wg.Wait()
	commits := map[string][]repositoryCommits{}
	for i, j := range jobs {
		var subjects []string
		for _, subject := range results[i] {
			if subject = strings.TrimSpace(subject); subject != "" {
				subjects = append(subjects, subject)
			}
		}
		if len(subjects) > 0 {
			commits[j.id] = append(commits[j.id], repositoryCommits{j.repo.Name, subjects})
		}
	}
	return commits
}

// derivedPreview renders derived metadata under a divider so the preview
// separates it from the manifest.
func derivedPreview(d derivedMetadata) string {
	if len(d.Agents) == 0 && len(d.Commits) == 0 {
		return ""
	}
	var body strings.Builder
	body.WriteString("\n── Searchable, not in the manifest ──\n")
	if len(d.Agents) > 0 {
		body.WriteString("\nAgent sessions (activity log)\n")
		for _, agent := range d.Agents {
			fmt.Fprintf(&body, "  %s %s\n    last seen: %s\n", agent.Harness, agent.Session, agent.LastSeen)
			if resume := agentResumeCommand(agent); resume != "" {
				fmt.Fprintf(&body, "    resume: %s\n", resume)
			}
		}
	}
	for _, repo := range d.Commits {
		fmt.Fprintf(&body, "\nCommits in %s (Git, newest first)\n", repo.Repository)
		for _, subject := range repo.Subjects {
			fmt.Fprintf(&body, "  %s\n", subject)
		}
	}
	return body.String()
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func rankSessions(sessions []env.Session, fields map[string][]string, query string) []env.Session {
	entries := make([]switchEntry, len(sessions))
	byID := map[string]env.Session{}
	for i, s := range sessions {
		entries[i] = switchEntry{ID: s.ID, Fields: fields[s.ID]}
		byID[s.ID] = s
	}
	var result []env.Session
	for _, entry := range rankSwitchEntries(entries, query) {
		result = append(result, byID[entry.ID])
	}
	return result
}

func switchPickerLines(entries []switchEntry) string {
	var lines strings.Builder
	for _, entry := range entries {
		fmt.Fprintf(&lines, "%s\t%s\n", entry.ID, entry.Row)
	}
	return lines.String()
}

// cmdSwitchFilter prints the picker rows in an index file that match a query.
func cmdSwitchFilter(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: xwing %s <index> <query>", switchFilterCommand)
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var entries []switchEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return fmt.Errorf("switch index: %w", err)
	}
	_, err = fmt.Fprint(os.Stdout, switchPickerLines(rankSwitchEntries(entries, args[1])))
	return err
}
