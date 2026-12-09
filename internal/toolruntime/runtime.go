// Package toolruntime binds a worktree build to private application state.
// It separates configuration and process ownership, not host resources.
package toolruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

// Spec names an immutable build and a persistent, tool-specific runtime root.
// Bin contains this build's private child-command binaries, never global installs.
// WorkDir selects the caller's project; an empty value defaults to Source.
// SharedCache holds content-keyed caches that every candidate reuses, apart
// from the host user's own caches.
type Spec struct {
	RuntimeContract int

	Tool, Profile, SessionID, SessionRoot, RuntimeRoot, Source, Binary, Bin string
	WorkDir, SharedCache                                                    string
}

// Description exposes the paths and limits applied on every invocation.
type Description struct {
	Protection         string           `json:"protection,omitempty"`
	OwnerProblem       string           `json:"owner_problem,omitempty"`
	Supported          bool             `json:"supported"`
	Activity           string           `json:"activity"`
	InvocationPID      int              `json:"invocation_pid,omitempty"`
	InvocationBinary   string           `json:"invocation_binary,omitempty"`
	Profile            string           `json:"profile"`
	Home               string           `json:"home"`
	Config             string           `json:"config"`
	State              string           `json:"state"`
	Cache              string           `json:"cache"`
	ToolHome           string           `json:"tool_home"`
	Database           string           `json:"database,omitempty"`
	DaemonBinary       string           `json:"daemon_binary,omitempty"`
	DaemonHostLauncher string           `json:"daemon_host_launcher,omitempty"`
	DaemonSocket       string           `json:"daemon_socket,omitempty"`
	DaemonPID          int              `json:"daemon_pid,omitempty"`
	Dashboard          *DashboardStatus `json:"dashboard,omitempty"`
	GoBinary           string           `json:"go_binary,omitempty"`
	GoCache            string           `json:"go_cache,omitempty"`
	GoModuleCache      string           `json:"go_module_cache,omitempty"`
	GoUnavailable      string           `json:"go_unavailable,omitempty"`
	ProcessScope       string           `json:"process_scope"`
	Shared             []string         `json:"shared"`
	Unsupported        []string         `json:"unsupported"`
}

func validateSpec(s Spec) error {
	if s.Profile != "build-only" && !knownRuntimeProfile(s.Tool, s.Profile) {
		return fmt.Errorf("unsupported runtime profile %q for %q; add a tested product runtime contract", s.Profile, s.Tool)
	}
	for name, path := range map[string]string{"session root": s.SessionRoot, "runtime root": s.RuntimeRoot, "source": s.Source, "binary": s.Binary, "child bin": s.Bin, "shared cache": s.SharedCache} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == string(filepath.Separator) {
			return fmt.Errorf("%s must be a clean absolute path: %q", name, path)
		}
	}
	if rel, err := filepath.Rel(s.SessionRoot, s.Source); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("candidate source must belong to its Xwing session")
	}
	if s.WorkDir != "" {
		if !filepath.IsAbs(s.WorkDir) || filepath.Clean(s.WorkDir) != s.WorkDir {
			return errors.New("candidate working directory must be a clean absolute path")
		}
		info, err := os.Stat(s.WorkDir)
		if err != nil {
			return fmt.Errorf("candidate working directory: %w", err)
		}
		if !info.IsDir() {
			return fmt.Errorf("candidate working directory is not a directory: %s", s.WorkDir)
		}
	}
	if err := noSymlink(s.RuntimeRoot); err != nil {
		return err
	}
	return nil
}

