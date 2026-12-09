package env

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// setupRepo builds a temp git repo with one commit on main and points
// WorktreesRoot at a fresh ~/.xwing via XWING_HOME.
func setupRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo := t.TempDir()
	mustGit(t, repo, "init", "-b", "main")
	mustGit(t, repo, "config", "user.email", "t@example.com")
	mustGit(t, repo, "config", "user.name", "Tester")
	// hack: the host's global config may demand signed commits; a temp repo must not depend
	// on a gpg agent.
	mustGit(t, repo, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(repo, "README.md"), "hello\n")
	mustGit(t, repo, "add", "README.md")
	mustGit(t, repo, "commit", "-m", "init")
	return repo
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := git(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestCreateMakesWorktreeAndCopiesEnvironmentWithoutDependencySymlinks(t *testing.T) {
	repo := setupRepo(t)
	if err := os.Mkdir(filepath.Join(repo, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".env"), "SECRET=1\n")

	res, err := Create(repo, "feature/x", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !res.Created {
		t.Fatal("expected Created=true on first create")
	}
	if res.Branch != "feature/x" {
		t.Fatalf("branch = %q, want feature/x", res.Branch)
	}
	if fi, err := os.Stat(filepath.Join(res.Path, "README.md")); err != nil || fi.IsDir() {
		t.Fatalf("worktree missing tracked file: %v", err)
	}

	if _, err := os.Lstat(filepath.Join(res.Path, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("unconfigured node_modules should not be wired from another checkout: %v", err)
	}
	envFI, err := os.Lstat(filepath.Join(res.Path, ".env"))
	if err != nil || envFI.Mode()&os.ModeSymlink != 0 {
		t.Fatalf(".env should be a copied regular file: %v", err)
	}
	if contains(res.Wired, "node_modules") || !contains(res.Wired, ".env") {
		t.Fatalf("wired = %v, want only copied environment files", res.Wired)
	}
}

func TestCreateIsIdempotent(t *testing.T) {
	repo := setupRepo(t)
	first, err := Create(repo, "dev", "")
	if err != nil {
		t.Fatalf("first Create: %v", err)
	}
	second, err := Create(repo, "dev", "")
	if err != nil {
		t.Fatalf("second Create: %v", err)
	}
	if second.Created {
		t.Fatal("expected Created=false on repeat create")
	}
	if second.Path != first.Path {
		t.Fatalf("repeat path %q != first %q", second.Path, first.Path)
	}
	if len(second.Wired) != 0 {
		t.Fatalf("repeat create should not re-wire, got %v", second.Wired)
	}
}

func TestCreateEnsuresIsolatedStateDir(t *testing.T) {
	repo := setupRepo(t)
	res, err := Create(repo, "dev", "")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !pathInside(res.State, SessionPath(res.SessionID)) {
		t.Fatalf("state = %q, want it inside session %q", res.State, res.SessionID)
	}
	if fi, err := os.Stat(res.State); err != nil || !fi.IsDir() {
		t.Fatalf("state dir not created at %s: %v", res.State, err)
	}
	// safety: the state dir lives outside the worktree, so it can never dirty the checkout.
	if clean, err := worktreeClean(res.Path); err != nil || !clean {
		t.Fatalf("worktree not clean after create (clean=%v err=%v)", clean, err)
	}
}

func TestCreateReuseReportsAndBackfillsStateDir(t *testing.T) {
	repo := setupRepo(t)
	first, err := Create(repo, "dev", "")
	if err != nil {
		t.Fatalf("first Create: %v", err)
	}
	// safety: a pre-state-isolation environment has a worktree but no state dir.
	if err := os.RemoveAll(first.State); err != nil {
		t.Fatal(err)
	}
	second, err := Create(repo, "dev", "")
	if err != nil {
		t.Fatalf("second Create: %v", err)
	}
	if second.Created {
		t.Fatal("expected Created=false on reuse")
	}
	if second.State != first.State {
		t.Fatalf("reuse state = %q, want %q", second.State, first.State)
	}
	if fi, err := os.Stat(second.State); err != nil || !fi.IsDir() {
		t.Fatalf("state dir not backfilled on reuse: %v", err)
	}
}

func TestRemoveLeavesStateDir(t *testing.T) {
	repo := setupRepo(t)
	res, err := Create(repo, "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Remove(res.Path, false, false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if fi, err := os.Stat(res.State); err != nil || !fi.IsDir() {
		t.Fatalf("remove must leave the state dir, got: %v", err)
	}
}

func TestCreateChecksOutExistingBranch(t *testing.T) {
	repo := setupRepo(t)
	mustGit(t, repo, "branch", "existing")
	res, err := Create(repo, "existing", "")
	if err != nil {
		t.Fatalf("Create on existing branch: %v", err)
	}
	if !res.Created || res.Branch != "existing" {
		t.Fatalf("unexpected result %+v", res)
	}
}

func TestCreateResolvesByNameUnderHome(t *testing.T) {
	repo := setupRepo(t)
	_, name, err := ResolveRepo(repo)
	if err != nil {
		t.Fatal(err)
	}
	if name != filepath.Base(repo) {
		t.Fatalf("repo name = %q, want %q", name, filepath.Base(repo))
	}
	if _, _, err := ResolveRepo(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("expected error for missing repo")
	}
}

func TestListReportsEnvironments(t *testing.T) {
	repo := setupRepo(t)
	if _, err := Create(repo, "a", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(repo, "feature/b", ""); err != nil {
		t.Fatal(err)
	}
	entries, err := List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(entries), entries)
	}
	branches := map[string]bool{}
	for _, e := range entries {
		branches[e.Branch] = true
		if e.Repo != filepath.Base(repo) {
			t.Fatalf("entry repo = %q, want %q", e.Repo, filepath.Base(repo))
		}
	}
	if !branches["a"] || !branches["feature/b"] {
		t.Fatalf("branches = %v, want a and feature/b", branches)
	}
}

func TestRemoveRefusesDirtyUnlessForced(t *testing.T) {
	repo := setupRepo(t)
	res, err := Create(repo, "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(res.Path, "README.md"), "changed\n")

	if _, err := Remove(res.Path, false, false); err == nil {
		t.Fatal("expected Remove to refuse a dirty worktree")
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatal("worktree should still exist after refused remove")
	}
	if _, err := Remove(res.Path, true, false); err != nil {
		t.Fatalf("forced Remove: %v", err)
	}
	if _, err := os.Stat(res.Path); !os.IsNotExist(err) {
		t.Fatal("worktree should be gone after forced remove")
	}
}

func TestRemoveByID(t *testing.T) {
	repo := setupRepo(t)
	res, err := Create(repo, "feature/x", "")
	if err != nil {
		t.Fatal(err)
	}
	id := res.Repo + "/" + res.Branch
	if _, err := Remove(id, false, false); err != nil {
		t.Fatalf("Remove by id %q: %v", id, err)
	}
	if _, err := os.Stat(res.Path); !os.IsNotExist(err) {
		t.Fatal("worktree should be gone")
	}
}

func TestRemoveMissingErrors(t *testing.T) {
	setupRepo(t)
	if _, err := Remove("nosuch/branch", false, false); err == nil {
		t.Fatal("expected error removing a nonexistent environment")
	}
}

func TestSourceDirSelfHealsWhenUnset(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XWING_SOURCE_DIR", "")

	want := filepath.Join(home, "code", "xwing")
	if got := SourceDir(); got != want {
		t.Errorf("SourceDir() with unset XWING_SOURCE_DIR = %q, want %q", got, want)
	}
	if got := DefaultSourceDir(); got != want {
		t.Errorf("DefaultSourceDir() = %q, want %q", got, want)
	}

	// safety: an explicit value still wins over the self-heal default.
	t.Setenv("XWING_SOURCE_DIR", "/explicit/xwing")
	if got := SourceDir(); got != "/explicit/xwing" {
		t.Errorf("SourceDir() with explicit env = %q, want /explicit/xwing", got)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func TestRemoveByEnvironmentNumber(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	id, path := prunableSession(t, "numbered")
	session, err := loadSession(id)
	if err != nil {
		t.Fatalf("loadSession: %v", err)
	}
	if session.Number == 0 {
		t.Fatal("session has no number; the test cannot address it by one")
	}
	for _, form := range []string{strconv.Itoa(session.Number), "#" + strconv.Itoa(session.Number)} {
		if got, err := resolveTarget(form); err != nil || !samePath(got, path) {
			t.Fatalf("resolveTarget(%q) = %q, %v; want %q", form, got, err, path)
		}
	}
	if _, err := Remove(strconv.Itoa(session.Number), false, false); err != nil {
		t.Fatalf("Remove by number: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("worktree should be gone after removal by number")
	}
	if sessionRecordsPath(t, id, path) {
		t.Fatal("session manifest still records the removed worktree")
	}
}

func TestRemoveByNumberRefusesAmbiguousOrEmptySessions(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	empty, _, err := CreateSession("empty", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if _, err := Remove(strconv.Itoa(empty.Number), false, false); err == nil || !strings.Contains(err.Error(), "--session") {
		t.Fatalf("empty session by number: got %v, want a pointer to --session", err)
	}

	multi, _, err := CreateSession("multi", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	second, _ := setupRemoteRepo(t)
	for _, src := range []string{source, second} {
		if _, _, err := AddRepository(multi.ID, src, "feature-x", "main"); err != nil {
			t.Fatalf("AddRepository: %v", err)
		}
	}
	if _, err = Remove(strconv.Itoa(multi.Number), false, false); err == nil || !strings.Contains(err.Error(), "2 worktrees") {
		t.Fatalf("multi-repo session by number: got %v, want a refusal naming both worktrees", err)
	}
	if _, err := Remove("999999", false, false); err == nil {
		t.Fatal("expected an error for an unknown environment number")
	}
}
