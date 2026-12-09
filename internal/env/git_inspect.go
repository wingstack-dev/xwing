package env

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const maxGitWorkers = 8

// runBounded executes fn for indices [0, n) using at most maxGitWorkers
// concurrent goroutines. Callers write to disjoint index slots so result order
// stays deterministic without locking.
func runBounded(n int, fn func(i int)) {
	if n <= 0 {
		return
	}
	if n == 1 {
		fn(0)
		return
	}
	workers := min(n, maxGitWorkers)
	jobs := make(chan int, n)
	for i := range n {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				fn(idx)
			}
		}()
	}
	wg.Wait()
}

// GitDir resolves a worktree's per-worktree git directory without spawning git.
// Returns ok=false when the path is not a plain git checkout or linked worktree.
func GitDir(path string) (string, bool) {
	gitDir, _, ok := resolveGitDirs(path)
	return gitDir, ok
}

// resolveGitDirs locates a checkout's per-worktree gitdir and shared commondir
// on disk. Repositories using reftable storage return ok=false so callers fall
// back to git subprocesses.
func resolveGitDirs(path string) (gitDir, commonDir string, ok bool) {
	dotGit := filepath.Join(path, ".git")
	info, err := os.Stat(dotGit)
	if err != nil {
		return "", "", false
	}
	if info.IsDir() {
		gitDir = dotGit
		commonDir = dotGit
	} else {
		var linked bool
		gitDir, linked = linkedGitDir(path)
		if !linked {
			return "", "", false
		}
		if gdInfo, gdErr := os.Stat(gitDir); gdErr != nil || !gdInfo.IsDir() {
			return "", "", false
		}
		commonDir = gitDir
		if data, readErr := os.ReadFile(filepath.Join(gitDir, "commondir")); readErr == nil {
			if rel := strings.TrimSpace(string(data)); rel != "" {
				if filepath.IsAbs(rel) {
					commonDir = filepath.Clean(rel)
				} else {
					commonDir = filepath.Clean(filepath.Join(gitDir, rel))
				}
			}
		} else if !os.IsNotExist(readErr) {
			return "", "", false
		}
		if commonDir != gitDir {
			if cdInfo, cdErr := os.Stat(commonDir); cdErr != nil || !cdInfo.IsDir() {
				return "", "", false
			}
		}
	}
	if _, err := os.Stat(filepath.Join(commonDir, "reftable")); err == nil || !os.IsNotExist(err) {
		return "", "", false
	}
	return gitDir, commonDir, true
}

func isHexOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func readLooseOrPackedRef(gitDir, commonDir, refName string) (string, bool) {
	if refName == "" || strings.HasPrefix(refName, "/") || strings.Contains(refName, "..") || strings.ContainsRune(refName, '\\') {
		return "", false
	}
	rel := filepath.FromSlash(refName)
	if !filepath.IsLocal(rel) {
		return "", false
	}
	dirs := []string{commonDir}
	if gitDir != commonDir {
		dirs = []string{gitDir, commonDir}
	}
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return "", false
		}
		val := strings.TrimSpace(string(data))
		if isHexOID(val) {
			return strings.ToLower(val), true
		}
		return "", false
	}
	return readPackedRef(commonDir, refName)
}

func readPackedRef(commonDir, refName string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(commonDir, "packed-refs"))
	if err != nil {
		return "", false
	}
	for _, raw := range bytes.Split(data, []byte{'\n'}) {
		line := strings.TrimSpace(string(raw))
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		oid, name, ok := strings.Cut(line, " ")
		if ok && name == refName && isHexOID(oid) {
			return strings.ToLower(oid), true
		}
	}
	return "", false
}

func readHeadOID(path string) (string, bool) {
	gitDir, commonDir, ok := resolveGitDirs(path)
	if !ok {
		return "", false
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", false
	}
	head := strings.TrimSpace(string(data))
	if isHexOID(head) {
		return strings.ToLower(head), true
	}
	if refName, isSym := strings.CutPrefix(head, "ref:"); isSym {
		return readLooseOrPackedRef(gitDir, commonDir, strings.TrimSpace(refName))
	}
	return "", false
}

