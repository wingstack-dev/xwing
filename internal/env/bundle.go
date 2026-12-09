package env

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// BundleState records structured provenance for an integration bundle
// environment whose repository branch stacks commits cherry-picked from
// independent member environments.
type BundleState struct {
	Repo         string         `json:"repo" yaml:"repo"`
	Source       string         `json:"source" yaml:"source"`
	Branch       string         `json:"branch" yaml:"branch"`
	Base         string         `json:"base" yaml:"base"`
	BaseRevision string         `json:"base_revision" yaml:"base_revision"`
	HeadRevision string         `json:"head_revision,omitempty" yaml:"head_revision,omitempty"`
	Members      []BundleMember `json:"members" yaml:"members"`
}

// BundleMember records one member environment's commit range stacked onto a
// bundle branch.
type BundleMember struct {
	SessionID         string   `json:"session_id" yaml:"session_id"`
	Number            int      `json:"number,omitempty" yaml:"number,omitempty"`
	Name              string   `json:"name,omitempty" yaml:"name,omitempty"`
	Branch            string   `json:"branch" yaml:"branch"`
	BaseRevision      string   `json:"base_revision" yaml:"base_revision"`
	HeadRevision      string   `json:"head_revision" yaml:"head_revision"`
	Commits           []string `json:"commits" yaml:"commits"`
	CherryPickCommits []string `json:"cherry_pick_commits,omitempty" yaml:"cherry_pick_commits,omitempty"`
	AddedAt           string   `json:"added_at" yaml:"added_at"`
}

// BundleCreateOptions configures CreateBundle.
type BundleCreateOptions struct {
	Name                   string
	Repo                   string
	Branch                 string
	Base                   string
	DefaultBranch          string
	From                   []string
	Dependencies           []DependencySpec
	DependenciesConfigured bool
	InstallDependencies    bool
	CopyManaged            bool
	SessionCopyPolicy      *CopyPolicy
	RepoCopyPolicy         *CopyPolicy
	PostCreateHook         func(session Session, repo RepositoryState) error
}

// BundleResult is the structured output of bundle create, add, and drop.
type BundleResult struct {
	Kind         string         `json:"kind"`
	Action       string         `json:"action"`
	SessionID    string         `json:"session_id"`
	Number       int            `json:"number"`
	Name         string         `json:"name"`
	Path         string         `json:"path"`
	Worktree     string         `json:"worktree"`
	Repo         string         `json:"repo"`
	Source       string         `json:"source"`
	Branch       string         `json:"branch"`
	Base         string         `json:"base"`
	BaseRevision string         `json:"base_revision"`
	HeadRevision string         `json:"head_revision"`
	Members      []BundleMember `json:"members"`
	Added        []BundleMember `json:"added,omitempty"`
	Dropped      *BundleMember  `json:"dropped,omitempty"`
	TotalCommits int            `json:"total_commits"`
}

// BundleMemberStatus reports a bundled member's recorded range and live state.
type BundleMemberStatus struct {
	SessionID         string   `json:"session_id"`
	Number            int      `json:"number,omitempty"`
	Name              string   `json:"name,omitempty"`
	Branch            string   `json:"branch"`
	BaseRevision      string   `json:"base_revision"`
	HeadRevision      string   `json:"head_revision"`
	CurrentHead       string   `json:"current_head,omitempty"`
	CommitCount       int      `json:"commit_count"`
	Commits           []string `json:"commits"`
	CherryPickCommits []string `json:"cherry_pick_commits,omitempty"`
	AddedAt           string   `json:"added_at"`
	Status            string   `json:"status"`
	Stale             bool     `json:"stale"`
	AheadOfBundled    int      `json:"ahead_of_bundled,omitempty"`
	Warning           string   `json:"warning,omitempty"`
}

// BundleStatusReport summarizes a bundle environment, its members, and staleness.
type BundleStatusReport struct {
	Kind         string               `json:"kind"`
	SessionID    string               `json:"session_id"`
	Number       int                  `json:"number"`
	Name         string               `json:"name"`
	Path         string               `json:"path"`
	Worktree     string               `json:"worktree"`
	Repo         string               `json:"repo"`
	Source       string               `json:"source"`
	Branch       string               `json:"branch"`
	Base         string               `json:"base"`
	BaseRevision string               `json:"base_revision"`
	HeadRevision string               `json:"head_revision"`
	RecordedHead string               `json:"recorded_head,omitempty"`
	HeadDiverged bool                 `json:"head_diverged,omitempty"`
	Dirty        bool                 `json:"dirty"`
	TotalCommits int                  `json:"total_commits"`
	StaleMembers int                  `json:"stale_members"`
	Members      []BundleMemberStatus `json:"members"`
}

// BundleConflictError identifies the member environment and commit that failed
// to cherry-pick cleanly after rollback.
type BundleConflictError struct {
	Operation  string
	Member     BundleMember
	Dropped    *BundleMember
	Commit     string
	Subject    string
	Detail     string
	RolledBack bool
}

func (e *BundleConflictError) Error() string {
	memberDesc := formatBundleMemberLabel(e.Member)
	commitDesc := shortSHA(e.Commit)
	if e.Subject != "" {
		commitDesc = fmt.Sprintf("%s (%s)", commitDesc, e.Subject)
	}
	var prefix string
	if e.Operation == "drop" && e.Dropped != nil {
		prefix = fmt.Sprintf("dropping %s caused cherry-pick conflict replaying %s at commit %s", formatBundleMemberLabel(*e.Dropped), memberDesc, commitDesc)
	} else {
		prefix = fmt.Sprintf("cherry-pick conflict from %s at commit %s", memberDesc, commitDesc)
	}
	if e.Detail != "" {
		prefix += ": " + e.Detail
	}
	if e.RolledBack {
		prefix += " (rolled back)"
	}
	return prefix
}

