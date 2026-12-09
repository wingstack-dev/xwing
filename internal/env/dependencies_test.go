package env

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfiguredDependencyCreateUsesRealInstallAndSharedCache(t *testing.T) {
	repo, log := setupDependencyRepo(t)
	session, _, err := CreateSession("frontend", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "frontend-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatalf("add repository: %v", err)
	}
	modules := filepath.Join(result.Path, "web", "node_modules")
	info, err := os.Lstat(modules)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("node_modules = %v, %v; want real directory", info, err)
	}
	if len(result.Dependencies) != 1 || result.Dependencies[0].Status != "ready" {
		t.Fatalf("result dependencies = %+v", result.Dependencies)
	}
	state := session.Repositories[0].Dependencies[0]
	if state.Status != "ready" || state.InstallKey == "" || state.LockfileDigest == "" || state.Identity != "node@v20.1.0/npm@10.8.0" {
		t.Fatalf("dependency state = %+v", state)
	}
	if state.CachePath != os.Getenv("npm_config_cache") {
		t.Fatalf("cache path %q differs from npm configuration", state.CachePath)
	}
	if info, err := os.Stat(state.CachePath); err != nil || !info.IsDir() {
		t.Fatalf("shared cache = %v, %v", info, err)
	}
	invocations := readInvocationLog(t, log)
	if len(invocations) != 1 || invocations[0] != "ci --prefer-offline --no-audit --no-fund" {
		t.Fatalf("npm invocations = %q", invocations)
	}
	if _, repeated, err := AddRepositoryWithDependencies(session.ID, repo, "frontend-work", "main", []DependencySpec{{Path: "web"}}, true); err != nil {
		t.Fatalf("repeat add: %v", err)
	} else if repeated.Created || repeated.Dependencies[0].Status != "ready" {
		t.Fatalf("repeat add = %+v", repeated)
	}
	if got := len(readInvocationLog(t, log)); got != 1 {
		t.Fatalf("idempotent add reinstalled dependencies %d times", got)
	}
	second, _, err := CreateSession("frontend-two", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err = AddRepositoryWithDependencies(second.ID, repo, "frontend-two-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatalf("second environment: %v", err)
	}
	if secondCache := second.Repositories[0].Dependencies[0].CachePath; secondCache != state.CachePath {
		t.Fatalf("compatible environments use cache %q and %q, want one shared path", state.CachePath, secondCache)
	}
}

