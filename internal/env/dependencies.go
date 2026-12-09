package env

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// packageManager adapts one package manager's command surface. A new manager
// arrives as an entry here rather than as a shell command accepted from config.
type packageManager struct {
	defaultLockfile string
	installArgs     []string
	cacheArgs       []string
	// layoutMarker names the file this manager writes into node_modules, which is
	// what identifies the manager an existing tree was installed by.
	layoutMarker string
}

// packageManagers keys adapters by the name a dependency declaration carries.
// pnpm reports a content-addressable store that every worktree hard-links from,
// so its install shares package files instead of copying them per worktree.
var packageManagers = map[string]packageManager{
	"npm": {
		defaultLockfile: "package-lock.json",
		installArgs:     []string{"ci", "--prefer-offline", "--no-audit", "--no-fund"},
		cacheArgs:       []string{"config", "get", "cache"},
		layoutMarker:    ".package-lock.json",
	},
	"pnpm": {
		defaultLockfile: "pnpm-lock.yaml",
		installArgs:     []string{"install", "--frozen-lockfile", "--prefer-offline"},
		cacheArgs:       []string{"store", "path"},
		layoutMarker:    ".modules.yaml",
	},
}

func supportedManagers() []string {
	names := make([]string, 0, len(packageManagers))
	for name := range packageManagers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// normalizeDependencySpecs validates portable repository-relative declarations
// before they are persisted.
func normalizeDependencySpecs(specs []DependencySpec) ([]DependencyState, error) {
	states := make([]DependencyState, 0, len(specs))
	seen := map[string]bool{}
	for _, spec := range specs {
		spec.Path = filepath.Clean(strings.TrimSpace(spec.Path))
		if spec.Path == "" {
			spec.Path = "."
		}
		if err := validateRelativeDependencyPath("dependency path", spec.Path); err != nil {
			return nil, err
		}
		if seen[spec.Path] {
			return nil, fmt.Errorf("dependency path %q is declared more than once", spec.Path)
		}
		seen[spec.Path] = true
		if spec.Manager = strings.TrimSpace(spec.Manager); spec.Manager == "" {
			spec.Manager = "npm"
		}
		adapter, ok := packageManagers[spec.Manager]
		if !ok {
			return nil, fmt.Errorf("dependency %q: manager must be one of %s; got %q", spec.Path, strings.Join(supportedManagers(), ", "), spec.Manager)
		}
		if spec.Lockfile = filepath.Clean(strings.TrimSpace(spec.Lockfile)); spec.Lockfile == "" || spec.Lockfile == "." {
			spec.Lockfile = adapter.defaultLockfile
		}
		if err := validateRelativeDependencyPath("lockfile", spec.Lockfile); err != nil {
			return nil, fmt.Errorf("dependency %q: %w", spec.Path, err)
		}
		if spec.Runtime = strings.TrimSpace(spec.Runtime); spec.Runtime == "" {
			spec.Runtime = "node"
		}
		states = append(states, DependencyState{DependencySpec: spec, Status: "missing", Reason: "not installed yet"})
	}
	sort.Slice(states, func(i, j int) bool { return states[i].Path < states[j].Path })
	return states, nil
}

// configuredDependencyStates preserves a matching install receipt when an
// idempotent add repeats the same configuration. A changed declaration starts
// without a receipt so refresh rematerializes it.
func configuredDependencyStates(existing []DependencyState, specs []DependencySpec) ([]DependencyState, error) {
	states, err := normalizeDependencySpecs(specs)
	if err != nil {
		return nil, err
	}
	for i := range states {
		for _, previous := range existing {
			if previous.DependencySpec == states[i].DependencySpec {
				states[i] = previous
				break
			}
		}
	}
	return states, nil
}

func validateRelativeDependencyPath(label, path string) error {
	if filepath.IsAbs(path) || path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s %q must stay inside the repository", label, path)
	}
	return nil
}

type dependencyInputs struct {
	root, digest, identity, installKey, cachePath string
}

type dependencyInputError struct {
	status string
	err    error
}

func (e *dependencyInputError) Error() string { return e.err.Error() }
func (e *dependencyInputError) Unwrap() error { return e.err }

func inputError(status, format string, args ...any) error {
	return &dependencyInputError{status: status, err: fmt.Errorf(format, args...)}
}

