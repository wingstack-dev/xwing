// Package env creates and manages Xwing development sessions. A session may
// contain zero or more repository worktrees, each with isolated state.
package env

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Result struct {
	Path string `json:"path"`
	// Repo is the basename of the repository's primary checkout.
	Repo   string `json:"repo"`
	Branch string `json:"branch"`
	// Created is false when an existing worktree for the same repo+branch was
	// returned unchanged.
	Created bool `json:"created"`
	// Wired names the dev artifacts linked into a freshly created worktree. Empty on
	// a reused worktree.
	Wired []string `json:"wired,omitempty"`
	// State is the environment's isolated state directory, guaranteed to exist after
	// Create.
	State         string `json:"state,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	SessionName   string `json:"session_name,omitempty"`
	Ticket        string `json:"ticket,omitempty"`
	Freshness     string `json:"freshness,omitempty"`
	Stale         bool   `json:"stale"`
	BaseRevision  string `json:"base_revision,omitempty"`
	RefreshResult string `json:"refresh_result,omitempty"`
	RefreshReason string `json:"refresh_reason,omitempty"`
	// Dependencies reports whether each configured package root's worktree-local
	// install matches the current lockfile and tool identity.
	Dependencies       []DependencyState `json:"dependencies,omitempty"`
	DependencyWarnings []string          `json:"dependency_warnings,omitempty"`
}

type Entry struct {
	Path        string `json:"path"`
	Repo        string `json:"repo"`
	Branch      string `json:"branch"`
	Head        string `json:"head,omitempty"`
	State       string `json:"state,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
	SessionName string `json:"session_name,omitempty"`
	// Number is the session directory under ~/.xwing/envs; remove and prune
	// accept it on its own. Zero for an older environment retained in place.
	Number int    `json:"number,omitempty"`
	Ticket string `json:"ticket,omitempty"`
	Stale  bool   `json:"stale"`
	// BranchFate is what removal did with the worktree's branch: BranchDeleted,
	// BranchUnmerged, BranchKept, BranchIsDefault, BranchDeleteFailed, or empty
	// when the worktree had no branch to release.
	BranchFate string `json:"branch_fate,omitempty"`
}

// Inventory is the read-only environment projection used by discovery. It takes
// no state lock and migrates nothing.
type Inventory struct {
	SessionCount int
	Entries      []Entry
}

// copyArtifacts excludes derived dependency trees: an out-of-root node_modules
// symlink is rejected by Turbopack.
var copyArtifacts = []string{".env", ".env.local", ".env.development", ".env.development.local", ".env.test"}

// Home is xwing's state base: $XWING_HOME when set, else ~/.xwing. It is the only
// on-disk footprint; xwing keeps no config file.
func Home() string {
	if h := os.Getenv("XWING_HOME"); h != "" {
		return h
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".xwing"
	}
	return filepath.Join(home, ".xwing")
}

func WorktreesRoot() string {
	return filepath.Join(Home(), "worktrees")
}

func SlotPath(repo, branch string) string {
	return filepath.Join(WorktreesRoot(), repo, branch)
}

// SourceDir is the local xwing checkout this binary was installed from, read from
// $XWING_SOURCE_DIR. Unset falls back to DefaultSourceDir so the staleness nudge
// works before `init` adds the export; that fallback is silent when the path is
// not a checkout behind HEAD.
func SourceDir() string {
	if d := os.Getenv("XWING_SOURCE_DIR"); d != "" {
		return d
	}
	return DefaultSourceDir()
}

// DefaultSourceDir is <home>/code/xwing, resolved from HOME at runtime. init's
// exported default names the same location, so the export and this fallback point
// at one checkout.
func DefaultSourceDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join("code", "xwing")
	}
	return filepath.Join(home, "code", "xwing")
}

// StateRoot is the legacy per-environment state root retained for migration.
func StateRoot() string {
	return filepath.Join(Home(), "state")
}

func StatePath(repo, branch string) string {
	return filepath.Join(StateRoot(), repo, branch)
}

