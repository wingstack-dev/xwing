package toolruntime

import (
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
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
	"gopkg.in/yaml.v3"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

// DashboardStatus identifies the candidate's private dashboard and admission process.
type DashboardStatus struct {
	State     string `json:"state"`
	PID       int    `json:"pid,omitempty"`
	DaemonPID int    `json:"daemon_pid,omitempty"`
	Binary    string `json:"binary,omitempty"`
	URL       string `json:"url,omitempty"`
	Log       string `json:"log"`
	Reason    string `json:"reason,omitempty"`
}

type dashboardReceipt struct {
	Daemon   processInfo `json:"daemon"`
	Address  string      `json:"address"`
	Version  string      `json:"version"`
	ReadOnly bool        `json:"read_only"`
}

type dashboardArgs struct {
	action, address, output     string
	readOnly, readOnlySet, help bool
	limit                       int
	follow                      bool
	limitSet, followSet         bool
	addressSet, outputSet       bool
}

func parseDashboardArgs(args []string) (dashboardArgs, error) {
	result := dashboardArgs{address: "127.0.0.1:0", limit: 40}
	var words []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		name, value, equal := strings.Cut(arg, "=")
		switch {
		case name == "--output" || name == "-o" || name == "--addr":
			if !equal {
				i++
				if i >= len(args) {
					return result, fmt.Errorf("%s needs a value", name)
				}
				value = args[i]
			}
			if name == "--addr" {
				result.address = value
				result.addressSet = true
			} else {
				result.output = value
				result.outputSet = true
			}
		case strings.HasPrefix(arg, "-o") && !strings.HasPrefix(arg, "--"):
			result.output = strings.TrimPrefix(strings.TrimPrefix(arg, "-o"), "=")
			result.outputSet = true
		case name == "--limit":
			if !equal {
				i++
				if i >= len(args) {
					return result, errors.New("--limit needs a value")
				}
				value = args[i]
			}
			n, err := strconv.Atoi(value)
			if err != nil || n < 0 || n > 10000 {
				return result, errors.New("--limit must be between 0 and 10000")
			}
			result.limit = n
			result.limitSet = true
		case name == "--follow" || name == "-f":
			result.follow = true
			result.followSet = true
			if equal {
				v, err := strconv.ParseBool(value)
				if err != nil {
					return result, err
				}
				result.follow = v
			}
		case arg == "--help" || arg == "-h":
			result.help = true
		case name == "--read-only":
			result.readOnly = true
			result.readOnlySet = true
			if equal {
				v, err := strconv.ParseBool(value)
				if err != nil {
					return result, err
				}
				result.readOnly = v
			}
		case strings.HasPrefix(arg, "-"):
			return result, fmt.Errorf("unsupported candidate serve option %s; use start, stop, restart, status, or logs", name)
		default:
			words = append(words, arg)
		}
	}
	if len(words) == 1 && words[0] == "serve" {
		result.help = true
	} else if len(words) == 2 && words[0] == "serve" {
		result.action = words[1]
	} else {
		return result, errors.New("usage: serve start [--addr loopback:port] [--read-only] | stop | restart | status | logs")
	}
	if result.action != "" && result.action != "start" && result.action != "status" && result.action != "stop" && result.action != "restart" && result.action != "logs" {
		return result, fmt.Errorf("unsupported candidate dashboard action %q", result.action)
	}
	if result.outputSet && result.output != "json" && result.output != "pretty" && result.output != "plain" {
		return result, errors.New("serve output must be json, pretty, or plain")
	}
	if result.action != "start" && result.action != "restart" && (result.addressSet || result.readOnlySet) {
		return result, errors.New("--addr and --read-only apply to serve start/restart")
	}
	if result.action != "logs" && (result.limitSet || result.followSet) {
		return result, errors.New("--limit and --follow apply to serve logs")
	}
	if err := validateDashboardAddress(result.address); err != nil {
		return result, err
	}
	return result, nil
}

func dashboardOutput(explicit string, terminal bool) string {
	if explicit != "" {
		return explicit
	}
	if terminal {
		return "pretty"
	}
	return "json"
}

func validateDashboardAddress(address string) error {
	host, port, err := net.SplitHostPort(address)
	ip := net.ParseIP(host)
	n, portErr := strconv.Atoi(port)
	if err != nil || ip == nil || !ip.IsLoopback() || portErr != nil || n < 0 || n > 65535 {
		return errors.New("candidate dashboard address must be a loopback IP and port, for example 127.0.0.1:0")
	}
	return nil
}