// CreateBundle creates a new integration environment starting from origin's
// default branch (or opts.Base), validates every member environment, cherry-picks
// each member's commits in order with full rollback on conflict, persists
// structured bundle provenance, and records bundle.created events.
func CreateBundle(opts BundleCreateOptions) (BundleResult, error) {
	name := strings.TrimSpace(opts.Name)
	if name == "" {
		return BundleResult{}, fmt.Errorf("bundle name is required (--name)")
	}
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = name
	}
	fromRefs, err := normalizeBundleRefs(opts.From)
	if err != nil {
		return BundleResult{}, err
	}
	if len(fromRefs) == 0 {
		return BundleResult{}, fmt.Errorf("at least one member environment is required (--from)")
	}

	repoPath, repoName, err := ResolveRepo(opts.Repo)
	if err != nil {
		return BundleResult{}, err
	}
	if err := ValidateTaskBranch(repoPath, branch); err != nil {
		return BundleResult{}, err
	}
	if branchExists(repoPath, branch) {
		return BundleResult{}, fmt.Errorf("branch %q already exists in %s; choose a new bundle name or branch", branch, repoName)
	}
	if err := ensureBundleNameAvailable(name); err != nil {
		return BundleResult{}, err
	}

	probe := RepositoryState{Name: repoName, Source: repoPath}
	fetchRepository(&probe)

	baseRef := strings.TrimSpace(opts.Base)
	if baseRef == "" {
		defaultBase := strings.TrimSpace(opts.DefaultBranch)
		if defaultBase == "" {
			defaultBase = defaultBranch(repoPath)
		}
		baseRef = resolveFreshBase(repoPath, defaultBase)
	}
	baseRev, err := git(repoPath, "rev-parse", "--verify", baseRef+"^{commit}")
	if err != nil {
		return BundleResult{}, fmt.Errorf("base %q does not resolve in %s: %w", baseRef, repoName, err)
	}

	now := time.Now().UTC().Format(time.RFC3339)
	members, err := prepareBundleMembers(fromRefs, repoPath, repoName, baseRef, baseRev, false, nil, now)
	if err != nil {
		return BundleResult{}, err
	}

	allocated, err := createExclusiveSession(name, FreshnessFetch, PublishedDeny)
	if err != nil {
		return BundleResult{}, err
	}
	sessionID := allocated.ID

	release, err := acquireSessionLock(sessionID)
	if err != nil {
		if cleanupErr := removeCreatedBundleSession(sessionID); cleanupErr != nil {
			return BundleResult{}, fmt.Errorf("%w (removing rolled-back bundle session also failed: %w)", err, cleanupErr)
		}
		return BundleResult{}, err
	}
	locked := true
	unlock := func() {
		if locked {
			locked = false
			release()
		}
	}
	defer unlock()

	session, err := loadSession(sessionID)
	if err != nil {
		unlock()
		if cleanupErr := removeCreatedBundleSession(sessionID); cleanupErr != nil {
			return BundleResult{}, fmt.Errorf("%w (removing rolled-back bundle session also failed: %w)", err, cleanupErr)
		}
		return BundleResult{}, err
	}

	repoState := RepositoryState{
		Name:         repoName,
		Source:       repoPath,
		Branch:       branch,
		Base:         baseRef,
		RemoteBase:   baseRef,
		BaseRevision: baseRev,
		Stale:        probe.Stale,
		LastFetch:    probe.LastFetch,
	}
	if opts.DependenciesConfigured {
		repoState.Dependencies, err = normalizeDependencySpecs(opts.Dependencies)
		if err != nil {
			unlock()
			if cleanupErr := removeCreatedBundleSession(sessionID); cleanupErr != nil {
				return BundleResult{}, fmt.Errorf("%w (removing rolled-back bundle session also failed: %w)", err, cleanupErr)
			}
			return BundleResult{}, err
		}
	}
	if opts.SessionCopyPolicy != nil {
		session.Copy = *opts.SessionCopyPolicy
		session.CopyManaged = true
	} else if opts.CopyManaged {
		session.CopyManaged = true
	}
	if opts.RepoCopyPolicy != nil {
		repoState.Copy = *opts.RepoCopyPolicy
	}

	slotName := repositorySlotName(session, repoName, repoPath)
	repoState.Path = filepath.Join(SessionPath(sessionID), slotName)
	repoState.State = filepath.Join(SessionPath(sessionID), ".state", slotName)
	if err := os.MkdirAll(filepath.Dir(repoState.Path), 0o755); err != nil {
		unlock()
		if cleanupErr := removeCreatedBundleSession(sessionID); cleanupErr != nil {
			return BundleResult{}, fmt.Errorf("%w (removing rolled-back bundle session also failed: %w)", err, cleanupErr)
		}
		return BundleResult{}, err
	}
	if err := os.MkdirAll(repoState.State, 0o755); err != nil {
		unlock()
		if cleanupErr := removeCreatedBundleSession(sessionID); cleanupErr != nil {
			return BundleResult{}, fmt.Errorf("%w (removing rolled-back bundle session also failed: %w)", err, cleanupErr)
		}
		return BundleResult{}, err
	}

	branchCreated := false
	worktreeCreated := false
	rollback := func(cause error) error {
		if worktreeCreated {
			abortCherryPick(repoState.Path)
			if undoErr := discardBundleWorktree(repoPath, repoState.Path); undoErr != nil {
				cause = fmt.Errorf("%w (rolling back bundle worktree also failed: %w)", cause, undoErr)
			}
		}
		if branchCreated {
			if _, delErr := gitCleanup(repoPath, "branch", "-D", branch); delErr != nil {
				cause = fmt.Errorf("%w (deleting rolled-back branch %q also failed: %w)", cause, branch, delErr)
			}
		}
		unlock()
		if removeErr := removeCreatedBundleSession(sessionID); removeErr != nil {
			cause = fmt.Errorf("%w (removing rolled-back bundle session also failed: %w)", cause, removeErr)
		}
		return cause
	}

	// safety: empty old-value asserts the ref did not exist, so rollback only
	// ever deletes a branch this call atomically created.
	if _, err := git(repoPath, "update-ref", "--create-reflog", "refs/heads/"+branch, baseRev, ""); err != nil {
		return BundleResult{}, rollback(fmt.Errorf("reserve branch %q in %s: %w", branch, repoName, err))
	}
	branchCreated = true

	if _, err := git(repoPath, "worktree", "add", repoState.Path, branch); err != nil {
		worktreeCreated = true
		return BundleResult{}, rollback(err)
	}
	worktreeCreated = true

	for i := range members {
		if conflictErr := cherryPickMemberCommits(repoState.Path, "create", nil, &members[i]); conflictErr != nil {
			var ce *BundleConflictError
			if errors.As(conflictErr, &ce) {
				ce.RolledBack = true
			}
			return BundleResult{}, rollback(conflictErr)
		}
	}

	headRev, err := git(repoState.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return BundleResult{}, rollback(err)
	}
	if !session.CopyManaged {
		if _, err := wireEnv(repoPath, repoState.Path); err != nil {
			return BundleResult{}, rollback(err)
		}
	}
	if opts.PostCreateHook != nil {
		if err := opts.PostCreateHook(session, repoState); err != nil {
			return BundleResult{}, rollback(err)
		}
	}

	repoState = inspectRepository(repoState)
	if probe.Stale {
		repoState.Stale = true
		repoState.RefreshResult = "offline-created"
		repoState.RefreshReason = probe.RefreshReason
	} else {
		repoState.RefreshResult = "created"
	}
	if opts.InstallDependencies {
		_ = refreshDependenciesAndInspect(&repoState)
	} else {
		repoState = inspectDependencies(repoState)
	}

	session.Repositories = append(session.Repositories, repoState)
	sortRepositories(session.Repositories)
	session.Bundle = &BundleState{
		Repo:         repoName,
		Source:       repoPath,
		Branch:       branch,
		Base:         baseRef,
		BaseRevision: baseRev,
		HeadRevision: headRev,
		Members:      members,
	}
	session.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(session); err != nil {
		return BundleResult{}, rollback(err)
	}
	unlock()

	recordBundleCreatedEvents(session)

	return bundleResultFromSession("created", session, repoState.Path, nil, nil), nil
}