// Describe validates a runtime specification without creating files.
func Describe(s Spec) (Description, error) {
	if err := validateSpec(s); err != nil {
		return Description{}, err
	}
	if s.Profile == "build-only" {
		return Description{Profile: s.Profile, ProcessScope: "unconfigured", Unsupported: []string{"runtime execution: this project declares a build contract only"}}, nil
	}
	d := Description{Profile: s.Profile, Home: filepath.Join(s.RuntimeRoot, "home"), Config: filepath.Join(s.RuntimeRoot, "config"), State: filepath.Join(s.RuntimeRoot, "state"), Cache: filepath.Join(s.RuntimeRoot, "cache"), ProcessScope: "protected foreground descendants", Shared: []string{"host filesystem", "network", "CPU and memory", "explicit GOCACHE and GOMODCACHE"}, Unsupported: []string{"global install/update", "host services and timers", "inherited credentials"}}
	d.Supported = true
	d.Protection = "linux-owner"
	if runtime.GOOS != "linux" {
		d.Supported = false
		d.Protection = "unsupported"
		d.Unsupported = append(d.Unsupported, "protected candidate execution requires Linux")
	}
	if s.RuntimeContract != 0 && s.RuntimeContract != processowner.ContractVersion {
		d.Supported = false
		d.Protection = "refresh_required"
		d.Unsupported = append(d.Unsupported, "legacy candidate runtime requires refresh")
	}
	d.Activity, d.InvocationPID, d.InvocationBinary = inspectInvocation(s)
	ownerActivity, ownerProblem := inspectOwnerActivity(s)
	if ownerActivity != "" {
		d.Activity = ownerActivity
		d.OwnerProblem = ownerProblem
	}
	d.ToolHome = filepath.Join(d.Home, "."+s.Tool)
	for _, c := range sharedCaches(s, d) {
		d.Shared = append(d.Shared, c.name+" "+c.target)
	}
	if s.Tool == "bitwing" {
		d.Database = filepath.Join(d.ToolHome, "ledger.db")
	} else {
		d.ProcessScope = "protected foreground descendants and owned dashboard service"
		d.Shared = append(d.Shared, "user service-manager session")
		d.DaemonBinary = s.Binary
		d.DaemonPID = ownedDaemonPID(s)
		d.DaemonHostLauncher = filepath.Join(s.Bin, s.Tool)
		sum := sha256.Sum256([]byte(d.ToolHome))
		base := "/tmp"
		if runtime.GOOS == "windows" {
			base = os.TempDir()
		}
		d.DaemonSocket = filepath.Join(base, fmt.Sprintf("sparkwing-%d-%x", max(0, os.Getuid()), sum[:6]), "d.sock")
		d.Unsupported = append(d.Unsupported, "detached runs", "cluster services", "remote profiles")
		dashboard := describeDashboard(s)
		d.Dashboard = &dashboard
		if dashboard.State == "running" {
			d.DaemonPID = dashboard.DaemonPID
		}

	}
	return d, nil
}

// ExecutionSupported reports whether the tool has a runnable profile contract.
func knownRuntimeProfile(tool, profile string) bool {
	return tool == profile && (profile == "bitwing" || profile == "sparkwing")
}

func ExecutionSupported(tool, profile string) bool {
	return runtime.GOOS == "linux" && knownRuntimeProfile(tool, profile)
}

func workingDir(s Spec) string {
	if s.WorkDir != "" {
		return s.WorkDir
	}
	return s.Source
}

func noSymlink(path string) error {
	for p := path; p != filepath.Dir(p); p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if runtime.GOOS == "darwin" && (p == "/tmp" || p == "/var") {
				resolved, err := filepath.EvalSymlinks(p)
				if err == nil && resolved == "/private"+p {
					continue
				}
			}
			return fmt.Errorf("runtime path contains a symlink: %s", p)
		}
	}
	return nil
}

