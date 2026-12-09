package env

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	lockWaitTimeout  = 2 * time.Minute
	lockStaleAfter   = 5 * time.Minute
	lockPollInterval = 25 * time.Millisecond
)

type lockOwner struct {
	PID   int    `json:"pid"`
	Token string `json:"token"`
}

func fetchRepository(repo *RepositoryState) {
	if _, err := git(repo.Source, "remote", "get-url", "origin"); err != nil {
		repo.Stale = true
		repo.RefreshReason = "origin remote is unavailable"
		return
	}
	if err := withFetchLock(repo.Source, func() error {
		_, err := git(repo.Source, "fetch", "--prune", "origin")
		return err
	}); err != nil {
		repo.Stale = true
		repo.RefreshReason = "origin fetch failed: " + firstLine(err.Error())
		return
	}
	repo.Stale = false
	repo.LastFetch = time.Now().UTC().Format(time.RFC3339)
}

func withFetchLock(source string, fn func() error) error {
	sum := sha256.Sum256([]byte(canonicalRepo(source)))
	release, err := acquireLock(fmt.Sprintf("%x.fetch", sum[:8]))
	if err != nil {
		return err
	}
	defer release()
	return fn()
}

func acquireLock(name string) (func(), error) {
	return acquireLockWithTiming(name, lockWaitTimeout, lockStaleAfter, lockPollInterval)
}

func acquireLockWithTiming(name string, waitTimeout, staleAfter, pollInterval time.Duration) (func(), error) {
	lock := filepath.Join(Home(), "locks", name)
	if err := os.MkdirAll(filepath.Dir(lock), 0o755); err != nil {
		return nil, err
	}
	tokenBytes := make([]byte, 16)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("create lock owner token: %w", err)
	}
	owner := lockOwner{PID: os.Getpid(), Token: hex.EncodeToString(tokenBytes)}
	ownerPath := filepath.Join(lock, "owner.json")
	deadline := time.Now().Add(waitTimeout)
	signaled := false
	for {
		if err := os.Mkdir(lock, 0o755); err == nil {
			data, marshalErr := json.Marshal(owner)
			if marshalErr != nil {
				_ = os.Remove(lock)
				return nil, marshalErr
			}
			if writeErr := os.WriteFile(ownerPath, data, 0o600); writeErr != nil {
				_ = os.Remove(lock)
				return nil, fmt.Errorf("record lock owner for %s: %w", name, writeErr)
			}
			return func() { releaseOwnedLock(lock, owner) }, nil
		} else if !os.IsExist(err) {
			return nil, err
		}
		reclaimed, reclaimErr := reclaimAbandonedLock(lock, staleAfter, time.Now())
		if reclaimErr != nil {
			return nil, reclaimErr
		}
		if reclaimed {
			continue
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out waiting for %s", name)
		}
		if !signaled && lockWaitForTest != nil {
			signaled = true
			lockWaitForTest(name)
		}
		time.Sleep(pollInterval)
	}
}

// lockWaitForTest fires the first time an acquisition finds its lock held. Only
// a test sets it.
var lockWaitForTest func(name string)

func reclaimAbandonedLock(lock string, staleAfter time.Duration, now time.Time) (bool, error) {
	info, err := os.Stat(lock)
	if err != nil || now.Sub(info.ModTime()) <= staleAfter {
		return false, nil
	}
	ownerPath := filepath.Join(lock, "owner.json")
	data, readErr := os.ReadFile(ownerPath)
	var owner lockOwner
	if readErr != nil || json.Unmarshal(data, &owner) != nil || owner.PID <= 0 || owner.Token == "" {
		return false, fmt.Errorf("stale lock %s has no valid owner metadata; an older xwing process may still hold it; after confirming no xwing process is using it, remove this lock directory", lock)
	}
	if processCanStillOwnLock(owner.PID) {
		return false, nil
	}
	latest, latestErr := os.ReadFile(ownerPath)
	var current lockOwner
	if latestErr != nil || json.Unmarshal(latest, &current) != nil || current != owner {
		return false, nil
	}
	if err := os.Remove(ownerPath); err != nil && !os.IsNotExist(err) {
		return false, nil
	}
	return os.Remove(lock) == nil, nil
}