func TestDependencyRefreshTracksLockfileAndToolIdentity(t *testing.T) {
	repo, log := setupDependencyRepo(t)
	session, _, err := CreateSession("refresh", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "refresh-work", "main", []DependencySpec{{Path: "web", Manager: "npm", Runtime: "node"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	initial := session.Repositories[0].Dependencies[0]
	writeFile(t, filepath.Join(result.Path, "web", "package-lock.json"), `{"lockfileVersion":3,"packages":{"new":{}}}`+"\n")
	status, err := StatusSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	stale := status.Repositories[0].Dependencies[0]
	if stale.Status != "stale" || !strings.Contains(stale.Reason, "lockfile changed") {
		t.Fatalf("lockfile status = %+v", stale)
	}
	refreshed, err := RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatalf("refresh lockfile: %v", err)
	}
	afterLock := refreshed.Repositories[0].Dependencies[0]
	if afterLock.Status != "ready" || afterLock.LockfileDigest == initial.LockfileDigest || afterLock.CachePath != initial.CachePath {
		t.Fatalf("after lockfile refresh = %+v; initial = %+v", afterLock, initial)
	}

	t.Setenv("FAKE_NODE_VERSION", "v22.0.0")
	status, err = StatusSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	stale = status.Repositories[0].Dependencies[0]
	if stale.Status != "stale" || !strings.Contains(stale.Reason, "runtime or package manager changed") {
		t.Fatalf("runtime status = %+v", stale)
	}
	refreshed, err = RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatalf("refresh runtime: %v", err)
	}
	afterRuntime := refreshed.Repositories[0].Dependencies[0]
	if afterRuntime.Status != "ready" || afterRuntime.Identity != "node@v22.0.0/npm@10.8.0" || afterRuntime.CachePath != initial.CachePath {
		t.Fatalf("after runtime refresh = %+v", afterRuntime)
	}
	if got := len(readInvocationLog(t, log)); got != 3 {
		t.Fatalf("npm install count = %d, want create + lockfile + runtime refresh", got)
	}
	t.Setenv("npm_config_cache", filepath.Join(t.TempDir(), "other-cache"))
	refreshed, err = RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	afterCache := refreshed.Repositories[0].Dependencies[0]
	if afterCache.Status != "ready" || afterCache.InstallKey != afterRuntime.InstallKey || afterCache.CachePath != os.Getenv("npm_config_cache") {
		t.Fatalf("cache change invalidated install or reported stale path: %+v", afterCache)
	}
	if got := len(readInvocationLog(t, log)); got != 3 {
		t.Fatalf("cache setting reinstalled healthy dependencies: %d installs", got)
	}
}

func TestDependencySetupFailureKeepsUsableGitSession(t *testing.T) {
	tests := []struct {
		name       string
		configure  func(*testing.T)
		wantReason string
	}{
		{
			name: "manager unavailable",
			configure: func(t *testing.T) {
				bin := t.TempDir()
				gitPath, err := exec.LookPath("git")
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(bin, "node"), "#!/bin/sh\necho v20.1.0\n")
				if err := os.Chmod(filepath.Join(bin, "node"), 0o755); err != nil {
					t.Fatal(err)
				}
				t.Setenv("PATH", bin)
			},
			wantReason: `manager "npm" unavailable`,
		},
		{
			name: "cache configuration failure",
			configure: func(t *testing.T) {
				t.Setenv("FAKE_MANAGER_CONFIG_FAIL", "1")
			},
			wantReason: "npm config get cache",
		},
		{
			name: "lifecycle failure",
			configure: func(t *testing.T) {
				t.Setenv("FAKE_MANAGER_FAIL", "1")
			},
			wantReason: "npm ci",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo, _ := setupDependencyRepo(t)
			tt.configure(t)
			session, _, err := CreateSession("best-effort", "", FreshnessOff, PublishedDeny)
			if err != nil {
				t.Fatal(err)
			}
			session, result, err := AddRepositoryWithDependencies(session.ID, repo, "best-effort-work", "main", []DependencySpec{{Path: "web"}}, true)
			if err != nil {
				t.Fatalf("dependency failure must not fail add: %v", err)
			}
			if _, err := os.Stat(result.Path); err != nil {
				t.Fatalf("worktree was rolled back: %v", err)
			}
			if got := currentBranch(result.Path); got != "best-effort-work" {
				t.Fatalf("worktree branch = %q", got)
			}
			if len(result.Dependencies) != 1 || result.Dependencies[0].Status != "error" || !strings.Contains(result.Dependencies[0].Reason, tt.wantReason) {
				t.Fatalf("dependencies = %+v", result.Dependencies)
			}
			if len(result.DependencyWarnings) != 1 || !strings.Contains(result.DependencyWarnings[0], tt.wantReason) {
				t.Fatalf("warnings = %q", result.DependencyWarnings)
			}
			persisted, err := FindSession(session.ID)
			if err != nil || len(persisted.Repositories) != 1 || persisted.Repositories[0].Path != result.Path {
				t.Fatalf("persisted session = %+v, %v", persisted, err)
			}
			refreshed, refreshErr := RefreshSession(session.ID, nil)
			if !IsDependencyRefreshError(refreshErr) || refreshed.Repositories[0].Dependencies[0].Status != "error" {
				t.Fatalf("explicit refresh = %+v, %v; want persisted dependency error", refreshed.Repositories[0].Dependencies, refreshErr)
			}
		})
	}
}