// Prepare creates private directories and returns a fresh child environment.
// Sparkwing also inherits the user service-manager session for its local runner.
func Prepare(s Spec) ([]string, error) {
	if s.Profile == "build-only" {
		return nil, errors.New("candidate declares build-only support; add a tested runtime profile before executing it through Xwing")
	}
	d, err := Describe(s)
	if err != nil {
		return nil, err
	}
	if s.Tool == "sparkwing" {
		goEnv, err := discoverGo(workingDir(s))
		if err == nil {
			d.GoBinary = filepath.Join(goEnv.Root, "bin", "go")
			d.GoCache = goEnv.Cache
			d.GoModuleCache = goEnv.Modules
		}
	}
	gateIndex, err := validatedGateIndex(s)
	if err != nil {
		return nil, err
	}
	for _, p := range []string{s.RuntimeRoot, d.Home, d.Config, d.State, d.Cache, d.ToolHome, filepath.Join(s.RuntimeRoot, "tmp"), filepath.Join(s.RuntimeRoot, "run")} {
		if err := noSymlink(p); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(p, 0o700); err != nil {
			return nil, err
		}
		if err := os.Chmod(p, 0o700); err != nil {
			return nil, err
		}
	}
	for _, c := range sharedCaches(s, d) {
		if err := shareCache(c.link, c.target, false); err != nil {
			return nil, err
		}
	}
	for _, p := range []string{d.Database, filepath.Join(d.ToolHome, "config.yaml"), filepath.Join(d.ToolHome, "wingd")} {
		if p != "" {
			if err := noSymlink(p); err != nil {
				return nil, err
			}
		}
	}
	values := map[string]string{}
	if gateIndex != "" {
		values[gateIndexEnv] = gateIndex
	}
	for _, key := range []string{"TERM", "COLORTERM", "NO_COLOR", "CLICOLOR", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "GOCACHE", "GOMODCACHE"} {
		if value, ok := os.LookupEnv(key); ok {
			values[key] = value
		}
	}
	path := []string{s.Bin}
	if d.GoBinary != "" {
		path = append(path, filepath.Dir(d.GoBinary))
		values["GOROOT"] = filepath.Dir(filepath.Dir(d.GoBinary))
		values["GOCACHE"] = d.GoCache
		values["GOMODCACHE"] = d.GoModuleCache
	}
	for _, p := range filepath.SplitList(os.Getenv("PATH")) {
		if filepath.IsAbs(p) {
			path = append(path, p)
		}
	}
	values["PATH"] = strings.Join(path, string(os.PathListSeparator))
	values["HOME"] = d.Home
	values["XDG_CONFIG_HOME"] = d.Config
	values["XDG_STATE_HOME"] = d.State
	values["XDG_CACHE_HOME"] = d.Cache
	values["XDG_DATA_HOME"] = filepath.Join(d.Home, ".local", "share")
	values["XDG_RUNTIME_DIR"] = filepath.Join(s.RuntimeRoot, "run")
	values["TMPDIR"] = filepath.Join(s.RuntimeRoot, "tmp")
	values["GOENV"] = "off"
	values["GOWORK"] = "off"
	values["XWING_CANDIDATE_SESSION"] = s.SessionID
	if s.Tool == "bitwing" {
		values["BITWING_DB"] = d.Database
		values["BITWING_REMOTE"] = "off"
		values["BITWING_AGENT"] = "xwing-candidate"
	} else {
		// safety: the runner needs the user manager while product homes stay private.
		for _, key := range []string{"DBUS_SESSION_BUS_ADDRESS", "XDG_RUNTIME_DIR"} {
			if value := os.Getenv(key); value != "" {
				values[key] = value
			}
		}
		values["SPARKWING_HOME"] = d.ToolHome
		values["SPARKWING_WINGD_BIN"] = d.DaemonHostLauncher
		values["SPARKWING_LOCAL_ONLY"] = "1"
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+values[k])
	}
	return out, nil
}

type goEnvironment struct {
	Root    string `json:"GOROOT"`
	Cache   string `json:"GOCACHE"`
	Modules string `json:"GOMODCACHE"`
}

func discoverGo(source string) (goEnvironment, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "-json", "GOROOT", "GOCACHE", "GOMODCACHE")
	cmd.Dir = source
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		switch key {
		case "GOWORK", "GOENV", "GOTOOLCHAIN", "GOFLAGS":
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "GOWORK=off", "GOENV=off", "GOTOOLCHAIN=local", "GOFLAGS=")
	out, err := cmd.Output()
	if err != nil {
		return goEnvironment{}, fmt.Errorf("resolve host Go toolchain and caches: %w", err)
	}
	var env goEnvironment
	if err := json.Unmarshal(out, &env); err != nil {
		return env, err
	}
	if !filepath.IsAbs(env.Root) || !filepath.IsAbs(env.Cache) || !filepath.IsAbs(env.Modules) {
		return env, errors.New("host Go toolchain/cache paths are not absolute")
	}
	return env, nil
}