func inputErrorStatus(err error) string {
	var input *dependencyInputError
	if errors.As(err, &input) {
		return input.status
	}
	return "error"
}

func dependencyLockfile(repoPath string, state DependencyState) (root, digest string, err error) {
	root, err = containedExistingDirectory(repoPath, state.Path)
	if err != nil {
		return "", "", err
	}
	lockfile := filepath.Join(root, state.Lockfile)
	lockReal, err := filepath.EvalSymlinks(lockfile)
	if err != nil {
		if os.IsNotExist(err) {
			return "", "", inputError("missing", "lockfile %s is missing", filepath.Join(state.Path, state.Lockfile))
		}
		return "", "", inputError("error", "inspect lockfile %s: %v", filepath.Join(state.Path, state.Lockfile), err)
	}
	if !pathInside(lockReal, root) {
		return "", "", inputError("error", "lockfile %s resolves outside dependency root %s", filepath.Join(state.Path, state.Lockfile), state.Path)
	}
	info, err := os.Stat(lockReal)
	if err != nil || !info.Mode().IsRegular() {
		return "", "", inputError("error", "lockfile %s must be a regular file", filepath.Join(state.Path, state.Lockfile))
	}
	data, err := os.ReadFile(lockReal)
	if err != nil {
		return "", "", inputError("error", "read lockfile %s: %v", filepath.Join(state.Path, state.Lockfile), err)
	}
	lockSum := sha256.Sum256(data)
	return root, hex.EncodeToString(lockSum[:]), nil
}

func dependencyInputState(repoPath string, state DependencyState) (dependencyInputs, error) {
	root, digest, err := dependencyLockfile(repoPath, state)
	if err != nil {
		return dependencyInputs{}, err
	}
	return dependencyToolInputs(root, digest, state)
}

func dependencyToolInputs(root, digest string, state DependencyState) (dependencyInputs, error) {
	identity, err := dependencyToolIdentity(root, state)
	if err != nil {
		return dependencyInputs{}, inputError("error", "%v", err)
	}
	keySum := sha256.Sum256([]byte(digest + "\x00" + identity))
	cachePath, err := dependencyCachePath(root, state.Manager)
	if err != nil {
		return dependencyInputs{}, inputError("error", "%v", err)
	}
	return dependencyInputs{
		root: root, digest: digest, identity: identity,
		installKey: hex.EncodeToString(keySum[:]), cachePath: cachePath,
	}, nil
}

func containedExistingDirectory(repoPath, relative string) (string, error) {
	repoReal, err := filepath.EvalSymlinks(repoPath)
	if err != nil {
		return "", inputError("error", "inspect repository root: %v", err)
	}
	candidate := filepath.Join(repoReal, relative)
	real, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		if os.IsNotExist(err) {
			return "", inputError("missing", "dependency root %s is missing", relative)
		}
		return "", inputError("error", "inspect dependency root %s: %v", relative, err)
	}
	if !pathInside(real, repoReal) {
		return "", inputError("error", "dependency root %s resolves outside the repository", relative)
	}
	info, err := os.Stat(real)
	if err != nil || !info.IsDir() {
		return "", inputError("error", "dependency root %s must be a directory", relative)
	}
	return real, nil
}

func dependencyToolIdentity(root string, state DependencyState) (string, error) {
	runtimeVersion, err := commandVersion(root, state.Runtime)
	if err != nil {
		return "", fmt.Errorf("dependency %s: runtime %q unavailable: %w", state.Path, state.Runtime, err)
	}
	managerVersion, err := commandVersion(root, state.Manager)
	if err != nil {
		return "", fmt.Errorf("dependency %s: manager %q unavailable: %w", state.Path, state.Manager, err)
	}
	return state.Runtime + "@" + runtimeVersion + "/" + state.Manager + "@" + managerVersion, nil
}

func commandVersion(dir, name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	command := exec.Command(path, "--version")
	command.Dir = dir
	out, err := command.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%s --version: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	version := strings.TrimSpace(string(out))
	if version == "" {
		return "", fmt.Errorf("%s --version returned no version", name)
	}
	if len(version) > 256 {
		return "", fmt.Errorf("%s --version returned an unexpectedly long value", name)
	}
	return version, nil
}

