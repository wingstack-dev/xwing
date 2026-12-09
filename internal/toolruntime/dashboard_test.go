//go:build linux || darwin

package toolruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/wingstack-dev/xwing/internal/processowner"
	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 3 && os.Args[1] == "--git-candidate" {
		data, err := os.ReadFile(os.Args[2])
		var spec Spec
		if err == nil {
			err = json.Unmarshal(data, &spec)
		}
		if err == nil {
			err = Run(context.Background(), spec, os.Args[3:], os.Stdin, os.Stdout, os.Stderr)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}

	if len(os.Args) == 2 && os.Args[1] == processowner.HelperArgument {
		os.Exit(processowner.Main())
	}
	if os.Getenv("XWING_CANDIDATE_SESSION") != "" && len(os.Args) > 1 {
		switch os.Args[1] {
		case "wingd", "daemon", "run":
			os.Exit(dashboardFixtureProcess())
		}
	}
	os.Exit(m.Run())
}

func dashboardFixtureProcess() int {
	live := filepath.Join(os.Getenv("SPARKWING_HOME"), "test-daemon")
	switch os.Args[1] {
	case "daemon":
		data, _ := os.ReadFile(live)
		pid, _ := strconv.Atoi(string(data))
		_, err := processBirth(pid)
		state := "stopped"
		if pid > 0 && err == nil {
			state = "running"
		}
		data, _ = os.ReadFile(filepath.Join(os.Getenv("SPARKWING_HOME"), "test-status"))
		var report daemonReport
		_ = json.Unmarshal(data, &report)
		report.State = state
		_ = json.NewEncoder(os.Stdout).Encode(report)
	case "run":
		if _, err := os.Stat(live); err != nil {
			return 3
		}
		fmt.Println("private admission is available")
	case "wingd":
		home := os.Getenv("SPARKWING_HOME")
		var config struct {
			Dashboard struct {
				Address string `yaml:"address"`
			} `yaml:"dashboard"`
		}
		data, _ := os.ReadFile(filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sparkwing", "config.yaml"))
		_ = yaml.Unmarshal(data, &config)
		version := "fixture"
		for i, arg := range os.Args {
			if arg == "--version" && i+1 < len(os.Args) {
				version = os.Args[i+1]
			}
		}
		if _, err := os.Stat(filepath.Join(home, "fail-dashboard")); err == nil {
			return 2
		}
		if err := os.WriteFile(live, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
			return 2
		}
		defer os.Remove(live)
		if config.Dashboard.Address == "" {
			ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
			defer cancel()
			<-ctx.Done()
			return 0
		}
		listener, err := net.Listen("tcp", config.Dashboard.Address)
		if err != nil {
			return 2
		}
		report, _ := json.Marshal(daemonReport{State: "running", PID: os.Getpid(), Version: version, Dashboard: "serving", URL: "http://" + listener.Addr().String()})
		if err := os.WriteFile(filepath.Join(home, "test-status"), report, 0o600); err != nil {
			return 2
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/api/v1/version", func(w http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"pid": os.Getpid(), "version": version})
		})
		mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, "dashboard "+home+" secret="+os.Getenv("AWS_SECRET_ACCESS_KEY"))
		})
		server := http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
		defer cancel()
		go func() { <-ctx.Done(); _ = server.Close() }()
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return 2
		}
	}
	return 0
}

func dashboardFixture(t *testing.T) Spec {
	t.Helper()
	s := fixture(t, "sparkwing", "exit 0\n")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.Binary = binary
	t.Cleanup(func() {
		if err := Stop(s); err != nil {
			t.Errorf("dashboard cleanup: %v", err)
		}
	})
	return s
}