// ValidateArgs rejects operations that can replace runtime identity or manage
// services outside an invocation. Pipeline code still has ordinary host access.
func ValidateArgs(s Spec, args []string) error {
	if s.Profile == "build-only" {
		return errors.New("candidate declares build-only support; inspect the build with xwing tool list or resolve; runtime execution is unconfigured")
	}
	if err := validateOutput(args); err != nil {
		return err
	}
	if err := validateSpec(s); err != nil {
		return err
	}
	deny := func(operation string) error {
		return fmt.Errorf("%s is unsupported in the %s candidate runtime; use xwing tool install to rebuild, and foreground local commands to test", operation, s.Profile)
	}
	if len(args) == 0 {
		return nil
	}
	words, err := commandWords(s.Tool, args)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return nil
	}
	command := words[0]
	if s.Tool == "sparkwing" && command == "serve" {
		_, err := parseDashboardArgs(args)
		return err
	}
	// safety: a root flag's operand is a value, so a "--" there is not the
	// separator and options after it still reach the checks below.
	start := commandIndex(s.Tool, args)
	for i, a := range args {
		if a == "--" && start >= 0 && i >= start {
			break
		}
		name, value, hasValue := strings.Cut(a, "=")
		if name == "--route" || name == "--sw-route" {
			if !hasValue && i+1 < len(args) {
				value = args[i+1]
			}
			if value == "cloud" || value == "burst" {
				return deny(name + " " + value)
			}
		}
		switch name {
		case "--home", "--db", "--config", "--detach", "--sw-isolated-home", "--sw-detached", "--sw-fleet", "--sw-secrets", "--sw-mode", "--profile", "--sw-profile", "--backup-upload-command", "--backup-download-command":
			return deny(name)
		}
	}
	if command == "update" || command == "serve" {
		return deny(command)
	}
	if s.Tool == "bitwing" {
		if command == "init" || command == "remote" || command == "switch" {
			return deny(command)
		}
		if command == "backup" && len(words) > 1 && (words[1] == "schedule" || words[1] == "pull") {
			return deny("backup " + words[1])
		}
		if command == "tools" && len(words) > 2 && words[1] == "ports" && words[2] == "kill" {
			return deny("tools ports kill")
		}
		if command == "chore" && len(words) > 2 && words[1] == "scheduler" && (words[2] == "adapter" || words[2] == "invoke") {
			return deny("chore scheduler " + words[2])
		}
	} else {
		switch command {
		case "wingd", "cluster", "fleet", "handle-trigger", "__runs-consume", "crons", "configure", "secrets":
			return deny(command)
		}
		if command == "cloud" && len(words) > 1 && (words[1] == "connect" || words[1] == "disconnect") {
			return deny("cloud " + words[1])
		}
		if command == "repos" && len(words) > 1 && (words[1] == "add" || words[1] == "delete" || words[1] == "remove" || words[1] == "prune" || words[1] == "update") {
			return deny("repos " + words[1])
		}
		if command == "pipeline" && len(words) > 1 && (words[1] == "hooks" || words[1] == "trigger") {
			return deny("pipeline " + words[1])
		}
		if command == "daemon" && len(words) > 1 && words[1] != "status" {
			return deny("daemon " + words[1])
		}
		if command == "runs" && len(words) > 1 && words[1] == "consumer" {
			return deny("runs consumer")
		}
	}
	return nil
}

func validateOutput(args []string) error {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		value := ""
		found := false
		switch {
		case a == "--output" || a == "-o":
			found = true
			i++
			if i < len(args) {
				value = args[i]
			}
		case strings.HasPrefix(a, "--output="):
			found = true
			value = strings.TrimPrefix(a, "--output=")
		case strings.HasPrefix(a, "-o") && !strings.HasPrefix(a, "--"):
			found = true
			value = strings.TrimPrefix(a, "-o")
			value = strings.TrimPrefix(value, "=")
		}
		if found && value != "pretty" && value != "json" && value != "plain" {
			return fmt.Errorf("invalid candidate output %q; expected pretty, json, or plain", value)
		}
	}
	return nil
}