// readRefOID resolves a ref name against loose and packed refs without spawning
// git. Revision expressions and unknown refs return ok=false for git fallback.
func readRefOID(path, ref string) (string, bool) {
	if ref == "" || strings.ContainsAny(ref, "^~:@ \t\r\n\\") || strings.Contains(ref, "..") {
		return "", false
	}
	gitDir, commonDir, ok := resolveGitDirs(path)
	if !ok {
		return "", false
	}
	if strings.HasPrefix(ref, "refs/") {
		return readLooseOrPackedRef(gitDir, commonDir, ref)
	}
	for _, prefix := range []string{"refs/tags/", "refs/heads/", "refs/remotes/"} {
		if oid, found := readLooseOrPackedRef(gitDir, commonDir, prefix+ref); found {
			return oid, true
		}
	}
	return "", false
}

// readBranchPublished checks refs/remotes on disk (loose and packed) for any
// remote-tracking branch ending in "/"+branch, returning ok=false on any
// condition that warrants falling back to git for-each-ref.
func readBranchPublished(path, branch string) (published, ok bool) {
	if branch == "" {
		return false, true
	}
	_, commonDir, dirsOK := resolveGitDirs(path)
	if !dirsOK {
		return false, false
	}
	suffix := "/" + branch
	remotesDir := filepath.Join(commonDir, "refs", "remotes")
	found := false
	errStop := fs.SkipAll
	walkErr := filepath.WalkDir(remotesDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) && p == remotesDir {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(remotesDir, p)
		if relErr != nil {
			return relErr
		}
		if strings.HasSuffix(filepath.ToSlash(rel), suffix) {
			found = true
			return errStop
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errStop) {
		return false, false
	}
	if found {
		return true, true
	}
	data, err := os.ReadFile(filepath.Join(commonDir, "packed-refs"))
	if err != nil {
		if os.IsNotExist(err) {
			return false, true
		}
		return false, false
	}
	for _, raw := range bytes.Split(data, []byte{'\n'}) {
		line := strings.TrimSpace(string(raw))
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		_, name, cutOK := strings.Cut(line, " ")
		if !cutOK {
			continue
		}
		if short, isRemote := strings.CutPrefix(name, "refs/remotes/"); isRemote && strings.HasSuffix(short, suffix) {
			return true, true
		}
	}
	return false, true
}

type porcelainStatus struct {
	headOID  string
	branch   string
	detached bool
	upstream string
	hasAB    bool
	ahead    int
	behind   int
	dirty    bool
}

// InspectWorktreeState reports a worktree's current HEAD revision and dirty
// state in a single git status call. Returns ok=false if git cannot read path.
func InspectWorktreeState(path string) (headRevision string, dirty, ok bool) {
	st, err := gitPorcelainStatus(path)
	if err != nil {
		return "", false, false
	}
	return st.headOID, st.dirty, true
}

// gitPorcelainStatus runs a single `git --no-optional-locks status --porcelain=v2 --branch`
// and extracts HEAD OID, current branch, upstream, ahead/behind, and dirty state.
func gitPorcelainStatus(path string) (porcelainStatus, error) {
	out, err := git(path, "--no-optional-locks", "status", "--porcelain=v2", "--branch")
	if err != nil {
		return porcelainStatus{}, err
	}
	return parsePorcelainStatus(out), nil
}

func parsePorcelainStatus(out string) porcelainStatus {
	var st porcelainStatus
	if out == "" {
		return st
	}
	for _, line := range strings.Split(out, "\n") {
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			switch {
			case strings.HasPrefix(line, "# branch.oid "):
				oid := strings.TrimSpace(strings.TrimPrefix(line, "# branch.oid "))
				if oid != "(initial)" {
					st.headOID = oid
				}
			case strings.HasPrefix(line, "# branch.head "):
				head := strings.TrimSpace(strings.TrimPrefix(line, "# branch.head "))
				if head == "(detached)" {
					st.detached = true
				} else {
					st.branch = head
				}
			case strings.HasPrefix(line, "# branch.upstream "):
				st.upstream = strings.TrimSpace(strings.TrimPrefix(line, "# branch.upstream "))
			case strings.HasPrefix(line, "# branch.ab "):
				fields := strings.Fields(strings.TrimPrefix(line, "# branch.ab "))
				if len(fields) == 2 {
					ahead, errA := strconv.Atoi(strings.TrimPrefix(fields[0], "+"))
					behind, errB := strconv.Atoi(strings.TrimPrefix(fields[1], "-"))
					if errA == nil && errB == nil {
						st.hasAB = true
						st.ahead = ahead
						st.behind = behind
					}
				}
			}
			continue
		}
		st.dirty = true
	}
	return st
}