func dashboardPath(s Spec) string { return filepath.Join(s.RuntimeRoot, "dashboard.json") }

func readDashboard(s Spec) (dashboardReceipt, error) {
	var r dashboardReceipt
	path := dashboardPath(s)
	if err := noSymlink(path); err != nil {
		return r, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return r, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return r, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > 8192 {
		return r, errors.New("candidate dashboard receipt must be a private regular file")
	}
	decoder := json.NewDecoder(io.LimitReader(f, 8192))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return r, err
	}
	if r.Daemon.Binary != s.Binary || r.Daemon.PID <= 0 || r.Daemon.Birth == "" {
		return r, errors.New("candidate dashboard receipt does not match this generation")
	}
	for _, info := range []processInfo{r.Daemon} {
		if err := validateProcessOwner(s, info); err != nil {
			return r, err
		}
	}
	if err := validateDashboardAddress(r.Address); err != nil {
		return r, err
	}
	return r, nil
}

func writeDashboard(s Spec, r dashboardReceipt) error {
	if err := noSymlink(dashboardPath(s)); err != nil {
		return err
	}
	file, err := os.CreateTemp(s.RuntimeRoot, ".dashboard-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	err = json.NewEncoder(file).Encode(r)
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(file.Name(), dashboardPath(s))
}

func describeDashboard(s Spec) DashboardStatus {
	result := DashboardStatus{State: "stopped", Log: filepath.Join(s.RuntimeRoot, "dashboard.log")}
	r, err := readDashboard(s)
	if errors.Is(err, os.ErrNotExist) {
		owners, ownerErr := readActiveOwners(s)
		if ownerErr != nil {
			result.State = "unknown"
			result.Reason = ownerErr.Error()
			return result
		}
		for _, entry := range owners {
			if !strings.HasPrefix(entry.Role, "service-") {
				continue
			}
			status, e := inspectReference(s, entry.Reference)
			if e != nil || !status.Complete {
				result.State = "unknown"
				result.Reason = "protected service ownership remains without a dashboard receipt"
				return result
			}
		}
		if unmanaged := checkUnmanagedDashboard(s); unmanaged != nil {
			result.State = "unknown"
			result.Reason = unmanaged.Error()
		}
		return result
	}
	if err != nil {
		result.State = "unknown"
		result.Reason = err.Error()
		return result
	}
	result.Binary = s.Binary
	result.URL = "http://" + r.Address
	alive, err := ownedServiceAlive(r.Daemon)
	if err != nil {
		result.State, result.Reason = "unknown", err.Error()
		return result
	}
	if alive {
		result.PID, result.DaemonPID = r.Daemon.PID, r.Daemon.PID
		result.State = "running"
	}
	return result
}

func runDashboard(ctx context.Context, s Spec, args []string, stdout, stderr io.Writer) error {
	options, err := parseDashboardArgs(args)
	if err != nil {
		return err
	}
	terminal := false
	if file, ok := stdout.(*os.File); ok {
		terminal = term.IsTerminal(int(file.Fd()))
	}
	options.output = dashboardOutput(options.output, terminal)
	if options.help {
		text := "Candidate serve: start [--addr 127.0.0.1:0] [--read-only], stop, restart, status, logs [--limit 40] [--follow]. Start preserves a running dashboard; restart replaces it. State and processes are private."
		if options.output == "json" {
			return json.NewEncoder(stdout).Encode(map[string]string{"kind": "help", "text": text})
		}
		_, err = fmt.Fprintln(stdout, text)
		return err
	}
	if options.action == "logs" {
		return dashboardLogs(ctx, s, options, stdout)
	}
	if options.action == "status" {
		return renderDashboardResult(s, options.action, "observed", stdout, stderr, options.output, nil)
	}
	if _, err := os.Stat(s.RuntimeRoot); errors.Is(err, os.ErrNotExist) && options.action == "stop" {
		return renderDashboardResult(s, "stop", "already_stopped", stdout, stderr, options.output, nil)
	}
	if s.RuntimeContract != processowner.ContractVersion {
		return errors.New("candidate service requires protected contract2; refresh with xwing tool install")
	}
	if err := processowner.Supported(); err != nil {
		return err
	}
	if err := noSymlink(s.RuntimeRoot); err != nil {
		return err
	}
	if err := os.MkdirAll(s.RuntimeRoot, 0o700); err != nil {
		return err
	}
	unlock, err := lockRuntime(ctx, s.RuntimeRoot)
	if err != nil {
		return err
	}
	defer unlock()
	before := describeDashboard(s)
	if options.action == "stop" || options.action == "restart" {
		if err := validateStoredOwnerIdentities(s); err != nil {
			return renderDashboardResult(s, options.action, "unverified", stdout, stderr, options.output, err)
		}
	}

	if err := checkActiveOwners(s, options.action == "stop" || options.action == "restart"); err != nil {
		return renderDashboardResult(s, options.action, "unverified", stdout, stderr, options.output, err)
	}
	if before.State == "unknown" {
		before = describeDashboard(s)
	}

	if before.State == "unknown" {
		return renderDashboardResult(s, options.action, "unverified", stdout, stderr, options.output, errors.New(before.Reason))
	}
	if options.action == "start" && before.PID != 0 {
		return renderDashboardResult(s, "start", "already_running", stdout, stderr, options.output, nil)
	}
	outcome := "started"
	if options.action == "stop" {
		outcome = "stopped"
		if before.State == "stopped" {
			outcome = "already_stopped"
		}
		err = stopDashboard(s)
	} else {
		if options.action == "start" && before.State != "stopped" {
			return renderDashboardResult(s, "start", "unverified", stdout, stderr, options.output, errors.New("private runtime is partially running; use serve restart for replacement"))
		}
		if options.action == "restart" {
			outcome = "restarted"
			if receipt, readErr := readDashboard(s); readErr == nil {
				if !options.addressSet {
					options.address = receipt.Address
				}
				if !options.readOnlySet {
					options.readOnly = receipt.ReadOnly
				}
			} else if !errors.Is(readErr, os.ErrNotExist) {
				return renderDashboardResult(s, "restart", "unverified", stdout, stderr, options.output, readErr)
			}
			err = stopDashboard(s)
		}
		if err == nil {
			var environment []string
			environment, err = Prepare(s)
			if err == nil {
				err = startDashboard(ctx, s, options, environment)
			}
		}
	}
	if err != nil {
		outcome = "failed"
	}
	return renderDashboardResult(s, options.action, outcome, stdout, stderr, options.output, err)
}

func startDashboard(ctx context.Context, s Spec, options dashboardArgs, env []string) (retErr error) {
	report := describeDashboard(s)
	if report.State == "unknown" {
		return errors.New(report.Reason)
	}
	if report.PID != 0 {
		return nil
	}
	if report.State != "stopped" {
		return errors.New("private runtime is partially running; use serve restart")
	}

	if err := stopDashboard(s); err != nil {
		return err
	}
	before, err := inspectDaemon(ctx, s, env)
	if err != nil {
		return err
	}
	if before.State == "running" {
		return errors.New("private runtime already has an unmanaged daemon")
	}
	// safety: the controller cannot inherit a listener; readiness checks its PID before accepting the released port.
	listener, err := net.Listen("tcp", options.address)
	if err != nil {
		return fmt.Errorf("candidate dashboard address: %w", err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(s.Binary))
	receipt := dashboardReceipt{Address: address, Version: fmt.Sprintf("xwing-%x", sum[:12]), ReadOnly: options.readOnly}
	home := filepath.Join(s.RuntimeRoot, "home", ".sparkwing")
	if err := configureDashboard(s, address, options.readOnly); err != nil {
		return err
	}
	daemon, err := launchService(ctx, s, env, filepath.Join(s.RuntimeRoot, "dashboard.log"), "wingd", "run", "--home", home, "--version", receipt.Version)
	if err != nil {
		return err
	}
	receipt.Daemon = daemon
	defer func() {
		if retErr != nil {
			cleanupErr := checkActiveOwners(s, true)
			for _, info := range []processInfo{receipt.Daemon} {
				if info.controller != nil {
					info.controller.Close()
				}
			}
			retErr = errors.Join(retErr, cleanupErr)
			if cleanupErr == nil {
				_ = os.Remove(dashboardPath(s))
			} else {
				retErr = errors.Join(retErr, writeDashboard(s, receipt))
			}
		}
	}()
	if err := writeDashboard(s, receipt); err != nil {
		return err
	}
	if err := detachService(ctx, &receipt.Daemon); err != nil {
		return err
	}

	if err := waitDashboardProcess(ctx, receipt.Daemon, func() bool { return dashboardReady(s, receipt) }); err != nil {
		return fmt.Errorf("candidate dashboard controller failed (log %s): %w", filepath.Join(s.RuntimeRoot, "dashboard.log"), err)
	}

	return nil
}

func launchService(ctx context.Context, s Spec, env []string, logPath string, args ...string) (processInfo, error) {
	if err := noSymlink(logPath); err != nil {
		return processInfo{}, err
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return processInfo{}, err
	}
	defer log.Close()
	stat, err := log.Stat()
	if err != nil {
		return processInfo{}, err
	}
	if !stat.Mode().IsRegular() {
		return processInfo{}, errors.New("candidate service log is not a regular file")
	}
	cmd := exec.Command(s.Binary, args...)
	cmd.Dir = workingDir(s)
	cmd.Env = env
	cmd.Stdout = log
	cmd.Stderr = log
	role := "service-dashboard"
	if len(args) > 0 && args[0] == "wingd" {
		role = "service-daemon"
	}
	_, info, err := startManaged(ctx, s, cmd, role)
	return info, err
}

func waitDashboardProcess(ctx context.Context, process processInfo, ready func() bool) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for {
		alive, err := ownedServiceAlive(process)
		if err != nil {
			return err
		}
		if !alive {
			return errors.New("owned process exited before readiness")
		}
		if ready() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func configureDashboard(s Spec, address string, readOnly bool) error {
	path := filepath.Join(s.RuntimeRoot, "config", "sparkwing", "config.yaml")
	if err := noSymlink(path); err != nil {
		return err
	}
	config := map[string]any{}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if len(data) > 0 {
		if err := yaml.Unmarshal(data, &config); err != nil {
			return err
		}
	}
	if config == nil {
		config = map[string]any{}
	}
	config["dashboard"] = map[string]any{"address": address, "read_only": readOnly}
	data, err = yaml.Marshal(config)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o600)
}

func dashboardReady(s Spec, r dashboardReceipt) bool {
	env, err := Prepare(s)
	if err != nil {
		return false
	}
	report, err := inspectDaemon(context.Background(), s, env)
	return err == nil && report.State == "running" && report.PID == r.Daemon.PID && report.Version == r.Version && report.Dashboard == "serving" && report.URL == "http://"+r.Address
}

func stopDashboard(s Spec) error {
	receipt, err := readDashboard(s)
	if errors.Is(err, os.ErrNotExist) {
		return checkUnmanagedDashboard(s)
	}
	if err != nil {
		return fmt.Errorf("refuse dashboard cleanup: %w", err)
	}
	for _, process := range []processInfo{receipt.Daemon} {
		if _, err := ownedServiceAlive(process); err != nil {
			return fmt.Errorf("refuse dashboard cleanup: %w", err)
		}
	}
	if err := stopOwnedService(receipt.Daemon); err != nil {
		return err
	}
	for _, info := range []processInfo{receipt.Daemon} {
		if info.Owner.Path != "" {
			if err := forgetOwner(s, info.Owner); err != nil {
				return err
			}
		}
		if info.controller != nil {
			info.controller.Close()
		}
	}
	return os.Remove(dashboardPath(s))
}

func borrowDashboardDaemon(ctx context.Context, s Spec) (func() error, chan error, bool) {
	receipt, err := readDashboard(s)
	if err != nil {
		return nil, nil, false
	}
	alive, err := ownedServiceAlive(receipt.Daemon)
	if err != nil || !alive {
		return nil, nil, false
	}
	done := make(chan error, 1)
	watch, cancel := context.WithCancel(ctx)
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-watch.Done():
				return
			case <-tick.C:
				alive, err := ownedServiceAlive(receipt.Daemon)
				if err != nil || !alive {
					done <- errors.New("dashboard admission process exited")
					return
				}
			}
		}
	}()
	return func() error { cancel(); return nil }, done, true
}

func checkUnmanagedDashboard(s Spec) error {
	path := filepath.Join(s.RuntimeRoot, "home", ".sparkwing", "dashboard.pid")
	if err := noSymlink(path); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 128))
	if err != nil {
		return err
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return errors.New("private dashboard PID file is invalid; cannot establish ownership")
	}
	_, err = processBirth(pid)
	return unmanagedDashboardProcessError(pid, err)
}

func unmanagedDashboardProcessError(pid int, inspectionErr error) error {
	if inspectionErr == nil {
		return fmt.Errorf("private runtime has an unmanaged dashboard process %d; its owner must stop it", pid)
	}
	if errors.Is(inspectionErr, os.ErrNotExist) || errors.Is(inspectionErr, os.ErrProcessDone) || errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
		return nil
	}
	return fmt.Errorf("cannot inspect private dashboard process %d: %w", pid, inspectionErr)
}