func dependencyCachePath(root, manager string) (string, error) {
	adapter, ok := packageManagers[manager]
	if !ok {
		return "", fmt.Errorf("manager %q has no adapter", manager)
	}
	label := manager + " " + strings.Join(adapter.cacheArgs, " ")
	command := exec.Command(manager, adapter.cacheArgs...)
	command.Dir = root
	out, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("%s: %w", label, err)
	}
	path := strings.TrimSpace(string(out))
	if path == "" {
		return "", fmt.Errorf("%s returned no path", label)
	}
	return path, nil
}

func inspectDependency(repoPath string, state DependencyState) DependencyState {
	root, digest, err := dependencyLockfile(repoPath, state)
	if err != nil {
		state.Status, state.Reason = inputErrorStatus(err), err.Error()
		return state
	}
	modules := filepath.Join(root, "node_modules")
	info, err := os.Lstat(modules)
	if os.IsNotExist(err) {
		state.Status, state.Reason = "missing", "node_modules is missing; run xwing env refresh or pass --install"
		return state
	}
	if err != nil {
		state.Status, state.Reason = "error", fmt.Sprintf("inspect node_modules: %v", err)
		return state
	}
	if info.Mode()&os.ModeSymlink != 0 {
		state.Status, state.Reason = "stale", "node_modules is a symlink; refresh will replace it with a real worktree-local install"
		return state
	}
	if !info.IsDir() {
		state.Status, state.Reason = "error", "node_modules exists but is not a directory"
		return state
	}
	inputs, err := dependencyToolInputs(root, digest, state)
	if err != nil {
		state.Status, state.Reason = inputErrorStatus(err), err.Error()
		return state
	}
	state.CachePath = inputs.cachePath
	if state.InstallKey == "" {
		state.Status, state.Reason = "stale", "node_modules has no recorded lockfile and tool identity; run xwing env repair"
		return state
	}
	if state.LockfileDigest != inputs.digest {
		state.Status, state.Reason = "stale", "lockfile changed; run xwing env repair"
		return state
	}
	if state.Identity != inputs.identity {
		state.Status, state.Reason = "stale", fmt.Sprintf("runtime or package manager changed from %s to %s; run xwing env repair", state.Identity, inputs.identity)
		return state
	}
	if state.InstallKey != inputs.installKey {
		state.Status, state.Reason = "stale", "install identity changed; run xwing env repair"
		return state
	}
	state.Status, state.Reason = "ready", ""
	return state
}

func inspectDependencies(repo RepositoryState) RepositoryState {
	for i := range repo.Dependencies {
		repo.Dependencies[i] = inspectDependency(repo.Path, repo.Dependencies[i])
	}
	return repo
}

func dependencyWarnings(states []DependencyState, includeMissing bool) []string {
	var warnings []string
	for _, state := range states {
		if state.Status == "ready" || (!includeMissing && state.Status == "missing") {
			continue
		}
		warnings = append(warnings, fmt.Sprintf("dependencies %s: %s: %s", state.Path, state.Status, state.Reason))
	}
	return warnings
}

// refreshDependencies materializes every declared dependency root. The manager's
// cache or store is shared according to its own configuration, while node_modules
// stays a real directory inside the worktree for Turbopack.
func refreshDependencies(repo *RepositoryState) error {
	var failures []string
	for i := range repo.Dependencies {
		state := inspectDependency(repo.Path, repo.Dependencies[i])
		if state.Status == "ready" {
			repo.Dependencies[i] = state
			continue
		}
		inputs, err := dependencyInputState(repo.Path, state)
		if err != nil {
			state.Status, state.Reason = inputErrorStatus(err), err.Error()
			repo.Dependencies[i] = state
			failures = append(failures, fmt.Sprintf("%s: %v", state.Path, err))
			continue
		}
		if err := installDependency(state, inputs); err != nil {
			state.Status, state.Reason = "error", err.Error()
			repo.Dependencies[i] = state
			failures = append(failures, fmt.Sprintf("%s: %v", state.Path, err))
			continue
		}
		// safety: lifecycle scripts may rewrite the lockfile, so record the inputs that exist after
		// npm exits rather than persisting an immediately stale receipt.
		inputs, err = dependencyInputState(repo.Path, state)
		if err != nil {
			state.Status, state.Reason = inputErrorStatus(err), "dependency inputs changed during "+state.Manager+" install: "+err.Error()
			repo.Dependencies[i] = state
			failures = append(failures, fmt.Sprintf("%s: %s", state.Path, state.Reason))
			continue
		}
		state.Status, state.Reason = "ready", ""
		state.LockfileDigest, state.Identity = inputs.digest, inputs.identity
		state.InstallKey, state.CachePath = inputs.installKey, inputs.cachePath
		state.InstalledAt = time.Now().UTC().Format(time.RFC3339)
		state = inspectDependency(repo.Path, state)
		if state.Status != "ready" {
			state.Status = "error"
			state.Reason = state.Manager + " install completed but dependency state did not validate: " + state.Reason
			failures = append(failures, fmt.Sprintf("%s: %s", state.Path, state.Reason))
		}
		repo.Dependencies[i] = state
	}
	if len(failures) > 0 {
		return fmt.Errorf("dependency setup failed: %s", strings.Join(failures, "; "))
	}
	return nil
}