// AddBundleMembers validates and appends one or more member environments'
// commits onto an existing bundle environment, rolling back cleanly on conflict.
func AddBundleMembers(bundleRef string, fromRefs []string) (BundleResult, error) {
	refs, err := normalizeBundleRefs(fromRefs)
	if err != nil {
		return BundleResult{}, err
	}
	if len(refs) == 0 {
		return BundleResult{}, fmt.Errorf("at least one member environment is required (--from)")
	}

	session, release, err := lockLoadedSession(bundleRef)
	if err != nil {
		return BundleResult{}, err
	}
	locked := true
	unlock := func() {
		if locked {
			locked = false
			release()
		}
	}
	defer unlock()

	bundle, repoIdx, err := validateMutableBundle(session)
	if err != nil {
		return BundleResult{}, err
	}
	bundleRepo := session.Repositories[repoIdx]
	prevHead, err := git(bundleRepo.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return BundleResult{}, fmt.Errorf("read bundle HEAD: %w", err)
	}
	if bundle.HeadRevision != "" && prevHead != bundle.HeadRevision {
		return BundleResult{}, fmt.Errorf("bundle HEAD %s differs from recorded bundle head %s; move manual commits into a member environment before adding members", shortSHA(prevHead), shortSHA(bundle.HeadRevision))
	}

	exclude := map[string]string{session.ID: "the bundle environment itself"}
	for _, m := range bundle.Members {
		exclude[m.SessionID] = "already a member of this bundle"
	}

	now := time.Now().UTC().Format(time.RFC3339)
	added, err := prepareBundleMembers(refs, bundle.Source, bundle.Repo, bundle.Base, bundle.BaseRevision, true, exclude, now)
	if err != nil {
		return BundleResult{}, err
	}

	for i := range added {
		if conflictErr := cherryPickMemberCommits(bundleRepo.Path, "add", nil, &added[i]); conflictErr != nil {
			abortCherryPick(bundleRepo.Path)
			resetErr := resetWorktreeHard(bundleRepo.Path, prevHead)
			var ce *BundleConflictError
			if errors.As(conflictErr, &ce) {
				ce.RolledBack = resetErr == nil
			}
			if resetErr != nil {
				return BundleResult{}, fmt.Errorf("%w (rollback to %s failed: %w)", conflictErr, shortSHA(prevHead), resetErr)
			}
			return BundleResult{}, conflictErr
		}
	}

	newHead, err := git(bundleRepo.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		if resetErr := resetWorktreeHard(bundleRepo.Path, prevHead); resetErr != nil {
			return BundleResult{}, fmt.Errorf("%w (rollback to %s failed: %w)", err, shortSHA(prevHead), resetErr)
		}
		return BundleResult{}, err
	}

	bundle.Members = append(bundle.Members, added...)
	bundle.HeadRevision = newHead
	session.Repositories[repoIdx] = inspectRepository(bundleRepo)
	session.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(session); err != nil {
		if resetErr := resetWorktreeHard(bundleRepo.Path, prevHead); resetErr != nil {
			return BundleResult{}, fmt.Errorf("%w (rollback to %s failed: %w)", err, shortSHA(prevHead), resetErr)
		}
		return BundleResult{}, err
	}
	unlock()

	recordBundleAddedEvents(session, added)

	return bundleResultFromSession("updated", session, bundleRepo.Path, added, nil), nil
}