func TestDependencyReceiptUsesPostInstallLockfile(t *testing.T) {
	repo, _ := setupDependencyRepo(t)
	t.Setenv("FAKE_MANAGER_REWRITE_LOCK", "1")
	session, _, err := CreateSession("rewritten-lock", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "rewritten-lock-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	state := session.Repositories[0].Dependencies[0]
	inputs, err := dependencyInputState(result.Path, state)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != "ready" || state.LockfileDigest != inputs.digest || state.InstallKey != inputs.installKey {
		t.Fatalf("post-install receipt = %+v; inputs = %+v", state, inputs)
	}
	status, err := StatusSession(session.ID)
	if err != nil || status.Repositories[0].Dependencies[0].Status != "ready" {
		t.Fatalf("immediate status = %+v, %v", status.Repositories[0].Dependencies, err)
	}
}

func TestActualNPMEmptyPackageCreatesRealLocalNodeModules(t *testing.T) {
	if _, err := exec.LookPath("npm"); err != nil {
		t.Skip("npm is unavailable")
	}
	t.Setenv("npm_config_cache", t.TempDir())
	t.Setenv("npm_config_offline", "true")
	repo := setupRepo(t)
	web := filepath.Join(repo, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(web, "package.json"), `{"name":"empty-fixture","version":"1.0.0","private":true}`+"\n")
	writeFile(t, filepath.Join(web, "package-lock.json"), `{"name":"empty-fixture","version":"1.0.0","lockfileVersion":3,"requires":true,"packages":{"":{"name":"empty-fixture","version":"1.0.0"}}}`+"\n")
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	mustGit(t, repo, "add", ".gitignore", "web/package.json", "web/package-lock.json")
	mustGit(t, repo, "commit", "-m", "empty frontend")
	session, _, err := CreateSession("actual-npm", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "actual-npm-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	state := session.Repositories[0].Dependencies[0]
	modules := filepath.Join(result.Path, "web", "node_modules")
	info, statErr := os.Lstat(modules)
	if state.Status != "ready" || statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("state = %+v; node_modules = %v, %v", state, info, statErr)
	}
}

func TestExistingBranchRebasesBeforeDependencyReceipt(t *testing.T) {
	repo, _ := setupDependencyRepo(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	mustGit(t, filepath.Dir(remote), "clone", "--bare", repo, remote)
	mustGit(t, repo, "remote", "add", "origin", remote)
	mustGit(t, repo, "push", "-u", "origin", "main")
	mustGit(t, repo, "branch", "existing-work")
	writeFile(t, filepath.Join(repo, "web", "package-lock.json"), `{"lockfileVersion":3,"packages":{"rebased":{}}}`+"\n")
	mustGit(t, repo, "add", "web/package-lock.json")
	mustGit(t, repo, "commit", "-m", "update lockfile")
	mustGit(t, repo, "push", "origin", "main")

	session, _, err := CreateSession("existing", "", FreshnessRebase, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "existing-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatalf("add existing branch: %v", err)
	}
	lockfile, err := os.ReadFile(filepath.Join(result.Path, "web", "package-lock.json"))
	if err != nil || !strings.Contains(string(lockfile), "rebased") {
		t.Fatalf("worktree did not rebase to the new lockfile: %q, %v", lockfile, err)
	}
	state := session.Repositories[0].Dependencies[0]
	inputs, err := dependencyInputState(result.Path, state)
	if err != nil {
		t.Fatal(err)
	}
	if state.Status != "ready" || state.LockfileDigest != inputs.digest || state.InstallKey != inputs.installKey {
		t.Fatalf("dependency receipt predates rebased lockfile: state=%+v inputs=%+v", state, inputs)
	}
}

func TestDependencyLifecycleOutputIsPersistedAsDirty(t *testing.T) {
	repo, _ := setupDependencyRepo(t)
	t.Setenv("FAKE_MANAGER_GENERATED", "generated-by-lifecycle.txt")
	session, _, err := CreateSession("lifecycle", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "lifecycle-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatalf("add repository: %v", err)
	}
	if _, err := os.Stat(filepath.Join(result.Path, "web", "generated-by-lifecycle.txt")); err != nil {
		t.Fatalf("fake lifecycle output: %v", err)
	}
	repository := session.Repositories[0]
	if !repository.Dirty {
		t.Fatalf("returned repository says clean after lifecycle output: %+v", repository)
	}
	if repository.RefreshResult != "offline-created" {
		t.Fatalf("post-install inspection lost refresh result: %+v", repository)
	}
	persisted, err := FindSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !persisted.Repositories[0].Dirty || persisted.Repositories[0].RefreshResult != repository.RefreshResult {
		t.Fatalf("persisted repository = %+v, want dirty with refresh result %q", persisted.Repositories[0], repository.RefreshResult)
	}
}

func TestDependencyRefreshLifecycleOutputUpdatesDirtyState(t *testing.T) {
	repo, _ := setupDependencyRepo(t)
	session, _, err := CreateSession("refresh-lifecycle", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "refresh-lifecycle-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if session.Repositories[0].Dirty {
		t.Fatalf("initial dependency install unexpectedly dirtied checkout: %+v", session.Repositories[0])
	}
	if err := os.RemoveAll(filepath.Join(result.Path, "web", "node_modules")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_MANAGER_GENERATED", "generated-during-refresh.txt")
	refreshed, err := RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if !refreshed.Repositories[0].Dirty {
		t.Fatalf("refresh persisted a clean receipt after lifecycle output: %+v", refreshed.Repositories[0])
	}
	if refreshed.Repositories[0].RefreshResult != "off" {
		t.Fatalf("post-install inspection lost refresh result: %+v", refreshed.Repositories[0])
	}
}

func TestDependencyStatusDiagnosesMissingAndRefreshSafelyReplacesSymlink(t *testing.T) {
	repo, _ := setupDependencyRepo(t)
	session, _, err := CreateSession("repair", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "repair-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	modules := filepath.Join(result.Path, "web", "node_modules")
	if err := os.RemoveAll(modules); err != nil {
		t.Fatal(err)
	}
	status, err := StatusSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	missing := status.Repositories[0].Dependencies[0]
	if missing.Status != "missing" || !strings.Contains(missing.Reason, "node_modules is missing") {
		t.Fatalf("missing status = %+v", missing)
	}

	outside := t.TempDir()
	sentinel := filepath.Join(outside, "keep")
	writeFile(t, sentinel, "safe\n")
	if err := os.Symlink(outside, modules); err != nil {
		t.Fatal(err)
	}
	status, err = StatusSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := status.Repositories[0].Dependencies[0]; got.Status != "stale" || !strings.Contains(got.Reason, "symlink") {
		t.Fatalf("symlink status = %+v", got)
	}
	if _, err := RefreshSession(session.ID, nil); err != nil {
		t.Fatalf("refresh symlink: %v", err)
	}
	info, err := os.Lstat(modules)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("refreshed node_modules = %v, %v", info, err)
	}
	if got, err := os.ReadFile(sentinel); err != nil || string(got) != "safe\n" {
		t.Fatalf("symlink target was changed: %q, %v", got, err)
	}
	_ = session
}

func TestDependencyRemovalReclaimsInstallButKeepsSharedCache(t *testing.T) {
	repo, _ := setupDependencyRepo(t)
	session, _, err := CreateSession("remove", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "remove-work", "main", []DependencySpec{{Path: "web"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	cache := session.Repositories[0].Dependencies[0].CachePath
	if _, err := Remove(result.Path, false, false); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(result.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists after removal: %v", err)
	}
	if info, err := os.Stat(cache); err != nil || !info.IsDir() {
		t.Fatalf("shared cache should survive environment removal: %v, %v", info, err)
	}
}

func TestDependencyDeclarationRejectsPathsOutsideRepository(t *testing.T) {
	for _, spec := range []DependencySpec{{Path: "../outside"}, {Path: "web", Lockfile: "../../lock"}} {
		if _, err := normalizeDependencySpecs([]DependencySpec{spec}); err == nil || !strings.Contains(err.Error(), "inside the repository") {
			t.Fatalf("normalize %+v = %v, want containment error", spec, err)
		}
	}
}

// managerFixture imitates one package manager's command surface so dependency
// behavior is asserted without reaching the network.
type managerFixture struct {
	manager    string
	lockfile   string
	lock       string
	rewritten  string
	cacheQuery string
	cacheShell string
}

var npmFixture = managerFixture{
	manager:    "npm",
	lockfile:   "package-lock.json",
	lock:       `{"lockfileVersion":3,"packages":{}}`,
	rewritten:  `{"lockfileVersion":3,"packages":{"after":{}}}`,
	cacheQuery: "config get cache",
	cacheShell: "$npm_config_cache",
}

var pnpmFixture = managerFixture{
	manager:    "pnpm",
	lockfile:   "pnpm-lock.yaml",
	lock:       "lockfileVersion: '9'\npackages: {}",
	rewritten:  "lockfileVersion: '9'\npackages:\n  after: {}",
	cacheQuery: "store path",
	cacheShell: "$FAKE_MANAGER_STORE",
}

func setupDependencyRepo(t *testing.T) (string, string) {
	t.Helper()
	return setupManagerRepo(t, npmFixture)
}

func setupManagerRepo(t *testing.T, fixture managerFixture) (string, string) {
	t.Helper()
	repo := setupRepo(t)
	web := filepath.Join(repo, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(web, "package.json"), `{"name":"fixture","private":true}`+"\n")
	writeFile(t, filepath.Join(web, fixture.lockfile), fixture.lock+"\n")
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	mustGit(t, repo, "add", ".gitignore", "web/package.json", "web/"+fixture.lockfile)
	mustGit(t, repo, "commit", "-m", "add frontend")

	bin := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), fixture.manager+".log")
	node := "#!/bin/sh\nprintf '%s\\n' \"${FAKE_NODE_VERSION:-v20.1.0}\"\n"
	manager := `#!/bin/sh
if [ "$1" = --version ]; then
  printf '%s\n' "${FAKE_MANAGER_VERSION:-10.8.0}"
  exit 0
fi
if [ "$*" = "` + fixture.cacheQuery + `" ]; then
  if [ -n "$FAKE_MANAGER_CONFIG_FAIL" ]; then exit 19; fi
  test -f ` + fixture.lockfile + ` || exit 18
  printf '%s\n' "` + fixture.cacheShell + `"
  exit 0
fi
printf '%s\n' "$*" >> "$FAKE_MANAGER_LOG"
if [ -n "$FAKE_MANAGER_FAIL" ]; then echo lifecycle failed >&2; exit 17; fi
mkdir -p node_modules "` + fixture.cacheShell + `"
printf installed > node_modules/.fixture
if [ -n "$FAKE_MANAGER_GENERATED" ]; then printf generated > "$FAKE_MANAGER_GENERATED"; fi
if [ -n "$FAKE_MANAGER_REWRITE_LOCK" ]; then printf '%s\n' '` + fixture.rewritten + `' > ` + fixture.lockfile + `; fi
`
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte(node), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, fixture.manager), []byte(manager), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_MANAGER_LOG", log)
	t.Setenv("FAKE_NODE_VERSION", "v20.1.0")
	t.Setenv("FAKE_MANAGER_VERSION", "10.8.0")
	cache := filepath.Join(t.TempDir(), "native-"+fixture.manager+"-cache")
	t.Setenv("npm_config_cache", cache)
	t.Setenv("FAKE_MANAGER_STORE", cache)
	return repo, log
}

func readInvocationLog(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read invocation log: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(data)), "\n")
}

func TestPnpmDependencyInstallsFrozenFromSharedStore(t *testing.T) {
	repo, log := setupManagerRepo(t, pnpmFixture)
	session, _, err := CreateSession("pnpm-frontend", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "pnpm-work", "main", []DependencySpec{{Path: "web", Manager: "pnpm"}}, true)
	if err != nil {
		t.Fatalf("add repository: %v", err)
	}
	state := session.Repositories[0].Dependencies[0]
	if state.Lockfile != "pnpm-lock.yaml" {
		t.Fatalf("lockfile = %q, want the pnpm default", state.Lockfile)
	}
	if state.Status != "ready" || state.Identity != "node@v20.1.0/pnpm@10.8.0" {
		t.Fatalf("dependency state = %+v", state)
	}
	if state.CachePath != os.Getenv("FAKE_MANAGER_STORE") {
		t.Fatalf("cache path %q is not the reported pnpm store", state.CachePath)
	}
	invocations := readInvocationLog(t, log)
	if len(invocations) != 1 || invocations[0] != "install --frozen-lockfile --prefer-offline" {
		t.Fatalf("pnpm invocations = %q", invocations)
	}
	modules := filepath.Join(result.Path, "web", "node_modules")
	info, statErr := os.Lstat(modules)
	if statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("node_modules = %v, %v; want real directory", info, statErr)
	}
	second, _, err := CreateSession("pnpm-frontend-two", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	second, _, err = AddRepositoryWithDependencies(second.ID, repo, "pnpm-two-work", "main", []DependencySpec{{Path: "web", Manager: "pnpm"}}, true)
	if err != nil {
		t.Fatalf("second environment: %v", err)
	}
	if secondStore := second.Repositories[0].Dependencies[0].CachePath; secondStore != state.CachePath {
		t.Fatalf("environments report stores %q and %q, want one shared store", state.CachePath, secondStore)
	}
}

func TestUnknownDependencyManagerNamesSupportedManagers(t *testing.T) {
	_, err := normalizeDependencySpecs([]DependencySpec{{Path: "web", Manager: "yarn"}})
	if err == nil {
		t.Fatal("normalize accepted an unsupported manager")
	}
	for _, want := range []string{"npm", "pnpm", "yarn"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not mention %q", err, want)
		}
	}
}