func commandWords(tool string, args []string) ([]string, error) {
	if len(args) > 0 && (args[0] == "--version" || args[0] == "-V") {
		return []string{"version"}, nil
	}
	start := commandIndex(tool, args)
	if start < 0 {
		return nil, nil
	}
	var words []string
	for i := start; i < len(args); i++ {
		a := args[i]
		// safety: an option's operand is not a command word, or an option
		// between the noun and the verb would hide the verb from the refusals.
		if a == "--output" || a == "-o" || tool == "sparkwing" && (a == "-C" || a == "--checkout" || a == "--profile") {
			i++
			continue
		}
		if a == "--" || a == "--help" || a == "-h" || strings.HasPrefix(a, "--output=") || (strings.HasPrefix(a, "-o") && !strings.HasPrefix(a, "--")) {
			continue
		}
		if strings.HasPrefix(a, "-") {
			if len(words) == 0 {
				return nil, fmt.Errorf("put the candidate command before its options: %s", a)
			}
			continue
		}
		words = append(words, a)
	}
	return words, nil
}

// commandIndex returns the index of the verb after the root flags the tool
// accepts in front of it, or -1 when nothing follows them. Only sparkwing
// takes -C and --profile there; skipping them for another tool would treat
// its next word as an operand and hide the verb.
func commandIndex(tool string, args []string) int {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--output" || a == "-o":
			i++
		case strings.HasPrefix(a, "--output=") || (strings.HasPrefix(a, "-o") && !strings.HasPrefix(a, "--")):
		case tool == "sparkwing" && (a == "-C" || a == "--profile"):
			i++
		case tool == "sparkwing" && (strings.HasPrefix(a, "-C") || strings.HasPrefix(a, "--profile=")):
		default:
			return i
		}
	}
	return -1
}

// Run executes a candidate with private state and cleans up its foreground
// descendants. Invocations serialize within one runtime home.
func Run(ctx context.Context, s Spec, args []string, stdin io.Reader, stdout, stderr io.Writer) (retErr error) {
	if err := ValidateArgs(s, args); err != nil {
		return err
	}
	if err := noSymlink(s.Binary); err != nil {
		return err
	}
	info, err := os.Stat(s.Binary)
	if err != nil {
		return fmt.Errorf("candidate binary: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("candidate binary is not an executable regular file: %s", s.Binary)
	}
	child := filepath.Join(s.Bin, s.Tool)
	if err := noSymlink(child); err != nil {
		return err
	}
	childInfo, err := os.Stat(child)
	if err != nil || !childInfo.Mode().IsRegular() || childInfo.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("private candidate child launcher is missing or unusable: %s; reinstall with xwing tool install", child)
	}
	var lease invocationLease
	var nested bool
	lease, nested, err = inheritedLease(s)
	if err != nil {
		return err
	}
	if index := commandIndex(s.Tool, args); s.Tool == "sparkwing" && index >= 0 && args[index] == "serve" {
		if nested {
			return errors.New("candidate dashboard lifecycle must run outside a foreground invocation")
		}
		return runDashboard(ctx, s, args, stdout, stderr)
	}
	if s.RuntimeContract != processowner.ContractVersion {
		return errors.New("candidate runtime requires protected contract2; refresh with xwing tool install")
	}
	if err := processowner.Supported(); err != nil {
		return err
	}
	env, err := Prepare(s)
	if err != nil {
		return err
	}
	if !nested {
		unlock, err := lockRuntime(ctx, s.RuntimeRoot)
		if err != nil {
			return err
		}
		defer unlock()
		if err = checkActiveOwners(s, false); err != nil {
			return err
		}

		if s.Tool == "sparkwing" && needsDaemon(args) {
			stop, done, err := startDaemon(ctx, s, env)
			if err != nil {
				return err
			}
			defer func() { retErr = errors.Join(retErr, stop()) }()
			var cancel context.CancelCauseFunc
			ctx, cancel = context.WithCancelCause(ctx)
			defer cancel(nil)
			go func() {
				select {
				case err := <-done:
					done <- err
					cancel(fmt.Errorf("owned candidate daemon exited during invocation: %w", nonNilExit(err)))
				case <-ctx.Done():
				}
			}()
		}
		var remove func()
		lease, remove, err = writeLease(s)
		if err != nil {
			return err
		}
		defer remove()
	}
	env = leaseEnvironment(env, s, lease)
	index := commandIndex(s.Tool, args)
	if s.Tool == "sparkwing" && index >= 0 && len(args) > index+1 && args[index] == "run" {
		bound := append([]string{}, args[:index+2]...)
		bound = append(bound, "--no-update")
		args = append(bound, args[index+2:]...)
	}
	cmd := exec.Command(s.Binary, args...)
	cmd.Dir = workingDir(s)
	cmd.Env = env
	cmd.Stdin = stdin
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = runForeground(ctx, s, cmd)
	if err != nil {
		return errors.Join(err, context.Cause(ctx))
	}
	return nil
}

