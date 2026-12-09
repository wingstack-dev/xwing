package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestServeValidatesBeforeEffects(t *testing.T) {
	for _, args := range [][]string{
		{"restart", "--addr", "0.0.0.0:7777"},
		{"start", "--addr", "localhost:7777"},
		{"start", "--addr", "127.0.0.1:65536"},
		{"stop", "--addr", "127.0.0.1:7777"},
		{"logs", "--limit", "-1"},
		{"logs", "--limit", ""},
		{"status", "--follow"},
		{"start", "--output", ""},
		{"start", "--bogus"},
		{"restart", "extra"},
	} {
		if _, err := parseServeOptions(args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
	parsed, err := parseServeOptions([]string{"--output=json", "--addr", "[::1]:0", "start"})
	if err != nil || parsed.action != "start" || parsed.addr != "[::1]:0" {
		t.Fatalf("flags before command: %+v, %v", parsed, err)
	}
}

func TestServeInspectionDoesNotCreateState(t *testing.T) {
	binary := buildXwing(t)
	root := filepath.Join(t.TempDir(), "absent")
	for _, args := range [][]string{{"serve", "status"}, {"serve", "logs"}, {"serve"}, {"serve", "start", "--help"}, {"serve", "restart", "--addr", "bad"}} {
		runServeBinary(t, binary, root, args...)
		if _, err := os.Stat(root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%q created state: %v", args, err)
		}
	}
}

func TestServeOwnedLifecycle(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed ownership requires Linux")
	}
	binary := buildXwing(t)
	root := t.TempDir()
	t.Cleanup(func() { runServeBinary(t, binary, root, "serve", "stop") })
	report := requireServeReport(t, binary, root, 0, "serve", "start", "--addr", "127.0.0.1:0")
	if report.State != "running" || report.Readiness != "ready" || report.Ownership != "owned" || report.Build.Status != "match" || strings.HasSuffix(report.Bind, ":0") {
		t.Fatalf("start: %+v", report)
	}
	firstPID, firstBind := report.PID, report.Bind
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	changed := filepath.Join(t.TempDir(), "xwing")
	if err = os.WriteFile(changed, append(data, '\n'), 0o700); err != nil {
		t.Fatal(err)
	}
	different := requireServeReport(t, changed, root, 0, "serve", "start")
	if different.PID != firstPID || different.Build.Status != "different" {
		t.Fatalf("changed installed artifact replaced service: %+v", different)
	}
	payload, err := os.FindProcess(firstPID)
	if err != nil {
		t.Fatal(err)
	}
	if err = payload.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	paused := true
	t.Cleanup(func() {
		if paused {
			payload.Signal(syscall.SIGCONT)
		}
	})
	unhealthy := requireServeReport(t, binary, root, 0, "serve", "start")
	if unhealthy.Readiness != "not_ready" || unhealthy.PID != firstPID {
		t.Fatalf("unhealthy start: %+v", unhealthy)
	}
	requireServeReport(t, binary, root, 2, "serve", "status")
	if err = payload.Signal(syscall.SIGCONT); err != nil {
		t.Fatal(err)
	}
	paused = false

	report = requireServeReport(t, binary, root, 0, "serve", "start", "--addr", "127.0.0.1:1")
	if report.Outcome != "already_running" || report.PID != firstPID || report.Bind != firstBind {
		t.Fatalf("start changed running service: %+v", report)
	}
	_, _, code := runServeBinary(t, binary, root, "serve", "restart", "--addr", "bad")
	if code != 2 {
		t.Fatalf("invalid restart exit %d", code)
	}
	report = requireServeReport(t, binary, root, 0, "serve", "status")
	if report.PID != firstPID {
		t.Fatal("invalid restart stopped service")
	}
	report = requireServeReport(t, binary, root, 0, "serve", "restart")
	if report.PID == firstPID || report.Bind != firstBind || report.Outcome != "restarted" {
		t.Fatalf("restart: %+v", report)
	}
	report = requireServeReport(t, binary, root, 0, "serve", "stop")
	if report.Outcome != "stopped" || report.State != "stopped" {
		t.Fatalf("stop: %+v", report)
	}
	report = requireServeReport(t, binary, root, 0, "serve", "stop")
	if report.Outcome != "already_stopped" {
		t.Fatalf("second stop: %+v", report)
	}
	requireServeReport(t, binary, root, 1, "serve", "status")
}

func TestServeRefusesUnknownOwnership(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed ownership requires Linux")
	}
	binary := buildXwing(t)
	root := t.TempDir()
	stateRoot := filepath.Join(root, "serve")
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateRoot, "service.json"), []byte(`{"pid":1,"bind":"127.0.0.1:7777"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"status", "start", "stop", "restart"} {
		report := requireServeReport(t, binary, root, 2, "serve", action)
		if report.State != "unknown" || report.Ownership != "unknown" {
			t.Fatalf("%s accepted unknown owner: %+v", action, report)
		}
	}
}

func TestServeOccupiedPortFailsWithoutReplacingListener(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed ownership requires Linux")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	binary := buildXwing(t)
	root := t.TempDir()
	report := requireServeReport(t, binary, root, 2, "serve", "start", "--addr", listener.Addr().String())
	if report.Outcome != "failed" || report.State != "stopped" {
		t.Fatalf("failed startup: %+v", report)
	}
	connection, err := net.DialTimeout("tcp", listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatalf("external listener affected: %v", err)
	}
	connection.Close()
}

func TestServeLogsLimitAndTruncation(t *testing.T) {
	binary := buildXwing(t)
	root := t.TempDir()
	stateRoot := filepath.Join(root, "serve")
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	data := strings.Repeat("a", serveLogBytes+1) + "\none\ntwo\nthree\n"
	if err := os.WriteFile(filepath.Join(stateRoot, "server.log"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := runServeBinary(t, binary, root, "serve", "logs", "--limit", "2")
	if code != 0 || !strings.Contains(stderr, "truncated") {
		t.Fatalf("logs: %d %q", code, stderr)
	}
	var lines []string
	for _, line := range strings.Split(strings.TrimSpace(stdout), "\n") {
		var r map[string]string
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if r["kind"] != "log" || r["service"] != "dashboard" {
			t.Fatalf("log record: %v", r)
		}
		lines = append(lines, r["line"])
	}
	if strings.Join(lines, ",") != "two,three" {
		t.Fatalf("logs: %v", lines)
	}
	stdout, _, code = runServeBinary(t, binary, root, "serve", "logs", "--limit", "0")
	if code != 0 || stdout != "" {
		t.Fatalf("zero limit emitted history: %q", stdout)
	}
}

func requireServeReport(t *testing.T, binary, root string, wantCode int, args ...string) serveReport {
	t.Helper()
	out, stderr, code := runServeBinary(t, binary, root, args...)
	if code != wantCode {
		t.Fatalf("%q exit %d, want %d: %s\n%s", args, code, wantCode, out, stderr)
	}
	var report serveReport
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		t.Fatalf("%q output %q: %v", args, out, err)
	}
	if report.Kind != "service" || report.Tool != "xwing" || report.Service != "dashboard" {
		t.Fatalf("invalid service record: %+v", report)
	}
	return report
}

func runServeBinary(t *testing.T, binary, root string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout(t))
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(gitenv.Environ(), "XWING_HOME="+root, "XWING_CONFIG="+filepath.Join(root, "config.yaml"), "XWING_SOURCE_DIR="+filepath.Join(root, "source"))
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	err := cmd.Run()
	code := 0
	if ctx.Err() != nil {
		t.Fatalf("%q exceeded command budget", args)
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return out.String(), stderr.String(), code
}

func TestServeLogsFollowCancellationAndRotation(t *testing.T) {
	binary := buildXwing(t)
	root := t.TempDir()
	stateRoot := filepath.Join(root, "serve")
	if err := os.MkdirAll(stateRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	logPath := filepath.Join(stateRoot, "server.log")
	if err := os.WriteFile(logPath, []byte("history\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout(t))
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "serve", "logs", "--limit", "1", "--follow", "-o", "plain")
	cmd.Env = append(gitenv.Environ(), "XWING_HOME="+root)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill() })
	lines := make(chan string, 8)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	requireLine := func(want string) {
		t.Helper()
		select {
		case got := <-lines:
			if got != want {
				t.Fatalf("follow got %q, want %q", got, want)
			}
		case <-ctx.Done():
			t.Fatalf("follow timed out waiting for %q", want)
		}
	}
	// safety: history is printed up to the offset the follower continues from, so later appends cannot be skipped.
	requireLine("history")
	file, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteString("fresh\n"); err != nil {
		t.Fatal(err)
	}
	file.Close()
	requireLine("fresh")
	if err = os.Rename(logPath, logPath+".1"); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(logPath, []byte("rotated\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	requireLine("rotated")
	if err = cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if err = cmd.Wait(); err != nil {
		t.Fatalf("follow cancellation: %v", err)
	}
}