func releaseOwnedLock(lock string, owner lockOwner) {
	ownerPath := filepath.Join(lock, "owner.json")
	data, err := os.ReadFile(ownerPath)
	if err != nil {
		return
	}
	var current lockOwner
	if json.Unmarshal(data, &current) != nil || current != owner {
		return
	}
	if err := os.Remove(ownerPath); err != nil {
		return
	}
	_ = os.Remove(lock)
}

func resolveFreshBase(repoPath, base string) string {
	base = strings.TrimSpace(base)
	defaultName := defaultBranch(repoPath)
	if base == "" {
		base = defaultName
	}
	if base == defaultName || base == "origin/"+defaultName {
		remote := "refs/remotes/origin/" + defaultName
		if _, err := git(repoPath, "show-ref", "--verify", remote); err == nil {
			return "origin/" + defaultName
		}
	}
	return base
}

// newBranchStart picks where a new branch forks. A default-branch base forks from
// whichever of the local and origin tips contains the other, so unpushed local
// commits carry into the branch and a stale local checkout does not. unpushed
// counts the local commits origin lacks when the local tip wins.
func newBranchStart(repoPath, repoName, base, remoteBase string) (start string, unpushed int, err error) {
	name := defaultBranch(repoPath)
	local, remote := "refs/heads/"+name, "refs/remotes/origin/"+name
	if base != name || remoteBase != "origin/"+name || !branchExists(repoPath, name) {
		return remoteBase, 0, nil
	}
	counts, err := git(repoPath, "rev-list", "--left-right", "--count", local+"..."+remote)
	if err != nil {
		return "", 0, fmt.Errorf("compare %s with %s in %s: %w", name, remoteBase, repoName, err)
	}
	fields := strings.Fields(counts)
	if len(fields) != 2 {
		return "", 0, fmt.Errorf("compare %s with %s in %s: unexpected output %q", name, remoteBase, repoName, counts)
	}
	localOnly, _ := strconv.Atoi(fields[0])
	remoteOnly, _ := strconv.Atoi(fields[1])
	switch {
	case localOnly == 0:
		return remoteBase, 0, nil
	case remoteOnly == 0:
		return local, localOnly, nil
	}
	return "", 0, fmt.Errorf("local %s and %s have diverged in %s (%d local-only, %d remote-only commits): reconcile them, or pass --base %s or --base %s",
		name, remoteBase, repoName, localOnly, remoteOnly, remoteBase, local)
}

func unpushedNote(base string, unpushed int, remoteBase string) string {
	return fmt.Sprintf("forked from local %s, which holds %d commit(s) not on %s", base, unpushed, remoteBase)
}

func refreshRepository(s Session, repo RepositoryState) (RepositoryState, error) {
	if _, err := os.Stat(repo.Path); err != nil {
		repo.Stale = true
		repo.RefreshResult = "missing"
		repo.RefreshReason = "worktree is missing"
		return repo, nil
	}
	if s.Freshness == FreshnessOff {
		repo = inspectRepository(repo)
		repo.RefreshResult = "off"
		repo.RefreshReason = "freshness policy is off"
		return repo, nil
	}

	fetchRepository(&repo)
	if repo.Stale {
		repo = inspectRepository(repo)
		repo.Stale = true
		repo.RefreshResult = "offline"
		if repo.RefreshReason == "" {
			repo.RefreshReason = "remote fetch failed; using last known base"
		}
		return repo, nil
	}
	repo.RemoteBase = resolveFreshBase(repo.Source, repo.Base)
	repo = inspectRepository(repo)
	if s.Freshness == FreshnessFetch {
		repo.RefreshResult = "fetched"
		repo.RefreshReason = ""
		return repo, nil
	}
	if repo.Behind == 0 {
		repo.RefreshResult = "current"
		repo.RefreshReason = ""
		return repo, nil
	}
	if repo.Published && s.Published != PublishedAllow {
		repo.RefreshResult = "skipped"
		repo.RefreshReason = "branch is published and published policy is deny"
		return repo, nil
	}
	if repo.Dirty && s.Freshness != FreshnessStashRebase {
		repo.RefreshResult = "skipped"
		repo.RefreshReason = "worktree has uncommitted changes"
		return repo, nil
	}

	stashed := false
	if repo.Dirty {
		out, err := git(repo.Path, "stash", "push", "--include-untracked", "-m", "xwing env repair checkpoint")
		if err != nil {
			return repo, fmt.Errorf("checkpoint dirty worktree: %w", err)
		}
		stashed = !strings.Contains(out, "No local changes")
	}
	if _, err := git(repo.Path, "rebase", repo.RemoteBase); err != nil {
		_, _ = git(repo.Path, "rebase", "--abort")
		if stashed {
			_, _ = git(repo.Path, "stash", "pop")
		}
		repo = inspectRepository(repo)
		repo.RefreshResult = "rebase-failed"
		repo.RefreshReason = firstLine(err.Error())
		return repo, nil
	}
	if stashed {
		if _, err := git(repo.Path, "stash", "pop"); err != nil {
			repo = inspectRepository(repo)
			repo.RefreshResult = "checkpoint-conflict"
			repo.RefreshReason = firstLine(err.Error())
			return repo, nil
		}
	}
	repo = inspectRepository(repo)
	repo.RefreshResult = "rebased"
	repo.RefreshReason = ""
	return repo, nil
}