// DropBundleMember rebuilds a bundle branch from its base revision without the
// dropped member environment, rolling back cleanly if replaying remaining
// members conflicts.
func DropBundleMember(bundleRef, memberRef string) (BundleResult, error) {
	memberRef = strings.TrimSpace(memberRef)
	if memberRef == "" {
		return BundleResult{}, fmt.Errorf("member environment reference is required (--member)")
	}

	session, release, err := lockLoadedSession(bundleRef)
	if err != nil {
		return BundleResult{}, err
	}
	locked := true
	unlock := func() {
		if locked {
			locked = false
			release()
		}
	}
	defer unlock()

	bundle, repoIdx, err := validateMutableBundle(session)
	if err != nil {
		return BundleResult{}, err
	}
	bundleRepo := session.Repositories[repoIdx]

	dropIdx, err := findBundleMemberIndex(bundle.Members, memberRef)
	if err != nil {
		return BundleResult{}, err
	}

	prevHead, err := git(bundleRepo.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return BundleResult{}, fmt.Errorf("read bundle HEAD: %w", err)
	}
	if bundle.HeadRevision != "" && prevHead != bundle.HeadRevision {
		return BundleResult{}, fmt.Errorf("bundle HEAD %s differs from recorded bundle head %s; move manual commits into a member environment before dropping a member", shortSHA(prevHead), shortSHA(bundle.HeadRevision))
	}
	if _, err := git(bundleRepo.Path, "cat-file", "-e", bundle.BaseRevision+"^{commit}"); err != nil {
		return BundleResult{}, fmt.Errorf("bundle base revision %s is unavailable in %s: %w", bundle.BaseRevision, bundle.Repo, err)
	}

	dropped := bundle.Members[dropIdx]
	remaining := make([]BundleMember, 0, len(bundle.Members)-1)
	for i, m := range bundle.Members {
		if i == dropIdx {
			continue
		}
		for _, commit := range m.Commits {
			if _, err := git(bundleRepo.Path, "cat-file", "-e", commit+"^{commit}"); err != nil {
				return BundleResult{}, fmt.Errorf("commit %s from remaining %s is unavailable in %s: %w", shortSHA(commit), formatBundleMemberLabel(m), bundle.Repo, err)
			}
		}
		clone := m
		clone.Commits = append([]string(nil), m.Commits...)
		clone.CherryPickCommits = nil
		remaining = append(remaining, clone)
	}

	// safety: reset --keep refuses to overwrite untracked or ignored files that
	// collide with tracked paths at the base revision.
	if _, err := git(bundleRepo.Path, "reset", "--keep", bundle.BaseRevision); err != nil {
		return BundleResult{}, fmt.Errorf("reset bundle to base %s: %w", shortSHA(bundle.BaseRevision), err)
	}

	for i := range remaining {
		if conflictErr := cherryPickMemberCommits(bundleRepo.Path, "drop", &dropped, &remaining[i]); conflictErr != nil {
			abortCherryPick(bundleRepo.Path)
			resetErr := resetWorktreeHard(bundleRepo.Path, prevHead)
			var ce *BundleConflictError
			if errors.As(conflictErr, &ce) {
				ce.RolledBack = resetErr == nil
			}
			if resetErr != nil {
				return BundleResult{}, fmt.Errorf("%w (rollback to %s failed: %w)", conflictErr, shortSHA(prevHead), resetErr)
			}
			return BundleResult{}, conflictErr
		}
	}

	newHead, err := git(bundleRepo.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		if resetErr := resetWorktreeHard(bundleRepo.Path, prevHead); resetErr != nil {
			return BundleResult{}, fmt.Errorf("%w (rollback to %s failed: %w)", err, shortSHA(prevHead), resetErr)
		}
		return BundleResult{}, err
	}

	bundle.Members = remaining
	bundle.HeadRevision = newHead
	session.Repositories[repoIdx] = inspectRepository(bundleRepo)
	session.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(session); err != nil {
		if resetErr := resetWorktreeHard(bundleRepo.Path, prevHead); resetErr != nil {
			return BundleResult{}, fmt.Errorf("%w (rollback to %s failed: %w)", err, shortSHA(prevHead), resetErr)
		}
		return BundleResult{}, err
	}
	unlock()

	recordBundleDroppedEvents(session, dropped)

	return bundleResultFromSession("member_dropped", session, bundleRepo.Path, nil, &dropped), nil
}

// StatusBundle inspects a bundle environment without modifying Git or manifests,
// reporting base, members, commit counts, current head, and whether any member
// environment has advanced or diverged since being bundled.
func StatusBundle(bundleRef string) (BundleStatusReport, error) {
	session, err := LookupSession(bundleRef)
	if err != nil {
		return BundleStatusReport{}, err
	}
	if session.Bundle == nil {
		return BundleStatusReport{}, fmt.Errorf("environment #%03d (%s) is not a bundle", session.Number, session.Name)
	}
	bundle := session.Bundle
	report := BundleStatusReport{
		Kind:         "bundle_status",
		SessionID:    session.ID,
		Number:       session.Number,
		Name:         session.Name,
		Path:         SessionPath(session.ID),
		Repo:         bundle.Repo,
		Source:       bundle.Source,
		Branch:       bundle.Branch,
		Base:         bundle.Base,
		BaseRevision: bundle.BaseRevision,
		RecordedHead: bundle.HeadRevision,
		HeadRevision: bundle.HeadRevision,
		Members:      make([]BundleMemberStatus, 0, len(bundle.Members)),
	}

	if repo, ok := findSessionRepoBySource(session, bundle.Source); ok {
		report.Worktree = repo.Path
		if _, statErr := os.Stat(repo.Path); statErr == nil {
			if head, headErr := git(repo.Path, "rev-parse", "--verify", "HEAD^{commit}"); headErr == nil {
				report.HeadRevision = head
				if bundle.HeadRevision != "" && head != bundle.HeadRevision {
					report.HeadDiverged = true
				}
			}
			if clean, cleanErr := worktreeClean(repo.Path); cleanErr == nil {
				report.Dirty = !clean
			}
		}
	}

	for _, member := range bundle.Members {
		ms := inspectBundleMemberStatus(bundle.Source, member)
		report.TotalCommits += ms.CommitCount
		if ms.Stale {
			report.StaleMembers++
		}
		report.Members = append(report.Members, ms)
	}
	return report, nil
}

// RecordBundleLanded records landing provenance on the bundle environment and on
// each still-existing member environment after xwing env land merges the bundled
// repository.
func RecordBundleLanded(bundleSessionID, repoSource, targetBranch, landedCommit string, verified, merged, pushed bool) ([]string, error) {
	session, err := loadSession(bundleSessionID)
	if err != nil {
		return nil, err
	}
	if session.Bundle == nil || !samePath(session.Bundle.Source, repoSource) {
		return nil, nil
	}
	return RecordBundleLandedSnapshot(session, *session.Bundle, targetBranch, landedCommit, verified, merged, pushed)
}