func needsDaemon(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return false
		}
	}
	index := commandIndex("sparkwing", args)
	if index < 0 {
		return false
	}
	switch args[index] {
	case "run", "queue", "runs", "cache", "doctor":
		return true
	}
	return false
}

type daemonReport struct {
	State     string `json:"state"`
	PID       int    `json:"pid"`
	Version   string `json:"version"`
	Dashboard string `json:"dashboard"`
	URL       string `json:"url"`
}

func inspectDaemon(ctx context.Context, s Spec, env []string) (daemonReport, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.Command(s.Binary, "daemon", "status", "--output", "json")
	cmd.Dir = workingDir(s)
	cmd.Env = env
	var output bytes.Buffer
	cmd.Stdout = &output
	err := runForeground(ctx, s, cmd)
	if err != nil {
		return daemonReport{}, fmt.Errorf("inspect candidate daemon: %w", err)
	}
	out := output.Bytes()
	var report daemonReport
	if err := json.Unmarshal(out, &report); err != nil {
		return report, fmt.Errorf("read candidate daemon status: %w", err)
	}
	if report.State != "running" && report.State != "stopped" {
		return report, errors.New("candidate daemon status requires a running or stopped service state")
	}
	return report, nil
}

func startDaemon(ctx context.Context, s Spec, env []string) (func() error, chan error, error) {
	before, err := inspectDaemon(ctx, s, env)
	if err != nil {
		return nil, nil, err
	}
	if before.State == "running" {
		if stop, done, ok := borrowDashboardDaemon(ctx, s); ok {
			return stop, done, nil
		}
		return nil, nil, errors.New("private runtime already has an unmanaged daemon; stop its owner before retrying")
	}
	logPath := filepath.Join(s.RuntimeRoot, "daemon.log")
	if err := noSymlink(logPath); err != nil {
		return nil, nil, err
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.Command(s.Binary, "wingd", "run")
	cmd.Dir = workingDir(s)
	cmd.Env = env
	cmd.Stdout = log
	cmd.Stderr = log
	stop, done, info, err := startOwned(ctx, s, cmd)
	if err != nil {
		_ = log.Close()
		return nil, nil, err
	}
	remove, err := recordDaemon(s, info)
	if err != nil {
		return nil, nil, errors.Join(stop(), err, log.Close())
	}
	cleanup := func() error {
		err := stop()
		if err == nil {
			remove()
		}
		return errors.Join(err, log.Close())
	}
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			cleaned := settleOwner(s, info.Owner, err)
			if cleaned == nil {
				remove()
			}
			return nil, nil, errors.Join(cleaned, fmt.Errorf("candidate daemon exited before readiness (log %s): %w", logPath, nonNilExit(err)), log.Close())
		case <-ctx.Done():
			return nil, nil, errors.Join(cleanup(), ctx.Err())
		case <-deadline.C:
			return nil, nil, errors.Join(cleanup(), fmt.Errorf("candidate daemon readiness timed out; inspect %s", logPath))
		case <-tick.C:
			report, err := inspectDaemon(ctx, s, env)
			if err == nil && report.State == "running" {
				return cleanup, done, nil
			}
		}
	}
}

func nonNilExit(err error) error {
	if err == nil {
		return errors.New("exit status 0")
	}
	return err
}