// refreshDependenciesAndInspect keeps Git facts synchronized with package-manager
// side effects: lifecycle scripts can write outside node_modules, while refresh
// result/reason describe the separate remote reconciliation and must survive this
// inspection.
func refreshDependenciesAndInspect(repo *RepositoryState) error {
	if len(repo.Dependencies) == 0 {
		return nil
	}
	err := refreshDependencies(repo)
	refreshResult, refreshReason := repo.RefreshResult, repo.RefreshReason
	*repo = inspectRepository(*repo)
	repo.RefreshResult, repo.RefreshReason = refreshResult, refreshReason
	return err
}

// clearForeignInstall removes a node_modules another manager installed. A manager
// installs over such a tree rather than replacing it, which leaves the previous
// manager's copy of every package on disk and its layout in the way.
func clearForeignInstall(modules string, adapter packageManager) error {
	if _, err := os.Stat(filepath.Join(modules, adapter.layoutMarker)); err == nil {
		return nil
	}
	foreign := false
	for name, other := range packageManagers {
		if name == "" || other.layoutMarker == adapter.layoutMarker {
			continue
		}
		if _, err := os.Stat(filepath.Join(modules, other.layoutMarker)); err == nil {
			foreign = true
			break
		}
	}
	if !foreign {
		return nil
	}
	if err := os.RemoveAll(modules); err != nil {
		return fmt.Errorf("replace the dependency tree a different manager installed: %w", err)
	}
	return nil
}

func installDependency(state DependencyState, inputs dependencyInputs) error {
	modules := filepath.Join(inputs.root, "node_modules")
	if info, err := os.Lstat(modules); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			// safety: unlink only the entry; never follow or recursively remove its target.
			if err := os.Remove(modules); err != nil {
				return fmt.Errorf("replace node_modules symlink: %w", err)
			}
		} else if !info.IsDir() {
			return fmt.Errorf("node_modules exists but is not a directory; remove it before refresh")
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("inspect node_modules: %w", err)
	}
	adapter, ok := packageManagers[state.Manager]
	if !ok {
		return fmt.Errorf("manager %q has no adapter", state.Manager)
	}
	if err := clearForeignInstall(modules, adapter); err != nil {
		return err
	}
	manager, err := exec.LookPath(state.Manager)
	if err != nil {
		return fmt.Errorf("manager %q unavailable: %w", state.Manager, err)
	}
	command := exec.Command(manager, adapter.installArgs...)
	command.Dir = inputs.root
	out, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(out))
		if len(message) > 4096 {
			message = message[len(message)-4096:]
		}
		return fmt.Errorf("%s %s: %w: %s", state.Manager, adapter.installArgs[0], err, message)
	}
	info, err := os.Lstat(modules)
	if os.IsNotExist(err) {
		if err := os.Mkdir(modules, 0o755); err != nil && !os.IsExist(err) {
			return fmt.Errorf("create empty worktree-local node_modules after %s ci: %w", state.Manager, err)
		}
		info, err = os.Lstat(modules)
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s %s completed without creating a real node_modules directory", state.Manager, adapter.installArgs[0])
	}
	return nil
}