func dashboardCommand(t *testing.T, s Spec, args ...string) DashboardStatus {
	t.Helper()
	var output bytes.Buffer
	err := Run(context.Background(), s, append([]string{"serve"}, args...), nil, &output, io.Discard)
	if err != nil {
		var status serviceExit
		if len(args) == 0 || args[0] != "status" || !errors.As(err, &status) || status.ExitCode() != 1 {
			t.Fatalf("serve %v: %v (%s)", args, err, output.String())
		}
	}

	var report DashboardStatus
	if err := json.Unmarshal(output.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	return report
}

func TestCandidateDashboardPreservesPrivateConfiguration(t *testing.T) {
	processownertest.Require(t)
	s := dashboardFixture(t)
	path := filepath.Join(s.RuntimeRoot, "config", "sparkwing", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	original := []byte("runner:\n  credentials_dir: /private/credentials\nrepos:\n  example: /private/repo\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	dashboardCommand(t, s, "start", "--read-only")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var config map[string]any
	if err := yaml.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if config["runner"].(map[string]any)["credentials_dir"] != "/private/credentials" || config["repos"].(map[string]any)["example"] != "/private/repo" || config["dashboard"].(map[string]any)["read_only"] != true {
		t.Fatal("private configuration lost")
	}
}

func TestCandidateDashboardOwnsPrivateProcessesAcrossCommands(t *testing.T) {
	processownertest.Require(t)
	t.Setenv("AWS_SECRET_ACCESS_KEY", "must-not-inherit")
	first, second := dashboardFixture(t), dashboardFixture(t)
	a := dashboardCommand(t, first, "start")
	b := dashboardCommand(t, second, "start")
	if a.State != "running" || b.State != "running" || a.PID == b.PID || a.DaemonPID == b.DaemonPID || a.URL == b.URL {
		t.Fatalf("runtimes collide: %+v %+v", a, b)
	}
	response, err := http.Get(a.URL)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), first.RuntimeRoot) || strings.Contains(string(body), "must-not-inherit") {
		t.Fatalf("wrong dashboard environment: %s", body)
	}
	again := dashboardCommand(t, first, "start")
	if again.PID != a.PID || again.DaemonPID != a.DaemonPID {
		t.Fatal("start replaced healthy owned processes")
	}
	var output bytes.Buffer
	if err := Run(context.Background(), first, []string{"run", "smoke"}, nil, &output, io.Discard); err != nil {
		t.Fatalf("borrow dashboard daemon: %v", err)
	}
	if !strings.Contains(output.String(), "private admission is available") {
		t.Fatal(output.String())
	}
	if status := dashboardCommand(t, first, "status"); status.DaemonPID != a.DaemonPID {
		t.Fatal("foreground command stopped persistent daemon")
	}
	if err := Stop(first); err != nil {
		t.Fatal(err)
	}
	if status := dashboardCommand(t, first, "status"); status.State != "stopped" {
		t.Fatalf("stop retained processes: %+v", status)
	}
	if status := dashboardCommand(t, second, "status"); status.PID != b.PID {
		t.Fatal("stopping first affected second")
	}
	if status := dashboardCommand(t, second, "stop"); status.State != "stopped" {
		t.Fatalf("kill retained processes: %+v", status)
	}
}

func TestCandidateDashboardRejectsForeignOwnershipAndGeneration(t *testing.T) {
	processownertest.Require(t)
	s := dashboardFixture(t)
	dashboardCommand(t, s, "start")
	original, err := readDashboard(s)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writeDashboard(s, original) }()
	changed := original
	changed.Daemon.Birth = "other-process"
	if err := writeDashboard(s, changed); err != nil {
		t.Fatal(err)
	}
	if err := Stop(s); err == nil {
		t.Fatal("mismatched birth was stopped")
	}
	alive, err := ownedServiceAlive(original.Daemon)
	if err != nil || !alive {
		t.Fatal("wrong receipt killed dashboard")
	}
	if err := writeDashboard(s, original); err != nil {
		t.Fatal(err)
	}
	next := s
	next.Binary = filepath.Join(filepath.Dir(s.Binary), "other-generation")
	if err := Stop(next); err == nil {
		t.Fatal("other generation was allowed to stop service")
	}
	changed = original
	changed.Daemon.PID = os.Getpid()
	changed.Daemon.Birth, _ = processBirth(os.Getpid())
	if err := writeDashboard(s, changed); err != nil {
		t.Fatal(err)
	}
	if err := Stop(s); err == nil {
		t.Fatal("process outside owned group was accepted")
	}
}