// RecordBundleLandedSnapshot records landing provenance using the exact bundle
// membership snapshot verified under the landing session lease, preventing a
// concurrent add or drop from misattributing landed commits.
func RecordBundleLandedSnapshot(session Session, bundle BundleState, targetBranch, landedCommit string, verified, merged, pushed bool) ([]string, error) {
	memberIDs := bundleMemberSessionIDs(bundle.Members)

	var errs []error
	if _, err := RecordEvent(session.ID, "bundle.landed", bundle.Repo, map[string]string{
		"bundle_session_id":  session.ID,
		"bundle_number":      strconv.Itoa(session.Number),
		"bundle_name":        session.Name,
		"bundle_branch":      bundle.Branch,
		"branch":             targetBranch,
		"candidate_commit":   landedCommit,
		"verified":           strconv.FormatBool(verified),
		"merged":             strconv.FormatBool(merged),
		"pushed":             strconv.FormatBool(pushed),
		"member_session_ids": strings.Join(memberIDs, ","),
		"member_count":       strconv.Itoa(len(bundle.Members)),
	}); err != nil {
		errs = append(errs, err)
	}

	notified := make([]string, 0, len(bundle.Members))
	for _, member := range bundle.Members {
		details := map[string]string{
			"candidate_commit":    landedCommit,
			"branch":              targetBranch,
			"verified":            strconv.FormatBool(verified),
			"merged":              strconv.FormatBool(merged),
			"pushed":              strconv.FormatBool(pushed),
			"landed_via":          "bundle",
			"bundle_session_id":   session.ID,
			"bundle_number":       strconv.Itoa(session.Number),
			"bundle_name":         session.Name,
			"bundle_branch":       bundle.Branch,
			"member_session_id":   member.SessionID,
			"member_branch":       member.Branch,
			"member_head":         member.HeadRevision,
			"commits":             strings.Join(member.Commits, ","),
			"cherry_pick_commits": strings.Join(member.CherryPickCommits, ","),
		}
		recorded, err := recordMemberEventIfExists(member.SessionID, "land", bundle.Repo, details)
		if err != nil {
			errs = append(errs, fmt.Errorf("record land event on member %s: %w", formatBundleMemberLabel(member), err))
			continue
		}
		if recorded {
			notified = append(notified, member.SessionID)
		}
	}
	return notified, errors.Join(errs...)
}

func inspectBundleMemberStatus(bundleSource string, member BundleMember) BundleMemberStatus {
	ms := BundleMemberStatus{
		SessionID:         member.SessionID,
		Number:            member.Number,
		Name:              member.Name,
		Branch:            member.Branch,
		BaseRevision:      member.BaseRevision,
		HeadRevision:      member.HeadRevision,
		CommitCount:       len(member.Commits),
		Commits:           append([]string(nil), member.Commits...),
		CherryPickCommits: append([]string(nil), member.CherryPickCommits...),
		AddedAt:           member.AddedAt,
		Status:            "current",
	}

	active, activeErr := loadSession(member.SessionID)
	if activeErr != nil {
		ms.Status = "missing"
		ms.Warning = "member environment no longer exists"
		return ms
	}
	if active.Status == "archived" {
		ms.Status = "archived"
		ms.Warning = "member environment is archived"
		return ms
	}
	if active.Number != 0 {
		ms.Number = active.Number
	}
	if active.Name != "" {
		ms.Name = active.Name
	}

	repo, ok := findSessionRepoBySource(active, bundleSource)
	if !ok {
		ms.Status = "missing"
		ms.Warning = "member environment no longer holds this repository"
		return ms
	}
	if _, statErr := os.Stat(repo.Path); statErr != nil {
		ms.Status = "missing"
		ms.Warning = "member repository worktree is missing"
		return ms
	}
	currentHead, headErr := git(repo.Path, "rev-parse", "--verify", "HEAD^{commit}")
	if headErr != nil {
		ms.Status = "missing"
		ms.Warning = "cannot read member HEAD: " + firstLine(headErr.Error())
		return ms
	}
	ms.CurrentHead = currentHead
	if currentHead == member.HeadRevision {
		return ms
	}
	ms.Status = "stale"
	ms.Stale = true
	if _, ancErr := git(repo.Path, "merge-base", "--is-ancestor", member.HeadRevision, currentHead); ancErr == nil {
		if countText, countErr := git(repo.Path, "rev-list", "--count", member.HeadRevision+".."+currentHead); countErr == nil {
			if ahead, parseErr := strconv.Atoi(strings.TrimSpace(countText)); parseErr == nil && ahead > 0 {
				ms.AheadOfBundled = ahead
				ms.Warning = fmt.Sprintf("member advanced %d commit(s) since bundling (%s -> %s)", ahead, shortSHA(member.HeadRevision), shortSHA(currentHead))
				return ms
			}
		}
	}
	ms.Warning = fmt.Sprintf("member HEAD diverged since bundling (%s -> %s)", shortSHA(member.HeadRevision), shortSHA(currentHead))
	return ms
}

func prepareBundleMembers(refs []string, repoPath, repoName, baseRef, baseRev string, allowBaseAdvance bool, exclude map[string]string, addedAt string) ([]BundleMember, error) {
	effectiveBase := resolveBundleEffectiveBase(repoPath, baseRef, baseRev, allowBaseAdvance)
	notArgs := []string{"--not", baseRev}
	if effectiveBase != baseRev {
		notArgs = append(notArgs, effectiveBase)
	}

	seen := make(map[string]bool, len(refs))
	members := make([]BundleMember, 0, len(refs))
	for _, ref := range refs {
		memberSession, err := LookupSession(ref)
		if err != nil {
			if archived, archErr := findArchivedSession(ref); archErr == nil {
				return nil, fmt.Errorf("member environment #%03d (%s) is archived; restore it before bundling", archived.Number, archived.Name)
			}
			return nil, fmt.Errorf("member %q: %w", ref, err)
		}
		if memberSession.Status == "archived" {
			return nil, fmt.Errorf("member environment #%03d (%s) is archived; restore it before bundling", memberSession.Number, memberSession.Name)
		}
		if reason, blocked := exclude[memberSession.ID]; blocked {
			return nil, fmt.Errorf("member environment #%03d (%s) cannot be added: %s", memberSession.Number, memberSession.Name, reason)
		}
		if seen[memberSession.ID] {
			return nil, fmt.Errorf("member environment #%03d (%s) listed more than once in --from", memberSession.Number, memberSession.Name)
		}
		seen[memberSession.ID] = true

		memberRepo, ok := findSessionRepoBySource(memberSession, repoPath)
		if !ok {
			return nil, fmt.Errorf("member environment #%03d (%s) does not have repository %s attached", memberSession.Number, memberSession.Name, repoName)
		}
		if _, statErr := os.Stat(memberRepo.Path); statErr != nil {
			return nil, fmt.Errorf("member environment #%03d (%s) worktree %s is missing", memberSession.Number, memberSession.Name, memberRepo.Path)
		}
		if err := ensureWorktreeCleanForBundle(memberRepo.Path, fmt.Sprintf("member environment #%03d (%s)", memberSession.Number, memberSession.Name)); err != nil {
			return nil, err
		}
		branch := currentBranch(memberRepo.Path)
		if branch == "" {
			return nil, fmt.Errorf("member environment #%03d (%s) has a detached HEAD on %s; check out a branch before bundling", memberSession.Number, memberSession.Name, repoName)
		}
		headRev, err := git(memberRepo.Path, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return nil, fmt.Errorf("member environment #%03d (%s) HEAD: %w", memberSession.Number, memberSession.Name, err)
		}
		mergesArgs := append([]string{"rev-list", "--merges", headRev}, notArgs...)
		merges, err := git(memberRepo.Path, mergesArgs...)
		if err != nil {
			return nil, fmt.Errorf("member environment #%03d (%s) merge check: %w", memberSession.Number, memberSession.Name, err)
		}
		if strings.TrimSpace(merges) != "" {
			firstMerge := firstLine(merges)
			return nil, fmt.Errorf("member environment #%03d (%s) contains merge commit %s ahead of %s; rebase it cleanly before bundling", memberSession.Number, memberSession.Name, shortSHA(firstMerge), baseRef)
		}
		revListArgs := append([]string{"rev-list", "--reverse", headRev}, notArgs...)
		commitList, err := git(memberRepo.Path, revListArgs...)
		if err != nil {
			return nil, fmt.Errorf("member environment #%03d (%s) commits ahead of %s: %w", memberSession.Number, memberSession.Name, baseRef, err)
		}
		commits := splitNonEmptyLines(commitList)
		if len(commits) == 0 {
			return nil, fmt.Errorf("member environment #%03d (%s) has no commits ahead of %s on %s", memberSession.Number, memberSession.Name, baseRef, repoName)
		}
		mergeBase, err := git(memberRepo.Path, "merge-base", effectiveBase, headRev)
		if err != nil {
			return nil, fmt.Errorf("member environment #%03d (%s) shares no common history with %s: %w", memberSession.Number, memberSession.Name, baseRef, err)
		}
		members = append(members, BundleMember{
			SessionID:    memberSession.ID,
			Number:       memberSession.Number,
			Name:         memberSession.Name,
			Branch:       branch,
			BaseRevision: mergeBase,
			HeadRevision: headRev,
			Commits:      commits,
			AddedAt:      addedAt,
		})
	}
	return members, nil
}