func TestActualPnpmEmptyPackageCreatesRealLocalNodeModules(t *testing.T) {
	if _, err := exec.LookPath("pnpm"); err != nil {
		t.Skip("pnpm is unavailable")
	}
	t.Setenv("PNPM_HOME", t.TempDir())
	repo := setupRepo(t)
	web := filepath.Join(repo, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(web, "package.json"), `{"name":"empty-fixture","version":"1.0.0","private":true}`+"\n")
	writeFile(t, filepath.Join(web, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n\nsettings:\n  autoInstallPeers: true\n  excludeLinksFromLockfile: false\n\nimporters:\n\n  .: {}\n")
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	mustGit(t, repo, "add", ".gitignore", "web/package.json", "web/pnpm-lock.yaml")
	mustGit(t, repo, "commit", "-m", "empty frontend")
	session, _, err := CreateSession("actual-pnpm", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "actual-pnpm-work", "main", []DependencySpec{{Path: "web", Manager: "pnpm"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	state := session.Repositories[0].Dependencies[0]
	modules := filepath.Join(result.Path, "web", "node_modules")
	info, statErr := os.Lstat(modules)
	if state.Status != "ready" || statErr != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("state = %+v; node_modules = %v, %v", state, info, statErr)
	}
	if storeInfo, err := os.Stat(state.CachePath); err != nil || !storeInfo.IsDir() {
		t.Fatalf("pnpm store %q = %v, %v; want a real directory", state.CachePath, storeInfo, err)
	}
}

func TestRefreshAdoptsAChangedDependencyDeclaration(t *testing.T) {
	repo, _ := setupManagerRepo(t, npmFixture)
	writeFile(t, filepath.Join(repo, "web", pnpmFixture.lockfile), pnpmFixture.lock+"\n")
	mustGit(t, repo, "add", "web/"+pnpmFixture.lockfile)
	mustGit(t, repo, "commit", "-m", "add a pnpm lockfile")
	session, _, err := CreateSession("adopts", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepositoryWithDependencies(session.ID, repo, "adopts-work", "main",
		[]DependencySpec{{Path: "web", Manager: "npm", Runtime: "node"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.Repositories[0].Dependencies[0].Manager; got != "npm" {
		t.Fatalf("manager = %q, want the declared npm", got)
	}

	declared := map[string][]DependencySpec{
		session.Repositories[0].Source: {{Path: "web", Manager: "pnpm", Runtime: "node"}},
	}
	refreshed, _ := RefreshSession(session.ID, declared)
	state := refreshed.Repositories[0].Dependencies[0]
	if state.Manager != "pnpm" {
		t.Fatalf("manager = %q after refresh, want the newly declared pnpm", state.Manager)
	}
	if state.Lockfile != pnpmFixture.lockfile {
		t.Fatalf("lockfile = %q, want the new manager's default %q", state.Lockfile, pnpmFixture.lockfile)
	}
	if state.InstallKey != "" {
		t.Errorf("a changed declaration kept its install receipt: %+v", state)
	}

	persisted, err := FindSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := persisted.Repositories[0].Dependencies[0].Manager; got != "pnpm" {
		t.Fatalf("persisted manager = %q, want pnpm", got)
	}

	before := persisted.Repositories[0].Dependencies[0]
	again, _ := RefreshSession(session.ID, declared)
	if got := again.Repositories[0].Dependencies[0]; got.Manager != before.Manager || got.Lockfile != before.Lockfile {
		t.Fatalf("unchanged declaration drifted: %+v then %+v", before, got)
	}
}

func TestInstallReplacesATreeAnotherManagerInstalled(t *testing.T) {
	repo, _ := setupManagerRepo(t, pnpmFixture)
	session, _, err := CreateSession("foreign-tree", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "foreign-work", "main",
		[]DependencySpec{{Path: "web", Manager: "pnpm"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	modules := filepath.Join(result.Path, "web", "node_modules")
	writeFile(t, filepath.Join(modules, ".package-lock.json"), `{"lockfileVersion":3}`+"\n")
	writeFile(t, filepath.Join(modules, "left-pad.js"), "stale copy")

	state := session.Repositories[0].Dependencies[0]
	state.Status, state.InstallKey = "stale", ""
	inputs, err := dependencyInputState(result.Path, state)
	if err != nil {
		t.Fatal(err)
	}
	if err := installDependency(state, inputs); err != nil {
		t.Fatalf("install over a foreign tree: %v", err)
	}
	for _, name := range []string{".package-lock.json", "left-pad.js"} {
		if _, err := os.Stat(filepath.Join(modules, name)); !os.IsNotExist(err) {
			t.Errorf("%s survived an install by a different manager: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(modules, ".fixture")); err != nil {
		t.Fatalf("the new manager did not install: %v", err)
	}
}

func TestInstallKeepsATreeItsOwnManagerInstalled(t *testing.T) {
	repo, _ := setupManagerRepo(t, pnpmFixture)
	session, _, err := CreateSession("own-tree", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "own-work", "main",
		[]DependencySpec{{Path: "web", Manager: "pnpm"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	modules := filepath.Join(result.Path, "web", "node_modules")
	writeFile(t, filepath.Join(modules, ".modules.yaml"), "hoistPattern: []\n")
	writeFile(t, filepath.Join(modules, "kept.js"), "linked by this manager")

	state := session.Repositories[0].Dependencies[0]
	inputs, err := dependencyInputState(result.Path, state)
	if err != nil {
		t.Fatal(err)
	}
	if err := installDependency(state, inputs); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(modules, "kept.js")); err != nil {
		t.Fatalf("an install by the same manager discarded its own tree: %v", err)
	}
}

func TestAddAndRefreshWithoutInstallSkipPackageManagerAndToolchainProbes(t *testing.T) {
	repo, log := setupDependencyRepo(t)
	gitOnly := t.TempDir()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gitPath, filepath.Join(gitOnly, "git")); err != nil {
		t.Fatal(err)
	}
	origPath := os.Getenv("PATH")
	t.Setenv("PATH", gitOnly)

	session, _, err := CreateSession("lightweight", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepositoryWithDependencies(session.ID, repo, "lightweight-work", "main", []DependencySpec{{Path: "web"}}, false)
	if err != nil {
		t.Fatalf("lightweight add: %v", err)
	}
	if len(result.Dependencies) != 1 || result.Dependencies[0].Status != "missing" {
		t.Fatalf("lightweight dependencies = %+v, want status=missing", result.Dependencies)
	}
	if len(result.DependencyWarnings) != 0 {
		t.Fatalf("lightweight add emitted unexpected warnings: %+v", result.DependencyWarnings)
	}
	if _, err := os.Stat(filepath.Join(result.Path, "web", "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("lightweight add created node_modules: %v", err)
	}
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatalf("lightweight add invoked npm: %v", err)
	}
	if status, err := StatusSession(session.ID); err != nil {
		t.Fatalf("status without node/npm: %v", err)
	} else if got := status.Repositories[0].Dependencies[0]; got.Status != "missing" {
		t.Fatalf("status without node_modules = %+v, want missing without toolchain error", got)
	}
	if refreshed, err := RefreshSessionWithoutInstall(session.ID, nil); err != nil {
		t.Fatalf("refresh without install: %v", err)
	} else if got := refreshed.Repositories[0].Dependencies[0]; got.Status != "missing" {
		t.Fatalf("refresh without install = %+v, want missing", got)
	}

	t.Setenv("PATH", origPath)
	refreshed, err := RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatalf("explicit refresh: %v", err)
	}
	if got := refreshed.Repositories[0].Dependencies[0]; got.Status != "ready" {
		t.Fatalf("explicit refresh dependency = %+v, want ready", got)
	}
	if got := len(readInvocationLog(t, log)); got != 1 {
		t.Fatalf("npm install count = %d, want 1", got)
	}
}