func TestCandidateDashboardPortCollisionAndUnsafeArgs(t *testing.T) {
	s := dashboardFixture(t)
	for _, args := range [][]string{{"start", "--addr", "0.0.0.0:4321"}, {"start", "--home", "/tmp/foreign"}, {"start", "--allow-remote"}, {"start", "--profile", "production"}, {"start", "--log-store", "s3://foreign"}, {"start", "--", "--home", "/tmp/foreign"}} {
		if err := ValidateArgs(s, append([]string{"serve"}, args...)); err == nil {
			t.Fatalf("accepted unsafe dashboard %v", args)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := Run(context.Background(), s, []string{"serve", "start", "--addr", listener.Addr().String()}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("occupied port was accepted")
	}
	if status := describeDashboard(s); status.State != "stopped" {
		t.Fatalf("failed start left service: %+v", status)
	}
}

func TestCandidateDashboardReportsExitedControllerAndCleansReceipt(t *testing.T) {
	processownertest.Require(t)
	s := dashboardFixture(t)
	dashboardCommand(t, s, "start")
	receipt, err := readDashboard(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := stopOwnedService(receipt.Daemon); err != nil {
		t.Fatal(err)
	}
	if status := describeDashboard(s); status.State != "stopped" || status.DaemonPID != 0 {
		t.Fatalf("lost partial service ownership: %+v", status)
	}
	if err := Stop(s); err != nil {
		t.Fatal(err)
	}
	if alive, err := ownedServiceAlive(receipt.Daemon); err != nil || alive {
		t.Fatal("daemon survived dashboard cleanup")
	}
}

func TestCandidateDashboardStartupFailureReclaimsDaemon(t *testing.T) {
	s := dashboardFixture(t)
	if _, err := Prepare(s); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(s.RuntimeRoot, "home", ".sparkwing")
	if err := os.WriteFile(filepath.Join(home, "fail-dashboard"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), s, []string{"serve", "start"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("supervisor startup failure was accepted")
	}
	if _, err := os.Stat(filepath.Join(home, "test-daemon")); !os.IsNotExist(err) {
		t.Fatal("startup failure left admission daemon alive")
	}
	if status := describeDashboard(s); status.State != "stopped" {
		t.Fatalf("startup failure retained receipt: %+v", status)
	}
}

func TestCandidateDashboardDoesNotAdoptUnmanagedPID(t *testing.T) {
	s := dashboardFixture(t)
	if _, err := Prepare(s); err != nil {
		t.Fatal(err)
	}
	pidPath := filepath.Join(s.RuntimeRoot, "home", ".sparkwing", "dashboard.pid")
	defer os.Remove(pidPath)
	data := []byte(strconv.Itoa(os.Getpid()))
	if err := os.WriteFile(pidPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), s, []string{"serve", "start"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("unmanaged dashboard PID was adopted")
	}
	if err := Stop(s); err == nil {
		t.Fatal("replacement ignored an unmanaged dashboard")
	}
	got, err := os.ReadFile(pidPath)
	if err != nil || string(got) != string(data) {
		t.Fatal("unmanaged dashboard PID file changed")
	}
	foreign := exec.Command("sleep", "30")
	foreign.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := foreign.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = foreign.Process.Kill(); _ = foreign.Wait() }()
	birth, err := processBirth(foreign.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ownedServiceAlive(processInfo{PID: foreign.Process.Pid, Birth: birth, Binary: s.Binary}); err == nil {
		t.Fatal("another executable was accepted as a candidate service")
	}
}

func TestNativeCandidateDashboard(t *testing.T) {
	binary := os.Getenv("XWING_TEST_SPARKWING")
	if binary == "" {
		t.Skip("set XWING_TEST_SPARKWING to a Sparkwing binary with its dashboard embedded")
	}
	s := dashboardFixture(t)
	s.Binary = binary
	t.Cleanup(func() {
		if err := Stop(s); err != nil {
			t.Error(err)
		}
	})
	started := dashboardCommand(t, s, "start")
	receipt, err := readDashboard(s)
	if err != nil {
		t.Fatal(err)
	}
	if !dashboardReady(s, receipt) {
		t.Fatal("native dashboard did not report matching process and generation")
	}
	t.Logf("native candidate dashboard %s pid=%d daemon=%d", started.URL, started.PID, started.DaemonPID)
	response, err := http.Get(started.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("native dashboard HTTP status %d", response.StatusCode)
	}
	var opened bytes.Buffer
	if err := Run(context.Background(), s, []string{"dashboard", "open", "-o", "json"}, nil, &opened, io.Discard); err != nil {
		t.Fatal(err)
	}
	var login struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(opened.Bytes(), &login); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(login.URL, started.URL+"/#code=") {
		t.Fatal("sign-in link does not name the owned dashboard")
	}
	if status := dashboardCommand(t, s, "status"); status.PID != started.PID {
		t.Fatal("dashboard open replaced the controller")
	}
	if restarted := dashboardCommand(t, s, "restart"); restarted.PID == started.PID {
		t.Fatal("restart retained the old controller")
	}
	dashboardCommand(t, s, "stop")
}

func TestCandidateDashboardReadinessRejectsAnotherController(t *testing.T) {
	processownertest.Require(t)
	s := dashboardFixture(t)
	dashboardCommand(t, s, "start")
	receipt, err := readDashboard(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*dashboardReceipt){
		func(r *dashboardReceipt) { r.Daemon.PID++ },
		func(r *dashboardReceipt) { r.Version = "other-generation" },
		func(r *dashboardReceipt) { r.Address = "127.0.0.1:1" },
	} {
		changed := receipt
		change(&changed)
		if dashboardReady(s, changed) {
			t.Fatal("another controller passed readiness")
		}
	}
}

func TestCandidateDashboardOutputAndOptionSelection(t *testing.T) {
	for _, test := range []struct {
		name     string
		terminal bool
		args     []string
		want     string
	}{
		{"terminal default", true, nil, "pretty"},
		{"pipe default", false, nil, "json"},
		{"terminal JSON override", true, []string{"-o", "json"}, "json"},
		{"pipe pretty override", false, []string{"--output=pretty"}, "pretty"},
		{"terminal plain override", true, []string{"-oplain"}, "plain"},
		{"pipe plain override", false, []string{"-o=plain"}, "plain"},
	} {
		t.Run(test.name, func(t *testing.T) {
			parsed, err := parseDashboardArgs(append([]string{"serve", "status"}, test.args...))
			if err != nil {
				t.Fatal(err)
			}
			if got := dashboardOutput(parsed.output, test.terminal); got != test.want {
				t.Fatalf("output = %q, want %q", got, test.want)
			}
		})
	}
	for _, action := range []string{"status", "stop"} {
		for _, flag := range []string{"--addr=127.0.0.1:0", "--read-only=false", "--output="} {
			if _, err := parseDashboardArgs([]string{"serve", action, flag}); err == nil {
				t.Errorf("accepted %s %s", action, flag)
			}
		}
	}
}

func TestCandidateDashboardHelpHonorsOutput(t *testing.T) {
	s := dashboardFixture(t)
	for _, mode := range []string{"", "json", "pretty", "plain"} {
		t.Run("output="+mode, func(t *testing.T) {
			args := []string{"serve", "--help"}
			if mode != "" {
				args = append(args, "--output", mode)
			}
			var output bytes.Buffer
			if err := Run(context.Background(), s, args, nil, &output, io.Discard); err != nil {
				t.Fatal(err)
			}
			if mode == "" || mode == "json" {
				var help struct{ Kind, Text string }
				if err := json.Unmarshal(output.Bytes(), &help); err != nil || help.Kind != "help" || !strings.Contains(help.Text, "Candidate serve") {
					t.Fatalf("help = %s, err = %v", output.String(), err)
				}
			} else if !strings.HasPrefix(output.String(), "Candidate serve:") {
				t.Fatalf("text help = %s", output.String())
			}
			if _, err := os.Stat(dashboardPath(s)); !os.IsNotExist(err) {
				t.Fatalf("help created dashboard receipt: %v", err)
			}
		})
	}
}

func TestUnmanagedDashboardInspectionFailuresRemainUnknown(t *testing.T) {
	for _, inspectionErr := range []error{os.ErrPermission, errors.New("process data malformed"), errors.New("process inspector unavailable")} {
		if err := unmanagedDashboardProcessError(os.Getpid(), inspectionErr); !errors.Is(err, inspectionErr) {
			t.Fatalf("inspection error %v reported process dead: %v", inspectionErr, err)
		}
	}
	if err := unmanagedDashboardProcessError(os.Getpid(), nil); err == nil {
		t.Fatal("live unmanaged process was accepted")
	}
	for _, gone := range []error{os.ErrNotExist, os.ErrProcessDone} {
		if err := unmanagedDashboardProcessError(os.Getpid(), gone); err != nil {
			t.Fatalf("confirmed process absence refused: %v", err)
		}
	}
}

func TestCandidateDashboardRetainsOptionsUntilExplicitRestart(t *testing.T) {
	processownertest.Require(t)
	s := dashboardFixture(t)
	first := dashboardCommand(t, s, "start", "--read-only")
	receipt, err := readDashboard(s)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(dashboardPath(s))
	if err != nil {
		t.Fatal(err)
	}
	same := dashboardCommand(t, s, "start", "--addr", "127.0.0.1:54321", "--read-only=false")
	after, err := os.ReadFile(dashboardPath(s))
	if err != nil {
		t.Fatal(err)
	}
	if first.PID != same.PID || first.URL != same.URL || !bytes.Equal(before, after) {
		t.Fatal("repeated start changed process or effective options")
	}
	var output bytes.Buffer
	if err = Run(context.Background(), s, []string{"serve", "status"}, nil, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	var result candidateServiceResult
	if err = json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.ReadOnly == nil || !*result.ReadOnly || result.Bind != receipt.Address || result.Readiness != "ready" || result.Build.Status == "different" {
		t.Fatalf("status lost effective facts: %+v", result)
	}
	restarted := dashboardCommand(t, s, "restart")
	next, err := readDashboard(s)
	if err != nil {
		t.Fatal(err)
	}
	if restarted.PID == first.PID || next.Address != receipt.Address || !next.ReadOnly {
		t.Fatal("restart did not preserve effective options")
	}
	overridden := dashboardCommand(t, s, "restart", "--addr", "127.0.0.1:0", "--read-only=false")
	next, err = readDashboard(s)
	if err != nil {
		t.Fatal(err)
	}
	if overridden.PID == restarted.PID || next.ReadOnly {
		t.Fatal("explicit restart overrides ignored")
	}
}

func TestCandidateDashboardReportsUnmanagedPIDAsUnknown(t *testing.T) {
	s := dashboardFixture(t)
	path := filepath.Join(s.RuntimeRoot, "home", ".sparkwing", "dashboard.pid")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(path)
	actions := []string{"status"}
	if processowner.Supported() == nil {
		actions = append(actions, "start", "stop", "restart")
	}
	for _, action := range actions {
		var output bytes.Buffer
		err := Run(context.Background(), s, []string{"serve", action}, nil, &output, io.Discard)
		var status serviceExit
		if !errors.As(err, &status) || status.ExitCode() != 2 {
			t.Fatalf("%s: %v", action, err)
		}
		var result candidateServiceResult
		if err = json.Unmarshal(output.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.State != "unknown" || result.Ownership != "unknown" {
			t.Fatalf("opaque PID trusted: %+v", result)
		}
	}
}

func TestCandidateDashboardPreservesUnreadyRunningController(t *testing.T) {
	processownertest.Require(t)
	s := dashboardFixture(t)
	first := dashboardCommand(t, s, "start")
	receipt, err := readDashboard(s)
	if err != nil {
		t.Fatal(err)
	}
	receipt.Version = "unhealthy"
	if err = writeDashboard(s, receipt); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err = Run(context.Background(), s, []string{"serve", "start", "--read-only"}, nil, &output, io.Discard); err != nil {
		t.Fatal(err)
	}
	var result candidateServiceResult
	if err = json.Unmarshal(output.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.PID != first.PID || result.State != "running" || result.Readiness != "not_ready" || result.Outcome != "already_running" {
		t.Fatalf("unhealthy instance replaced: %+v", result)
	}
	output.Reset()
	err = Run(context.Background(), s, []string{"serve", "status"}, nil, &output, io.Discard)
	var status serviceExit
	if !errors.As(err, &status) || status.ExitCode() != 2 {
		t.Fatalf("unready status: %v", err)
	}
	dashboardCommand(t, s, "restart")
}

type serviceFailedWriter struct{ err error }

func (w serviceFailedWriter) Write([]byte) (int, error) { return 0, w.err }
func TestCandidateDashboardPropagatesOutputFailure(t *testing.T) {
	s := dashboardFixture(t)
	failure := errors.New("output failed")
	for _, mode := range []string{"json", "plain", "pretty"} {
		err := Run(context.Background(), s, []string{"serve", "stop", "-o", mode}, nil, serviceFailedWriter{failure}, io.Discard)
		if !errors.Is(err, failure) {
			t.Fatalf("%s lost output failure: %v", mode, err)
		}
	}
}