// Stop stops an owned dashboard and refuses replacement during a foreground invocation.
// Other product PID files never authorize a signal. Once the runtime is verified
// idle, Stop links private caches to the shared ones and clears the scratch TMPDIR.
func Stop(s Spec) (retErr error) {
	if s.RuntimeContract < 2 {
		return retireLegacy(s)
	}
	if s.Profile == "build-only" {
		return errors.New("candidate declares build-only support; no runtime lifecycle is configured")
	}
	d, err := Describe(s)
	if err != nil {
		return err
	}
	if _, err := os.Stat(s.RuntimeRoot); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	unlock, err := lockRuntime(ctx, s.RuntimeRoot)
	if err != nil {
		return fmt.Errorf("candidate runtime is active; wait for its foreground invocation: %w", err)
	}
	defer unlock()
	defer func() {
		if retErr == nil {
			retErr = settleIdleRuntime(s, d)
		}
	}()
	if err = validateStoredOwnerIdentities(s); err != nil {
		return err
	}
	if err = checkActiveOwners(s, true); err != nil {
		return err
	}

	if err = removeCompletedDaemonRecord(s); err != nil {
		return err
	}
	if s.Tool != "sparkwing" {
		return nil
	}
	if err := stopDashboard(s); err != nil {
		return err
	}
	if ownedDaemonPID(s) != 0 {
		return errors.New("owned candidate daemon is still alive; wait for its invocation to stop")
	}
	if err := noSymlink(d.DaemonSocket); err != nil {
		return err
	}
	info, err := os.Lstat(d.DaemonSocket)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("candidate daemon endpoint is not a socket: %s", d.DaemonSocket)
	}
	connection, err := net.DialTimeout("unix", d.DaemonSocket, 200*time.Millisecond)
	if err == nil {
		_ = connection.Close()
		return fmt.Errorf("unmanaged candidate daemon remains on %s; its owner must stop it before replacement", d.DaemonSocket)
	}
	if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("inspect private daemon endpoint: %w", err)
	}
	return nil
}

type sharedCachePath struct{ name, link, target string }

func sharedCaches(s Spec, d Description) []sharedCachePath {
	caches := []sharedCachePath{{"Playwright browsers", filepath.Join(d.Cache, "ms-playwright"), filepath.Join(s.SharedCache, "ms-playwright")}}
	if s.Tool == "sparkwing" {
		caches = append(caches, sharedCachePath{"Sparkwing pipeline cache", filepath.Join(d.ToolHome, "cache", "pipelines"), filepath.Join(s.SharedCache, "sparkwing-pipelines")})
	}
	return caches
}

// shareCache links a private cache path to its shared directory. Only an idle
// runtime replaces an existing path, because Prepare runs before the runtime
// lock while an owned process may still use it. The shared directory is created
// first so a failure never leaves the private cache deleted.
func shareCache(link, target string, idle bool) error {
	for _, p := range []string{filepath.Dir(link), target} {
		if err := noSymlink(p); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(target, 0o700); err != nil {
		return fmt.Errorf("shared cache %s: %w", target, err)
	}
	info, err := os.Lstat(link)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return err
	case !idle:
		return nil
	case info.Mode()&os.ModeSymlink != 0:
		if dest, readErr := os.Readlink(link); readErr == nil && dest == target {
			return nil
		}
		if err = os.Remove(link); err != nil {
			return err
		}
	default:
		if err = os.RemoveAll(link); err != nil {
			return fmt.Errorf("replace private cache %s: %w", link, err)
		}
	}
	if err = os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		return err
	}
	if err = os.Symlink(target, link); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return nil
}

func settleIdleRuntime(s Spec, d Description) error {
	for _, c := range sharedCaches(s, d) {
		if err := shareCache(c.link, c.target, true); err != nil {
			return err
		}
	}
	scratch := filepath.Join(s.RuntimeRoot, "tmp")
	if err := noSymlink(scratch); err != nil {
		return err
	}
	if err := os.RemoveAll(scratch); err != nil {
		return fmt.Errorf("clear candidate scratch %s: %w", scratch, err)
	}
	return nil
}