// resolveBundleEffectiveBase resolves a named branch or remote ref in the
// primary checkout when adding to an existing bundle whose base moved forward.
// Checkout-relative refs such as HEAD or HEAD~1 stay pinned to baseRev so they
// are never re-evaluated in a member worktree.
func resolveBundleEffectiveBase(repoPath, baseRef, baseRev string, allowAdvance bool) string {
	if !allowAdvance {
		return baseRev
	}
	candidates := []string{}
	if strings.HasPrefix(baseRef, "refs/") {
		candidates = append(candidates, baseRef)
	} else {
		candidates = append(candidates, "refs/remotes/"+baseRef, "refs/heads/"+baseRef)
	}
	for _, fullRef := range candidates {
		if _, err := git(repoPath, "show-ref", "--verify", "--quiet", fullRef); err != nil {
			continue
		}
		currentBaseRev, err := git(repoPath, "rev-parse", "--verify", fullRef+"^{commit}")
		if err != nil || currentBaseRev == baseRev {
			return baseRev
		}
		if _, ancErr := git(repoPath, "merge-base", "--is-ancestor", baseRev, currentBaseRev); ancErr == nil {
			return currentBaseRev
		}
		return baseRev
	}
	return baseRev
}

func validateMutableBundle(session Session) (*BundleState, int, error) {
	if session.Status == "archived" {
		return nil, -1, fmt.Errorf("bundle environment #%03d (%s) is archived; restore it first", session.Number, session.Name)
	}
	if session.Bundle == nil {
		return nil, -1, fmt.Errorf("environment #%03d (%s) is not a bundle", session.Number, session.Name)
	}
	bundle := session.Bundle
	repoIdx := -1
	for i := range session.Repositories {
		if samePath(session.Repositories[i].Source, bundle.Source) {
			repoIdx = i
			break
		}
	}
	if repoIdx < 0 {
		return nil, -1, fmt.Errorf("bundle environment #%03d (%s) no longer holds repository %s", session.Number, session.Name, bundle.Repo)
	}
	bundleRepo := session.Repositories[repoIdx]
	if _, err := os.Stat(bundleRepo.Path); err != nil {
		return nil, -1, fmt.Errorf("bundle worktree %s is missing", bundleRepo.Path)
	}
	if err := ensureWorktreeCleanForBundle(bundleRepo.Path, fmt.Sprintf("bundle environment #%03d (%s)", session.Number, session.Name)); err != nil {
		return nil, -1, err
	}
	if gotBranch := currentBranch(bundleRepo.Path); gotBranch != bundle.Branch {
		return nil, -1, fmt.Errorf("bundle worktree is on branch %q, expected %q", gotBranch, bundle.Branch)
	}
	return bundle, repoIdx, nil
}