// StateForWorktree returns the state directory belonging to a worktree path, for
// both session-owned and legacy layouts.
func StateForWorktree(worktree string) (string, error) {
	abs, err := filepath.Abs(worktree)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(WorktreesRoot(), abs)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		if repo, branch, ok := splitSlot(rel); ok {
			return StatePath(repo, branch), nil
		}
	}

	sessions, err := loadSessions()
	if err != nil {
		return "", fmt.Errorf("resolve session state for %s: %w", abs, err)
	}
	for _, session := range sessions {
		for _, repo := range session.Repositories {
			if samePath(repo.Path, abs) {
				return repo.State, nil
			}
		}
	}
	return "", fmt.Errorf("%s is not an xwing environment", abs)
}

// ResolveRepo turns a --repo argument into an absolute primary-checkout path and
// the repo's name. The argument is a path or a bare name resolved against ~/code;
// the result is always the enclosing working tree's root.
func ResolveRepo(arg string) (repoPath, repoName string, err error) {
	if strings.TrimSpace(arg) == "" {
		return "", "", fmt.Errorf("repo is required (a path or a name under ~/code)")
	}
	candidate, err := repoCandidate(arg)
	if err != nil {
		return "", "", err
	}
	if fi, statErr := os.Stat(candidate); statErr != nil || !fi.IsDir() {
		return "", "", fmt.Errorf("repo %q not found at %s", arg, candidate)
	}
	top, err := topLevel(candidate)
	if err != nil {
		return "", "", fmt.Errorf("%s is not inside a git repository", candidate)
	}
	primary, err := mainCheckout(top)
	if err == nil {
		top = primary
	}
	return top, filepath.Base(top), nil
}

// RepoCandidatePath resolves a repo argument to the absolute directory it names
// without requiring it to exist. Callers persisting an argument for a later retry
// freeze its meaning here, because a bare or relative name re-resolved elsewhere
// could name a different repository.
func RepoCandidatePath(arg string) (string, error) {
	if strings.TrimSpace(arg) == "" {
		return "", fmt.Errorf("repo is required (a path or a name under ~/code)")
	}
	return repoCandidate(arg)
}

// repoCandidate expands arg to the directory to probe: a path when it looks
// like one or exists, otherwise ~/code/<name>.
func repoCandidate(arg string) (string, error) {
	if strings.HasPrefix(arg, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Abs(filepath.Join(home, strings.TrimPrefix(arg, "~")))
	}
	looksLikePath := filepath.IsAbs(arg) || strings.ContainsRune(arg, filepath.Separator) || strings.HasPrefix(arg, ".")
	if !looksLikePath {
		if _, err := os.Stat(arg); err == nil {
			looksLikePath = true
		}
	}
	if looksLikePath {
		return filepath.Abs(arg)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "code", arg), nil
}

// Create makes (or finds) the environment for repo+branch. base is the ref a new
// branch forks from, defaulting to the repo's default branch. An existing worktree
// for the same repo+branch is returned with Created=false and no re-wiring.
func Create(repoArg, branch, base string) (Result, error) {
	if strings.TrimSpace(branch) == "" {
		return Result{}, fmt.Errorf("branch is required")
	}
	source, _, err := ResolveRepo(repoArg)
	if err != nil {
		return Result{}, err
	}
	if err := ValidateTaskBranch(source, branch); err != nil {
		return Result{}, err
	}
	s, _, err := CreateSession(branch, "", "", "")
	if err != nil {
		return Result{}, err
	}
	_, result, err := AddRepository(s.ID, source, branch, base)
	return result, err
}

// wireEnv skips missing sources and leaves an artifact already present in the
// worktree untouched. Derived dependencies are never symlinked out of the worktree.
func wireEnv(srcRepo, dest string) ([]string, error) {
	var wired []string
	for _, name := range copyArtifacts {
		src := filepath.Join(srcRepo, name)
		fi, err := os.Stat(src)
		if err != nil || fi.IsDir() {
			continue
		}
		target := filepath.Join(dest, name)
		if _, err := os.Lstat(target); err == nil {
			continue
		}
		if err := copyFile(src, target, fi.Mode()); err != nil {
			return wired, fmt.Errorf("copy %s: %w", name, err)
		}
		wired = append(wired, name)
	}
	sort.Strings(wired)
	return wired, nil
}

func copyFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// List reports every xwing-managed environment under WorktreesRoot. It walks the
// filesystem rather than any repo's git metadata, so an environment still lists
// after its primary checkout has moved.
func List() ([]Entry, error) {
	sessions, err := ListSessions("")
	if err != nil {
		return nil, err
	}
	return entriesFromSessions(sessions), nil
}

// InspectInventory reports the environments on disk without migrating legacy
// worktrees, so observation cannot create manifests or contend with a writer.
func InspectInventory() (Inventory, error) {
	sessions, err := loadSessions()
	if err != nil {
		return Inventory{}, err
	}
	entries := entriesFromSessions(sessions)
	legacy, err := scanLegacyEntries()
	if err != nil {
		return Inventory{}, err
	}

	paths := make(map[string]bool, len(entries))
	sessionNames := make(map[string]bool, len(sessions))
	for _, entry := range entries {
		paths[canonicalPath(entry.Path)] = true
	}
	for _, session := range sessions {
		sessionNames[session.Name] = true
	}
	legacySessions := map[string]bool{}
	for _, entry := range legacy {
		if paths[canonicalPath(entry.Path)] {
			continue
		}
		paths[canonicalPath(entry.Path)] = true
		entries = append(entries, entry)
		if !sessionNames[entry.Branch] {
			legacySessions[entry.Branch] = true
		}
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return Inventory{SessionCount: len(sessions) + len(legacySessions), Entries: entries}, nil
}

func entriesFromSessions(sessions []Session) []Entry {
	var entries []Entry
	for _, s := range sessions {
		for _, repo := range s.Repositories {
			entries = append(entries, Entry{
				Path: repo.Path, Repo: repo.Name, Branch: repo.Branch,
				State: repo.State, SessionID: s.ID, SessionName: s.Name, Number: s.Number, Ticket: s.Ticket, Stale: repo.Stale,
			})
		}
	}
	runBounded(len(entries), func(i int) {
		entries[i].Head = shortHead(entries[i].Path)
	})
	sort.Slice(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries
}

// splitSlot decomposes a "<repo>/<branch...>" slot-relative path into its repo
// and branch, where branch may itself contain slashes (feature/foo).
func splitSlot(rel string) (repo, branch string, ok bool) {
	rel = filepath.ToSlash(rel)
	repo, branch, ok = strings.Cut(rel, "/")
	if !ok || repo == "" || branch == "" {
		return "", "", false
	}
	return repo, branch, true
}

func pathInArchivedSession(path string) bool {
	for _, root := range []string{SessionsRoot(), filepath.Join(Home(), "sessions")} {
		if pathInside(path, root) {
			rel, err := filepath.Rel(canonicalPath(root), canonicalPath(path))
			if err != nil || rel == "." {
				continue
			}
			dir := filepath.Join(root, strings.Split(rel, string(filepath.Separator))[0])
			if s, err := loadSessionAt(dir); err == nil && s.Status == "archived" {
				return true
			}
		}
	}
	return false
}

// Remove deletes the environment named by target: a worktree path or a
// "<repo>/<branch>" id under WorktreesRoot. It refuses a worktree with uncommitted
// changes unless force is set. The state directory is left in place so deleting a
// checkout never destroys databases or caches. A branch the repository's merge
// target already contains is deleted too, unless keepBranch is set.
func Remove(target string, force, keepBranch bool) (Entry, error) {
	path, err := resolveTarget(target)
	if err != nil {
		return Entry{}, err
	}
	if pathInArchivedSession(path) {
		return Entry{}, fmt.Errorf("restore the archived environment before removing worktree %s", path)
	}
	if fi, statErr := os.Stat(path); statErr != nil || !fi.IsDir() {
		return Entry{}, fmt.Errorf("no environment at %s", path)
	}
	record, session, err := worktreeOwner(path)
	if err != nil {
		return Entry{}, err
	}
	if session.ID != "" {
		// safety: hold registration takes this lock, so it spans the hold check
		// through manifest cleanup.
		release, err := acquireSessionLock(session.ID)
		if err != nil {
			return Entry{}, err
		}
		defer release()
		if session, err = loadSession(session.ID); err != nil {
			return Entry{}, err
		}
		if session.Status == "archived" {
			return Entry{}, fmt.Errorf("restore the archived environment before removing worktree %s", path)
		}
		record = recordedIn(session, path)
		if err := GuardHolds(session.ID); err != nil {
			return Entry{}, err
		}
	}
	releaseCandidates, err := guardCandidateLifecycle(session)
	if err != nil {
		return Entry{}, err
	}
	defer releaseCandidates()

	for _, reference := range session.References {
		if samePath(reference.Path, path) {
			if err := guardReferenceRemoval(Session{ID: session.ID, Status: session.Status, References: []RepositoryState{record}}); err != nil {
				return Entry{}, err
			}
		}
	}
	if record.Path == "" && session.ID != "" && currentBranch(path) == "" {
		source, sourceErr := mainCheckout(path)
		if sourceErr != nil {
			return Entry{}, sourceErr
		}
		if err := guardDetachedStray(strayWorktree{Path: path, Source: source}); err != nil {
			return Entry{}, err
		}
	}
	entry := Entry{Path: path, Branch: currentBranch(path), Head: shortHead(path)}
	if rel, relErr := filepath.Rel(WorktreesRoot(), path); relErr == nil && !strings.HasPrefix(rel, "..") {
		if repo, branch, ok := splitSlot(rel); ok {
			entry.Repo = repo
			if entry.Branch == "" {
				entry.Branch = branch
			}
		}
	}

	if orphanedCheckout(path) {
		if !force {
			return Entry{}, orphanError(path, record.Source)
		}
		if record.Path != "" {
			entry = Entry{
				Path: path, Repo: record.Name, Branch: record.Branch, State: record.State,
				SessionID: session.ID, SessionName: session.Name, Ticket: session.Ticket,
			}
		}
		if err := os.RemoveAll(path); err != nil {
			return Entry{}, fmt.Errorf("delete orphaned checkout %s: %w", path, err)
		}
		if err := forgetRepository(path, session.ID); err != nil {
			return entry, fmt.Errorf("orphaned checkout %s was deleted but session manifest cleanup failed; the environment is partially removed: %w", path, err)
		}
		return entry, nil
	}

	if !force {
		clean, err := worktreeClean(path)
		if err != nil {
			return Entry{}, err
		}
		if !clean {
			return Entry{}, fmt.Errorf("%s has uncommitted changes; commit them or pass --force to discard", path)
		}
	}

	from, err := mainCheckout(path)
	if err != nil {
		return Entry{}, err
	}
	if err := removeWorktree(from, path, force); err != nil {
		return Entry{}, err
	}
	_, _ = git(from, "worktree", "prune")
	entry.BranchFate = releaseBranch(from, entry.Branch, keepBranch)
	if err := forgetRepository(path, session.ID); err != nil {
		return entry, fmt.Errorf("worktree %s was removed but session manifest cleanup failed; the environment is partially removed: %w", path, err)
	}
	return entry, nil
}

// Prune forgets a worktree whose checkout is already gone: it drops the repository
// from whatever session manifest still lists it and prunes the source repository's
// registration. Remove cannot do this -- it refuses the moment the directory is
// absent, before touching the manifest, leaving the session describing a
// repository nothing can enter. A path no session records is success with
// pruned=false; a directory still present is refused, because forgetting a live
// worktree would strand it.
func Prune(target string) (Entry, bool, error) {
	path, err := resolveTarget(target)
	if err != nil {
		return Entry{}, false, err
	}
	if fi, statErr := os.Stat(path); statErr == nil && fi.IsDir() {
		return Entry{}, false, fmt.Errorf("%s still exists; prune only reclaims the record of a checkout that is already gone. Remove it with: xwing env remove %s", path, path)
	}
	releaseCandidates, err := guardCandidateWorktree(path)
	if err != nil {
		return Entry{}, false, err
	}
	defer releaseCandidates()
	entry := Entry{Path: path}
	repo, session := recordedRepository(path)
	recorded := repo.Path != ""
	source := repo.Source
	if recorded {
		entry = Entry{
			Path: repo.Path, Repo: repo.Name, Branch: repo.Branch, State: repo.State,
			SessionID: session.ID, SessionName: session.Name, Ticket: session.Ticket,
		}
	}
	// safety: best-effort: the manifest is what this verb exists to fix, and a stale git
	// registration alone still lets the branch be reused.
	if source != "" {
		_, _ = git(source, "worktree", "prune")
	}
	if err := forgetRepository(path, ""); err != nil {
		return entry, false, fmt.Errorf("prune %s: %w", path, err)
	}
	return entry, recorded, nil
}

// resolveTarget uses an existing or path-shaped argument directly. A bare
// environment number (the <number> in ~/.xwing/envs/<number>, the "number"
// field of `env list -o json`) names that session's only worktree; anything
// else is a "<repo>/<branch>" id under WorktreesRoot.
func resolveTarget(target string) (string, error) {
	if strings.TrimSpace(target) == "" {
		return "", fmt.Errorf("a worktree path, environment number, or <repo>/<branch> id is required")
	}
	if fi, err := os.Stat(target); err == nil && fi.IsDir() {
		return filepath.Abs(target)
	}
	if filepath.IsAbs(target) || strings.HasPrefix(target, ".") {
		return filepath.Abs(target)
	}
	if number, ok := environmentNumber(target); ok {
		return resolveNumberedTarget(number)
	}
	if entries, err := List(); err == nil {
		var matches []string
		for _, entry := range entries {
			if filepath.ToSlash(filepath.Join(entry.Repo, entry.Branch)) == filepath.ToSlash(target) {
				matches = append(matches, entry.Path)
			}
		}
		switch len(matches) {
		case 1:
			return matches[0], nil
		case 0:
		default:
			return "", fmt.Errorf("environment id %q is ambiguous; pass an exact worktree path (%s)", target, strings.Join(matches, ", "))
		}
	}
	return filepath.Join(WorktreesRoot(), filepath.FromSlash(target)), nil
}

// environmentNumber reports whether target is a bare session number, with or
// without the "#" prefix FindSession also accepts.
func environmentNumber(target string) (int, bool) {
	digits := strings.TrimPrefix(strings.TrimSpace(target), "#")
	if digits == "" {
		return 0, false
	}
	number, err := strconv.Atoi(digits)
	if err != nil || number <= 0 {
		return 0, false
	}
	return number, true
}

// resolveNumberedTarget maps a session number to its single worktree path. A
// session holding several repositories is refused rather than guessed at: the
// caller either names the worktree or removes the whole session with --session.
func resolveNumberedTarget(number int) (string, error) {
	session, err := FindSession(strconv.Itoa(number))
	if err != nil {
		return "", fmt.Errorf("environment %d: %w", number, err)
	}
	switch len(session.Repositories) {
	case 1:
		return session.Repositories[0].Path, nil
	case 0:
		return "", fmt.Errorf("environment %d holds no worktree; reclaim the session with: xwing env remove --session %d", number, number)
	default:
		paths := make([]string, 0, len(session.Repositories))
		for _, repo := range session.Repositories {
			paths = append(paths, repo.Path)
		}
		return "", fmt.Errorf("environment %d holds %d worktrees; pass one path (%s) or remove them all with: xwing env remove --session %d", number, len(paths), strings.Join(paths, ", "), number)
	}
}

// recordedRepository finds the manifest record for a worktree path, with the
// session that holds it. Both are zero when no session records the path.
func recordedRepository(path string) (RepositoryState, Session) {
	sessions, err := loadSessions()
	if err != nil {
		return RepositoryState{}, Session{}
	}
	for _, session := range sessions {
		if repo := recordedIn(session, path); repo.Path != "" {
			return repo, session
		}
	}
	return RepositoryState{}, Session{}
}

// worktreeOwner finds the environment that records path or whose root contains
// it, so an unrecorded worktree inside an environment shares its guards.
func worktreeOwner(path string) (RepositoryState, Session, error) {
	sessions, err := loadSessions()
	if err != nil {
		return RepositoryState{}, Session{}, fmt.Errorf("cannot determine environment ownership for %s: %w", path, err)
	}
	for _, session := range sessions {
		if repo := recordedIn(session, path); repo.Path != "" {
			return repo, session, nil
		}
	}
	for _, session := range sessions {
		if pathInside(path, SessionPath(session.ID)) {
			return RepositoryState{}, session, nil
		}
	}
	return RepositoryState{}, Session{}, nil
}

func recordedIn(s Session, path string) RepositoryState {
	for _, repo := range sessionWorktrees(s) {
		if samePath(repo.Path, path) {
			return repo
		}
	}
	return RepositoryState{}
}