func inspectRepository(repo RepositoryState) RepositoryState {
	updated, _, _ := inspectRepositoryWithStatus(repo)
	return updated
}

func inspectRepositoryWithStatus(repo RepositoryState) (RepositoryState, porcelainStatus, error) {
	if repo.Path == "" {
		return repo, porcelainStatus{}, nil
	}
	target := repo.RemoteBase
	if target == "" {
		target = resolveFreshBase(repo.Source, repo.Base)
		repo.RemoteBase = target
	}
	headFast, haveHead := readHeadOID(repo.Path)
	baseRev, haveBase := "", false
	if target != "" {
		baseRev, haveBase = readRefOID(repo.Path, target)
	}
	published, havePublished := readBranchPublished(repo.Path, repo.Branch)

	needBaseGit := target != "" && !haveBase
	needCountsGit := target != "" && !(haveHead && haveBase && headFast == baseRev)
	needPublishedGit := !havePublished

	var (
		st        porcelainStatus
		statusErr error
		countsOut string
		countsErr error
		wg        sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		st, statusErr = gitPorcelainStatus(repo.Path)
	}()
	if needBaseGit {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rev, err := git(repo.Path, "rev-parse", target); err == nil {
				baseRev = rev
				haveBase = true
			}
		}()
	}
	if needCountsGit {
		wg.Add(1)
		go func() {
			defer wg.Done()
			countsOut, countsErr = git(repo.Path, "--no-optional-locks", "rev-list", "--left-right", "--count", target+"...HEAD")
		}()
	}
	if needPublishedGit {
		wg.Add(1)
		go func() {
			defer wg.Done()
			published = branchPublished(repo.Path, repo.Branch)
		}()
	}
	wg.Wait()

	if statusErr == nil {
		if st.headOID != "" {
			repo.HeadRevision = st.headOID
		}
		repo.Dirty = st.dirty
	} else if head, err := git(repo.Path, "rev-parse", "HEAD"); err == nil {
		repo.HeadRevision = head
	}
	repo.Published = published

	if target != "" {
		if haveBase {
			repo.BaseRevision = baseRev
		}
		// safety: if HEAD moved between the fast ref read and git status, recount so
		// ahead/behind cannot stay zero on a concurrent commit.
		if !needCountsGit && repo.HeadRevision != "" && haveBase && repo.HeadRevision != baseRev {
			countsOut, countsErr = git(repo.Path, "--no-optional-locks", "rev-list", "--left-right", "--count", target+"...HEAD")
			needCountsGit = true
		}
		switch {
		case !needCountsGit && repo.HeadRevision != "" && haveBase && repo.HeadRevision == baseRev:
			repo.Behind, repo.Ahead = 0, 0
		case needCountsGit && countsErr == nil:
			fields := strings.Fields(countsOut)
			if len(fields) == 2 {
				repo.Behind, _ = strconv.Atoi(fields[0])
				repo.Ahead, _ = strconv.Atoi(fields[1])
			}
		case statusErr == nil && st.hasAB && st.upstream == target:
			repo.Ahead, repo.Behind = st.ahead, st.behind
		}
	}
	return repo, st, statusErr
}

func branchPublished(path, branch string) bool {
	if branch == "" {
		return false
	}
	refs, err := git(path, "for-each-ref", "--format=%(refname:short)", "refs/remotes")
	if err != nil {
		return false
	}
	for _, ref := range strings.Split(refs, "\n") {
		if strings.HasSuffix(strings.TrimSpace(ref), "/"+branch) {
			return true
		}
	}
	return false
}

func firstLine(value string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(value), "\n")
	return line
}

func canonicalRepo(path string) string {
	return canonicalPath(path)
}