func cherryPickMemberCommits(worktree, operation string, dropped, member *BundleMember) error {
	picked := make([]string, 0, len(member.Commits))
	for _, commit := range member.Commits {
		if _, err := git(worktree, "cherry-pick", "--allow-empty", "--", commit); err != nil {
			subject, _ := gitCleanup(worktree, "log", "-1", "--format=%s", commit)
			return &BundleConflictError{
				Operation: operation,
				Member:    *member,
				Dropped:   dropped,
				Commit:    commit,
				Subject:   strings.TrimSpace(subject),
				Detail:    firstLine(err.Error()),
			}
		}
		head, err := git(worktree, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil {
			return err
		}
		picked = append(picked, head)
	}
	member.CherryPickCommits = picked
	return nil
}

func ensureWorktreeCleanForBundle(path, label string) error {
	for _, marker := range []string{"MERGE_HEAD", "CHERRY_PICK_HEAD", "REVERT_HEAD", "rebase-merge", "rebase-apply", "sequencer", "BISECT_LOG", "index.lock"} {
		gitPath, err := git(path, "rev-parse", "--path-format=absolute", "--git-path", marker)
		if err != nil {
			return fmt.Errorf("%s: inspect git state: %w", label, err)
		}
		if _, err := os.Lstat(gitPath); err == nil {
			return fmt.Errorf("%s has an unfinished Git operation (%s)", label, marker)
		} else if !os.IsNotExist(err) {
			return fmt.Errorf("%s: inspect git state %s: %w", label, marker, err)
		}
	}
	clean, err := worktreeClean(path)
	if err != nil {
		return fmt.Errorf("%s: check cleanliness: %w", label, err)
	}
	if !clean {
		return fmt.Errorf("%s has uncommitted changes; commit or clean them before bundling", label)
	}
	return nil
}

func abortCherryPick(worktree string) {
	_, _ = gitCleanup(worktree, "cherry-pick", "--abort")
}

func resetWorktreeHard(worktree, rev string) error {
	_, err := gitCleanup(worktree, "reset", "--hard", rev)
	return err
}

func discardBundleWorktree(source, path string) error {
	args := []string{"worktree", "remove", path, "--force"}
	if _, interrupted := interruptedAdd(path); interrupted {
		args = append(args, "--force")
	}
	if _, err := gitCleanup(source, args...); err != nil {
		if _, statErr := os.Stat(path); statErr == nil {
			return fmt.Errorf("unregister worktree %s: %w", path, err)
		}
	}
	_, _ = gitCleanup(source, "worktree", "prune")
	return nil
}

func removeCreatedBundleSession(id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("refusing to remove bundle session with empty id")
	}
	root := filepath.Clean(SessionPath(id))
	envsRoot := filepath.Clean(SessionsRoot())
	legacyRoot := filepath.Clean(filepath.Join(Home(), "sessions"))
	safeChild := (pathInside(root, envsRoot) && !samePath(root, envsRoot)) ||
		(pathInside(root, legacyRoot) && !samePath(root, legacyRoot))
	if !safeChild {
		return fmt.Errorf("refusing to remove unexpected bundle session path %s", root)
	}
	var errs []error
	if err := os.RemoveAll(root); err != nil {
		errs = append(errs, err)
	}
	if err := os.Remove(filepath.Join(sessionIDsRoot(), id)); err != nil && !os.IsNotExist(err) {
		errs = append(errs, err)
	}
	if err := removeSessionEvidence(id); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func ensureBundleNameAvailable(name string) error {
	sessions, err := loadSessions()
	if err != nil {
		return err
	}
	for _, s := range sessions {
		if s.Name == name {
			return fmt.Errorf("environment %q already exists (#%03d); choose a new bundle name", name, s.Number)
		}
	}
	if owner, kind := referenceOwner(sessions, name, ""); owner != nil {
		return fmt.Errorf("bundle name %q already identifies %s %q", name, kind, owner.Name)
	}
	return nil
}

func findBundleMemberIndex(members []BundleMember, ref string) (int, error) {
	ref = strings.TrimSpace(ref)
	if id, ok := strings.CutPrefix(ref, "id:"); ok {
		for i, m := range members {
			if m.SessionID == id {
				return i, nil
			}
		}
		return -1, fmt.Errorf("member %q is not in this bundle", ref)
	}

	matches := map[int]bool{}
	for i, m := range members {
		if m.SessionID == ref || m.Name == ref || m.Branch == ref {
			matches[i] = true
		}
	}
	if len(matches) == 1 {
		for idx := range matches {
			return idx, nil
		}
	}
	if len(matches) > 1 {
		return -1, fmt.Errorf("member reference %q is ambiguous; pass id:<session-id>", ref)
	}

	if number, ok := environmentNumber(ref); ok {
		for i, m := range members {
			if m.Number == number {
				matches[i] = true
			}
		}
		if len(matches) == 1 {
			for idx := range matches {
				return idx, nil
			}
		}
		if len(matches) > 1 {
			return -1, fmt.Errorf("member number %q is ambiguous; pass id:<session-id>", ref)
		}
	}

	for i, m := range members {
		if strings.HasPrefix(m.SessionID, ref) {
			matches[i] = true
		}
	}
	if len(matches) == 1 {
		for idx := range matches {
			return idx, nil
		}
	}
	if len(matches) > 1 {
		return -1, fmt.Errorf("member reference %q is ambiguous; pass id:<session-id>", ref)
	}

	if resolved, err := InspectSession(ref); err == nil {
		for i, m := range members {
			if m.SessionID == resolved.ID {
				return i, nil
			}
		}
	}
	if archived, err := findArchivedSession(ref); err == nil {
		for i, m := range members {
			if m.SessionID == archived.ID {
				return i, nil
			}
		}
	}
	return -1, fmt.Errorf("member %q is not in this bundle", ref)
}

func findArchivedSession(ref string) (Session, error) {
	archived, err := ListArchived()
	if err != nil {
		return Session{}, err
	}
	ref = strings.TrimSpace(ref)
	if id, ok := strings.CutPrefix(ref, "id:"); ok {
		for _, s := range archived {
			if s.ID == id {
				return s, nil
			}
		}
		return Session{}, fmt.Errorf("archived session %q not found", ref)
	}
	var matches []Session
	number, isNum := environmentNumber(ref)
	for _, s := range archived {
		if s.ID == ref || s.Name == ref || (s.Ticket != "" && s.Ticket == ref) || (isNum && s.Number == number) || strings.HasPrefix(s.ID, ref) {
			matches = append(matches, s)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return Session{}, fmt.Errorf("archived session %q not found", ref)
}

func findSessionRepoBySource(s Session, source string) (RepositoryState, bool) {
	for _, repo := range s.Repositories {
		if samePath(repo.Source, source) {
			return repo, true
		}
	}
	return RepositoryState{}, false
}

func sessionExistsOnDisk(id string) bool {
	_, err := loadSession(id)
	return err == nil
}

// recordMemberEventIfExists acquires the member's session lock before checking
// existence and writing its event log, preventing a concurrent deletion from
// letting RecordEvent recreate a ghost environment directory.
func recordMemberEventIfExists(memberID, eventType, repository string, details map[string]string) (bool, error) {
	release, err := acquireSessionLock(memberID)
	if err != nil {
		return false, err
	}
	defer release()
	if !sessionExistsOnDisk(memberID) {
		return false, nil
	}
	_, err = RecordEvent(memberID, eventType, repository, details)
	return err == nil, err
}

func recordBundleCreatedEvents(session Session) {
	bundle := session.Bundle
	if bundle == nil {
		return
	}
	memberIDs := bundleMemberSessionIDs(bundle.Members)
	_, _ = RecordEvent(session.ID, "bundle.created", bundle.Repo, map[string]string{
		"bundle_session_id":  session.ID,
		"bundle_number":      strconv.Itoa(session.Number),
		"bundle_name":        session.Name,
		"branch":             bundle.Branch,
		"base":               bundle.Base,
		"base_revision":      bundle.BaseRevision,
		"head_revision":      bundle.HeadRevision,
		"member_session_ids": strings.Join(memberIDs, ","),
		"member_count":       strconv.Itoa(len(bundle.Members)),
		"commit_count":       strconv.Itoa(bundleTotalCommits(bundle.Members)),
	})
	for _, member := range bundle.Members {
		_, _ = recordMemberEventIfExists(member.SessionID, "bundle.created", bundle.Repo, map[string]string{
			"bundle_session_id":   session.ID,
			"bundle_number":       strconv.Itoa(session.Number),
			"bundle_name":         session.Name,
			"bundle_branch":       bundle.Branch,
			"member_session_id":   member.SessionID,
			"member_branch":       member.Branch,
			"base_revision":       member.BaseRevision,
			"head_revision":       member.HeadRevision,
			"commits":             strings.Join(member.Commits, ","),
			"cherry_pick_commits": strings.Join(member.CherryPickCommits, ","),
			"commit_count":        strconv.Itoa(len(member.Commits)),
		})
	}
}

func recordBundleAddedEvents(session Session, added []BundleMember) {
	bundle := session.Bundle
	if bundle == nil {
		return
	}
	addedIDs := bundleMemberSessionIDs(added)
	memberIDs := bundleMemberSessionIDs(bundle.Members)
	_, _ = RecordEvent(session.ID, "bundle.updated", bundle.Repo, map[string]string{
		"action":             "member_added",
		"bundle_session_id":  session.ID,
		"bundle_number":      strconv.Itoa(session.Number),
		"bundle_name":        session.Name,
		"branch":             bundle.Branch,
		"head_revision":      bundle.HeadRevision,
		"added_session_ids":  strings.Join(addedIDs, ","),
		"member_session_ids": strings.Join(memberIDs, ","),
		"member_count":       strconv.Itoa(len(bundle.Members)),
		"commit_count":       strconv.Itoa(bundleTotalCommits(bundle.Members)),
	})
	for _, member := range added {
		_, _ = recordMemberEventIfExists(member.SessionID, "bundle.updated", bundle.Repo, map[string]string{
			"action":              "member_added",
			"bundle_session_id":   session.ID,
			"bundle_number":       strconv.Itoa(session.Number),
			"bundle_name":         session.Name,
			"bundle_branch":       bundle.Branch,
			"member_session_id":   member.SessionID,
			"member_branch":       member.Branch,
			"base_revision":       member.BaseRevision,
			"head_revision":       member.HeadRevision,
			"commits":             strings.Join(member.Commits, ","),
			"cherry_pick_commits": strings.Join(member.CherryPickCommits, ","),
			"commit_count":        strconv.Itoa(len(member.Commits)),
		})
	}
}

func recordBundleDroppedEvents(session Session, dropped BundleMember) {
	bundle := session.Bundle
	if bundle == nil {
		return
	}
	memberIDs := bundleMemberSessionIDs(bundle.Members)
	_, _ = RecordEvent(session.ID, "bundle.member_dropped", bundle.Repo, map[string]string{
		"bundle_session_id":  session.ID,
		"bundle_number":      strconv.Itoa(session.Number),
		"bundle_name":        session.Name,
		"branch":             bundle.Branch,
		"head_revision":      bundle.HeadRevision,
		"dropped_session_id": dropped.SessionID,
		"dropped_number":     strconv.Itoa(dropped.Number),
		"dropped_name":       dropped.Name,
		"dropped_branch":     dropped.Branch,
		"member_session_ids": strings.Join(memberIDs, ","),
		"member_count":       strconv.Itoa(len(bundle.Members)),
		"commit_count":       strconv.Itoa(bundleTotalCommits(bundle.Members)),
	})
	_, _ = recordMemberEventIfExists(dropped.SessionID, "bundle.member_dropped", bundle.Repo, map[string]string{
		"bundle_session_id": session.ID,
		"bundle_number":     strconv.Itoa(session.Number),
		"bundle_name":       session.Name,
		"bundle_branch":     bundle.Branch,
		"member_session_id": dropped.SessionID,
		"member_branch":     dropped.Branch,
	})
}

func bundleResultFromSession(action string, session Session, worktree string, added []BundleMember, dropped *BundleMember) BundleResult {
	bundle := session.Bundle
	members := append([]BundleMember(nil), bundle.Members...)
	if members == nil {
		members = []BundleMember{}
	}
	return BundleResult{
		Kind:         "bundle",
		Action:       action,
		SessionID:    session.ID,
		Number:       session.Number,
		Name:         session.Name,
		Path:         SessionPath(session.ID),
		Worktree:     worktree,
		Repo:         bundle.Repo,
		Source:       bundle.Source,
		Branch:       bundle.Branch,
		Base:         bundle.Base,
		BaseRevision: bundle.BaseRevision,
		HeadRevision: bundle.HeadRevision,
		Members:      members,
		Added:        added,
		Dropped:      dropped,
		TotalCommits: bundleTotalCommits(members),
	}
}

func bundleMemberSessionIDs(members []BundleMember) []string {
	ids := make([]string, 0, len(members))
	for _, m := range members {
		ids = append(ids, m.SessionID)
	}
	return ids
}

func bundleTotalCommits(members []BundleMember) int {
	total := 0
	for _, m := range members {
		total += len(m.Commits)
	}
	return total
}

func formatBundleMemberLabel(m BundleMember) string {
	switch {
	case m.Number > 0 && m.Name != "":
		return fmt.Sprintf("member #%03d (%s, branch %s)", m.Number, m.Name, m.Branch)
	case m.Name != "":
		return fmt.Sprintf("member %s (branch %s)", m.Name, m.Branch)
	default:
		return fmt.Sprintf("member %s (branch %s)", m.SessionID, m.Branch)
	}
}

func normalizeBundleRefs(raw []string) ([]string, error) {
	var out []string
	for _, item := range raw {
		for _, part := range strings.Split(item, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				if strings.TrimSpace(item) != "" {
					return nil, fmt.Errorf("empty environment reference in %q", item)
				}
				continue
			}
			out = append(out, trimmed)
		}
	}
	return out, nil
}

func splitNonEmptyLines(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
