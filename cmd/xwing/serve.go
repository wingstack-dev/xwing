package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

const (
	serveDefaultBind      = "127.0.0.1:7777"
	serveReadyEnvironment = "__XWING_SERVE_READY"
)

type serveOptions struct {
	action, output, addr string
	help, follow         bool
	limit                int
}

type serveIdentity struct {
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"`
	SHA256   string `json:"sha256,omitempty"`
	Path     string `json:"path,omitempty"`
}

type serveReceipt struct {
	PID   int           `json:"pid"`
	Birth string        `json:"birth"`
	Boot  string        `json:"boot"`
	Bind  string        `json:"bind"`
	Build serveIdentity `json:"build"`
}

type serveEndpoint struct {
	Role  string `json:"role"`
	Scope string `json:"scope"`
	URL   string `json:"url"`
}

type serveReport struct {
	Kind      string          `json:"kind"`
	Tool      string          `json:"tool"`
	Service   string          `json:"service"`
	Action    string          `json:"action"`
	Outcome   string          `json:"outcome"`
	State     string          `json:"state"`
	Ownership string          `json:"ownership"`
	Readiness string          `json:"readiness"`
	Endpoints []serveEndpoint `json:"endpoints"`
	Log       string          `json:"log"`
	PID       int             `json:"pid,omitempty"`
	Bind      string          `json:"bind,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Build     struct {
		Status    string        `json:"status"`
		Running   serveIdentity `json:"running"`
		Installed serveIdentity `json:"installed"`
	} `json:"build"`
}

func parseServeOptions(args []string) (serveOptions, error) {
	o := serveOptions{action: "help", limit: 40}
	var limit string
	rest, err := extractFlags(args, map[string]*string{"addr": &o.addr, "limit": &limit, "o": &o.output}, map[string]*bool{"help": &o.help, "h": &o.help, "follow": &o.follow, "f": &o.follow})
	if err != nil {
		return o, err
	}
	if len(rest) > 1 {
		return o, errors.New("serve accepts one command")
	}
	if len(rest) == 1 {
		o.action = rest[0]
	}
	switch o.action {
	case "help", "start", "restart", "stop", "status", "logs", "run":
	default:
		return o, fmt.Errorf("unknown serve command %q", o.action)
	}
	if limit != "" || serveHasFlag(args, "limit") {
		n, e := strconv.Atoi(limit)
		if e != nil || n < 0 || n > 10000 {
			return o, errors.New("--limit must be an integer from 0 to 10000")
		}
		o.limit = n
		if o.action != "logs" {
			return o, errors.New("--limit is only supported by serve logs")
		}
	}
	if o.follow && o.action != "logs" {
		return o, errors.New("--follow is only supported by serve logs")
	}
	if serveHasFlag(args, "addr") {
		if o.action != "start" && o.action != "restart" && o.action != "run" {
			return o, errors.New("--addr is only supported by serve start, restart and run")
		}
		if err = validateServeBind(o.addr); err != nil {
			return o, err
		}
	}
	return o, nil
}

func serveHasFlag(args []string, name string) bool {
	for _, arg := range args {
		key := strings.TrimLeft(arg, "-")
		if key == name || strings.HasPrefix(key, name+"=") {
			return true
		}
	}
	return false
}

func validateServeBind(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid --addr: %w", err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return errors.New("--addr must use a loopback IP such as 127.0.0.1 or ::1")
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return errors.New("--addr port must be from 0 to 65535")
	}
	return nil
}

func cmdServe(args []string) error {
	o, err := parseServeOptions(args)
	if err != nil {
		return &updateExit{code: 2, err: err}
	}
	if o.help || o.action == "help" {
		return printServeHelp(o.output)
	}
	if o.action == "logs" {
		return serveLogs(projectCommandContext, o)
	}
	if o.action == "run" {
		return serveRun(projectCommandContext, o)
	}
	return serveLifecycle(projectCommandContext, o)
}

func printServeHelp(output string) error {
	const help = `Manage the local environment dashboard.

Usage:
  xwing serve start [--addr 127.0.0.1:7777]
  xwing serve stop
  xwing serve restart [--addr 127.0.0.1:7777]
  xwing serve status
  xwing serve logs [--limit 40] [--follow]
  xwing serve run [--addr 127.0.0.1:7777]

Start preserves an existing service; restart retains its address unless overridden.
The dashboard binds only to loopback. Managed start/stop requires Linux process
handle support; run serves in the foreground. State lives in $XWING_HOME/serve.
Build comparison uses the invoking CLI artifact, including candidate invocations.

Flags:
  --addr <IP:port>             Loopback listener (default 127.0.0.1:7777)
  --limit <n>                  Last 0–10000 log lines (default 40)
  -f, --follow                Follow logs until interrupted
  -o, --output <pretty|json|plain>

Logs retain at most 1 MiB of historical input and 64 KiB per line; truncation is
reported on stderr. Limit 0 skips history. Follow reopens a replaced log and
resumes at its beginning; truncation resets the read position. Logs append across
restarts; remove or rotate the log when historical output is no longer needed.
`
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": help})
	}
	_, err := fmt.Fprint(os.Stdout, help)
	return err
}

func serveRoot() string                 { return filepath.Join(env.Home(), "serve") }
func serveStatePath(root string) string { return filepath.Join(root, "service.json") }

func readServeReceipt(root string) (serveReceipt, error) {
	var r serveReceipt
	f, err := os.Open(serveStatePath(root))
	if err != nil {
		return r, err
	}
	defer f.Close()
	err = json.NewDecoder(io.LimitReader(f, 64*1024)).Decode(&r)
	if err == nil && (r.PID <= 0 || r.Birth == "" || r.Boot == "" || r.Build.SHA256 == "") {
		err = errors.New("dashboard state lacks process ownership evidence")
	}
	return r, err
}

func writeServeJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".serve-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func serveBuild(path string) serveIdentity {
	id := serveIdentity{Path: path}
	f, err := os.Open(path)
	if err != nil {
		return id
	}
	defer f.Close()
	sum := sha256.New()
	if _, err = io.Copy(sum, f); err == nil {
		id.SHA256 = hex.EncodeToString(sum.Sum(nil))
	}
	return id
}

func observeServe(ctx context.Context, root, action string) (serveReport, serveReceipt) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r := serveReport{Kind: "service", Tool: "xwing", Service: "dashboard", Action: action, Outcome: "observed", State: "stopped", Ownership: "unknown", Readiness: "unknown", Endpoints: []serveEndpoint{}, Log: filepath.Join(root, "server.log")}
	binary, _ := os.Executable()
	r.Build.Installed = serveBuild(binary)
	r.Build.Installed.Version = Version
	r.Build.Status = "unknown"
	saved, err := readServeReceipt(root)
	if errors.Is(err, os.ErrNotExist) {
		return r, saved
	}
	if err != nil {
		r.State = "unknown"
		r.Reason = err.Error()
		return r, saved
	}
	r.Bind = saved.Bind
	handle, err := openServeProcess(saved)
	if err != nil {
		r.State = "unknown"
		r.Reason = err.Error()
		return r, saved
	}
	r.Ownership = "owned"
	if handle == nil {
		return r, saved
	}
	defer handle.close()
	r.State = "running"
	r.PID = saved.PID
	r.Readiness = "not_ready"
	r.Build.Running = saved.Build
	if r.Build.Running.SHA256 != "" && r.Build.Installed.SHA256 != "" {
		r.Build.Status = "different"
		if r.Build.Running.SHA256 == r.Build.Installed.SHA256 {
			r.Build.Status = "match"
		}
	}
	if validateServeBind(saved.Bind) == nil {
		url := "http://" + saved.Bind
		r.Endpoints = []serveEndpoint{{Role: "ui", Scope: "loopback", URL: url}, {Role: "api", Scope: "loopback", URL: url}}
		if serveReady(ctx, url, saved.PID) {
			r.Readiness = "ready"
		}
	}
	return r, saved
}

func serveReady(ctx context.Context, url string, pid int) bool {
	client := &http.Client{Timeout: 500 * time.Millisecond, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/_xwing/health", nil)
	if err != nil {
		return false
	}
	response, err := client.Do(req)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	var body struct {
		PID int `json:"pid"`
	}
	return response.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(response.Body, 1024)).Decode(&body) == nil && body.PID == pid
}

func serveLifecycle(ctx context.Context, o serveOptions) error {
	root := serveRoot()
	if o.action == "status" {
		r, _ := observeServe(ctx, root, o.action)
		return printServeReport(r, o.output)
	}
	if err := serveProcessSupported(); err != nil {
		return &updateExit{code: 2, err: err}
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	unlock, err := lockServe(ctx, root)
	if err != nil {
		return err
	}
	defer unlock()
	r, saved := observeServe(ctx, root, o.action)
	if r.State == "unknown" {
		r.Outcome = "unverified"
		return printServeReport(r, o.output)
	}
	if o.action == "start" && r.State == "running" {
		r.Outcome = "already_running"
		fmt.Fprintln(os.Stderr, "xwing: dashboard left running; use serve restart to replace it")
		return printServeReport(r, o.output)
	}
	addr := o.addr
	if addr == "" && o.action == "restart" {
		addr = saved.Bind
	}
	if addr == "" {
		addr = serveDefaultBind
	}
	if o.action != "stop" {
		if err := validateServeBind(addr); err != nil {
			return &updateExit{code: 2, err: err}
		}
	}
	if r.State == "running" {
		handle, openErr := openServeProcess(saved)
		if openErr != nil {
			err = openErr
		} else if handle != nil {
			err = handle.stop(ctx)
			handle.close()
		}
		if err != nil {
			r.Outcome = "failed"
			r.Reason = err.Error()
			return printServeReport(r, o.output)
		}
	}
	if o.action == "stop" {
		prior := r.State
		r, _ = observeServe(ctx, root, o.action)
		r.Outcome = "stopped"
		if prior == "stopped" {
			r.Outcome = "already_stopped"
		}
		return printServeReport(r, o.output)
	}
	if err = launchServe(ctx, root, addr); err != nil {
		r, _ = observeServe(ctx, root, o.action)
		r.Outcome = "failed"
		r.Reason = err.Error()
		return printServeReport(r, o.output)
	}
	r, _ = observeServe(ctx, root, o.action)
	r.Outcome = "started"
	if o.action == "restart" {
		r.Outcome = "restarted"
	}
	return printServeReport(r, o.output)
}

func launchServe(ctx context.Context, root, addr string) (resultErr error) {
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	log, err := os.OpenFile(filepath.Join(root, "server.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer log.Close()
	readyFile, err := os.CreateTemp(root, "ready-*")
	if err != nil {
		return err
	}
	readyPath := readyFile.Name()
	readyFile.Close()
	defer func() { _ = os.Remove(readyPath) }()
	readLife, writeLife, err := os.Pipe()
	if err != nil {
		return err
	}
	defer readLife.Close()
	defer writeLife.Close()
	command := exec.Command(binary, "serve", "run", "--addr", addr)
	command.Env = append(os.Environ(), serveReadyEnvironment+"="+readyPath)
	command.Stdout = log
	command.Stderr = log
	command.ExtraFiles = []*os.File{readLife}
	handle, err := startServeCommand(command)
	if err != nil {
		return err
	}
	defer handle.close()
	readLife.Close()
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	defer func() {
		if resultErr != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
			defer cancel()
			resultErr = errors.Join(resultErr, handle.stop(cleanup))
			select {
			case <-exited:
			case <-cleanup.Done():
				resultErr = errors.Join(resultErr, cleanup.Err())
			}
		}
	}()
	receipt, err := identifyServeProcess(handle, command.Process.Pid)
	if err != nil {
		return err
	}
	receipt.Bind = addr
	receipt.Build.Path = binary
	receipt.Build.Version = Version
	if err = writeServeJSON(serveStatePath(root), receipt); err != nil {
		return err
	}
	deadline := time.NewTimer(10 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		data, _ := os.ReadFile(readyPath)
		var ready serveReceipt
		if json.Unmarshal(data, &ready) == nil && validateServeBind(ready.Bind) == nil && serveReady(ctx, "http://"+ready.Bind, receipt.PID) {
			receipt.Bind = ready.Bind
			receipt.Build = ready.Build
			if err = writeServeJSON(serveStatePath(root), receipt); err != nil {
				return err
			}
			_, err = writeLife.Write([]byte{1})
			return err
		}
		alive, inspectErr := handle.alive()
		if inspectErr != nil {
			return inspectErr
		}
		if !alive {
			return fmt.Errorf("dashboard exited before readiness; inspect %s", filepath.Join(root, "server.log"))
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-deadline.C:
			return errors.New("dashboard did not become ready within 10 seconds")
		case <-ticker.C:
		}
	}
}

func printServeReport(r serveReport, output string) error {
	var err error
	switch outMode(output) {
	case "json":
		err = json.NewEncoder(os.Stdout).Encode(r)
	case "plain":
		_, err = fmt.Fprintln(os.Stdout, r.State)
	default:
		for _, endpoint := range r.Endpoints {
			if endpoint.Role == "ui" {
				fmt.Fprintln(os.Stdout, endpoint.URL)
			}
		}
		_, err = fmt.Fprintf(os.Stdout, "%s · readiness %s · ownership %s · build %s\n", r.State, r.Readiness, r.Ownership, r.Build.Status)
	}
	if err != nil {
		return err
	}
	if r.Reason != "" {
		fmt.Fprintln(os.Stderr, "xwing:", r.Reason)
	}
	if r.Outcome == "already_running" || r.Outcome == "stopped" || r.Outcome == "already_stopped" {
		return nil
	}
	if r.Outcome == "failed" || r.State == "unknown" || r.State == "running" && r.Readiness != "ready" {
		return &updateExit{code: 2}
	}
	if r.Action == "status" && r.State == "stopped" {
		return &updateExit{code: 1}
	}
	return nil
}

func serveRun(ctx context.Context, o serveOptions) error {
	ctx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	projectCommandContext = ctx
	if os.Getenv(serveReadyEnvironment) != "" {
		life := os.NewFile(3, "dashboard-startup")
		go func() {
			defer life.Close()
			var ack [1]byte
			if _, err := io.ReadFull(life, ack[:]); err != nil || ack[0] != 1 {
				cancelRun()
			}
		}()
	}
	addr := o.addr
	if addr == "" {
		addr = serveDefaultBind
	}
	handler, err := newDashboardHandler()
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return &updateExit{code: 2, err: err}
	}
	defer func() { _ = listener.Close() }()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_xwing/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]int{"pid": os.Getpid()})
	})
	mux.Handle("/", handler)
	server := &http.Server{BaseContext: func(net.Listener) context.Context { return ctx }, Handler: instrumentDashboard(mux), ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 64 * 1024}
	if path := os.Getenv(serveReadyEnvironment); path != "" {
		binary, _ := os.Executable()
		imagePath := binary
		if runtime.GOOS == "linux" {
			imagePath = "/proc/self/exe"
		}
		receipt := serveReceipt{Bind: listener.Addr().String(), Build: serveBuild(imagePath)}
		receipt.Build.Path = binary
		receipt.Build.Version = Version
		if err = writeServeJSON(path, receipt); err != nil {
			return err
		}
	}
	fmt.Fprintf(os.Stderr, "xwing: dashboard listening at http://%s\n", listener.Addr())
	done := make(chan struct{})
	shutdownDone := make(chan struct{})
	defer close(done)
	go func() {
		defer close(shutdownDone)
		select {
		case <-ctx.Done():
			shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if server.Shutdown(shutdown) != nil {
				_ = server.Close()
			}
		case <-done:
		}
	}()
	err = server.Serve(listener)
	if errors.Is(err, http.ErrServerClosed) {
		<-shutdownDone
		if manager, ok := handler.(interface{ Shutdown(context.Context) error }); ok {
			waiting, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			return manager.Shutdown(waiting)
		}
		return nil
	}
	return err
}
