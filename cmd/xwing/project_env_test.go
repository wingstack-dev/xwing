package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

func TestProjectEnvShellAndExec(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "xwing")
	build := exec.Command("go", "build", "-o", bin, ".")
	if b, e := build.CombinedOutput(); e != nil {
		t.Fatalf("build: %v %s", e, b)
	}
	root := standaloneProjectTestDir(t)
	config := filepath.Join(root, "config")
	repo := filepath.Join(root, "checkout with spaces")
	os.MkdirAll(repo, 0o755)
	env := append(os.Environ(), "HOME="+filepath.Join(root, "home"), "XDG_CONFIG_HOME="+config, "XWING_HOME="+filepath.Join(root, "home"), "XWING_SOURCE_DIR="+root, "PATH="+filepath.Dir(bin)+":"+os.Getenv("PATH"))
	run := func(args ...string) string {
		t.Helper()
		c := exec.Command(bin, args...)
		c.Env = env
		out, e := c.CombinedOutput()
		if e != nil {
			t.Fatalf("%v: %v %s", args, e, out)
		}
		return string(out)
	}
	help := run("config", "env", "--help", "--output", "json")
	var helpRecord map[string]string
	if e := json.Unmarshal([]byte(help), &helpRecord); e != nil || helpRecord["kind"] != "help" {
		t.Fatal(help)
	}
	help = run("config", "env", "init", "--help", "--output", "json")
	if e := json.Unmarshal([]byte(help), &helpRecord); e != nil {
		t.Fatal(help)
	}
	invalidHelp := exec.Command(bin, "config", "env", "init", "--help", "--output", "")
	invalidHelp.Env = env
	if b, e := invalidHelp.Output(); e == nil || len(b) != 0 {
		t.Fatal("invalid output accepted before help")
	}
	init := run("config", "env", "init", "--path", repo, "--repo", "demo", "--profiles", "local,prod")
	for _, line := range strings.Split(strings.TrimSpace(init), "\n") {
		var v map[string]any
		if e := json.Unmarshal([]byte(line), &v); e != nil {
			t.Fatalf("invalid NDJSON: %s", line)
		}
	}
	run("config", "env", "init", "--path", repo, "--repo", "demo", "--profiles", "local,prod")
	put := func(name, body string) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(config, "demo", name), []byte(body), 0o600); e != nil {
			t.Fatal(e)
		}
	}
	put(".env-local", "TOKEN='base'\nPAYLOAD='one\nquote \" and $(printf UNSAFE)'\n")
	put(".env-local-overrides", "TOKEN=local\nONLY_LOCAL=local\n")
	put(".env-prod-overrides", "TOKEN=prod\n")
	inspect := run("config", "env", "inspect", "--path", repo)
	if strings.Contains(inspect, "UNSAFE") {
		t.Fatal("inspection leaks value")
	}
	artifact := run("config", "env", "shell", "--path", repo)
	var record map[string]string
	if e := json.Unmarshal([]byte(artifact), &record); e != nil || record["kind"] != "script" {
		t.Fatal(artifact)
	}
	other := filepath.Join(root, "other-project")
	os.MkdirAll(other, 0o755)
	run("config", "env", "init", "--path", other, "--repo", "other")
	for _, shell := range []string{"bash", "zsh"} {
		t.Run(shell, func(t *testing.T) {
			shellBin, e := exec.LookPath(shell)
			if e != nil {
				t.Skip(shell + " unavailable")
			}
			script := `
set -au
export AMBIENT_KEEP=retained
source "$1/.env-load" local || exit 10
[ "$TOKEN" = local ] || exit 11
source "$1/.env-load" local || exit 30
[ "$ONLY_LOCAL" = local ] || exit 12
source "$1/.env-load" prod || exit 13
[ "$TOKEN" = prod ] || exit 14
[ "${ONLY_LOCAL+x}" != x ] || exit 15
[ "$AMBIENT_KEEP" = retained ] || exit 16
case "$-" in *a*) ;; *) exit 17 ;; esac
[ "${xwing_env_code+x}" != x ] || exit 18
[ "${xwing_env_file+x}" != x ] || exit 19
! typeset -f _xwing_project_env_load >/dev/null || exit 20
source "$2/.env-load" local || exit 26
[ "${TOKEN+x}" != x ] || exit 27
[ "${PAYLOAD+x}" != x ] || exit 28
source "$1/.env-load" local || exit 29
TOKEN=manual
export TOKEN
source "$1/.env-load" local || exit 21
[ "$TOKEN" = manual ] || exit 22
[ "$PAYLOAD" = 'one
quote " and $(printf UNSAFE)' ] || exit 23
source "$1/.env-load" invalid >/dev/null 2>&1 && exit 24
! typeset -f _xwing_project_env_load >/dev/null || exit 25
printf '%s\n' ok
`
			c := exec.Command(shellBin, "-c", script, "test", repo, other)
			c.Env = env
			b, e := c.CombinedOutput()
			if e != nil {
				t.Fatalf("shell contract: %v %s", e, b)
			}
			if strings.TrimSpace(string(b)) != "ok" {
				t.Fatal(string(b))
			}
		})
	}
	result := run("config", "env", "exec", "--path", repo, "--profile", "prod", "--", "sh", "-c", `printf '%s\n' "$TOKEN"; printf 'error line\n' >&2`)
	if !strings.Contains(result, `"text":"prod\n"`) {
		t.Fatal(result)
	}
	for _, line := range strings.Split(strings.TrimSpace(result), "\n") {
		var v map[string]any
		if e := json.Unmarshal([]byte(line), &v); e != nil {
			t.Fatal(e)
		}
	}
	pretty := run("config", "env", "exec", "--path", repo, "--output", "pretty", "--", "sh", "-c", "printf rendered")
	if !strings.Contains(pretty, "stdout  rendered") || !strings.Contains(pretty, "exit  0") {
		t.Fatal(pretty)
	}
	marker := filepath.Join(root, "should-not-run")
	bad := exec.Command(bin, "config", "env", "exec", "--path", repo, "--output", "invalid", "--", "touch", marker)
	bad.Env = env
	if e := bad.Run(); e == nil {
		t.Fatal("invalid output accepted")
	}
	if _, e := os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("spawned before validation")
	}

	t.Run("readonly is atomic", func(t *testing.T) {
		put(".env-prod-overrides", "AUDIT_VALUE=changed\nCUSTOM_READONLY=changed\nUID=1234\n")
		for _, shell := range []string{"bash", "zsh"} {
			shellBin, err := exec.LookPath(shell)
			if err != nil {
				t.Logf("%s unavailable", shell)
				continue
			}
			c := exec.Command(shellBin, "-c", `readonly CUSTOM_READONLY=original
AUDIT_VALUE=original
source "$1/.env-load" prod >/dev/null 2>&1 && exit 1
[ "$AUDIT_VALUE" = original ] || exit 2
[ "${XWING_PROJECT_ENV_STATE+x}" != x ] || exit 3
! typeset -f _xwing_project_env_load >/dev/null || exit 4`, "test", repo)
			c.Env = env
			if b, err := c.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", shell, err, b)
			}
		}
		put(".env-prod-overrides", "TOKEN=prod\n")
	})
	t.Run("inherited source arguments", func(t *testing.T) {
		for _, shell := range []string{"bash", "zsh"} {
			shellBin, err := exec.LookPath(shell)
			if err != nil {
				t.Logf("%s unavailable", shell)
				continue
			}
			c := exec.Command(shellBin, "-c", `loader="$1/.env-load"; set -- prod; source "$loader" || exit 1; [ "$TOKEN" = prod ] || exit 2; source "$loader" local || exit 3; [ "$TOKEN" = local ]`, "test", repo)
			c.Env = env
			if b, err := c.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", shell, err, b)
			}
		}
	})
	t.Run("resolved PATH", func(t *testing.T) {
		binDir := filepath.Join(repo, "tools")
		os.MkdirAll(binDir, 0o755)
		os.WriteFile(filepath.Join(binDir, "custom-tool"), []byte("#!/bin/sh\nprintf resolved"), 0o755)
		put(".env-prod-overrides", "PATH=tools\n")
		c := exec.Command(bin, "config", "env", "exec", "--path", repo, "--profile", "prod", "--", "custom-tool")
		for _, item := range env {
			if !strings.HasPrefix(item, "PATH=") {
				c.Env = append(c.Env, item)
			}
		}
		if b, err := c.CombinedOutput(); err != nil || !strings.Contains(string(b), `"text":"resolved"`) {
			t.Fatalf("%v %s", err, b)
		}
		put(".env-prod-overrides", "TOKEN=prod\n")
	})
	t.Run("byte faithful stream", func(t *testing.T) {
		want := append([]byte(strings.Repeat("a", 4095)+"é\n"), 0xff, 0xfe)
		input := filepath.Join(root, "bytes")
		os.WriteFile(input, want, 0o600)
		out := run("config", "env", "exec", "--path", repo, "--", "/bin/cat", input)
		var got []byte
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			var record map[string]any
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatal(err)
			}
			if record["kind"] != "output" {
				continue
			}
			if record["encoding"] == "base64" {
				raw, err := base64.StdEncoding.DecodeString(record["data"].(string))
				if err != nil {
					t.Fatal(err)
				}
				got = append(got, raw...)
			} else {
				got = append(got, record["text"].(string)...)
			}
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("stream corrupted: got %d bytes, want %d", len(got), len(want))
		}
	})
	t.Run("terminal input with structured output", func(t *testing.T) {
		python, err := exec.LookPath("python3")
		if err != nil {
			t.Skip("python3 unavailable for PTY fixture")
		}
		script := `import os, pty, select, signal, sys, time
read_fd, write_fd = os.pipe()
pid, terminal = pty.fork()
if pid == 0:
    os.close(read_fd)
    os.dup2(write_fd, 1)
    os.close(write_fd)
    os.execv(sys.argv[1], [sys.argv[1], "config", "env", "exec", "--path", sys.argv[2], "--", "/bin/sh", "-c", 'read value; printf "received:%s" "$value"'])
os.close(write_fd)
try:
    os.write(terminal, b"hello\n")
    output = b""
    deadline = time.monotonic() + 5
    while time.monotonic() < deadline:
        if select.select([read_fd], [], [], 0.1)[0]:
            data = os.read(read_fd, 8192)
            if not data:
                break
            output += data
    else:
        raise AssertionError("terminal input hung")
    assert b'received:hello' in output, output
    # macOS holds an exiting process on its terminal until the master reads queued output such as the input echo.
    deadline = time.monotonic() + 5
    while True:
        if select.select([terminal], [], [], 0.1)[0]:
            try:
                os.read(terminal, 8192)
            except OSError:
                pass
        done, status = os.waitpid(pid, os.WNOHANG)
        if done:
            break
        if time.monotonic() > deadline:
            raise AssertionError("terminal child did not exit")
    assert os.waitstatus_to_exitcode(status) == 0, status
    pid = 0
finally:
    os.close(terminal)
    if pid:
        os.kill(pid, signal.SIGTERM)
        os.waitpid(pid, 0)
    os.close(read_fd)
`
		c := exec.Command(python, "-c", script, bin, repo)
		c.Env = env
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("PTY input: %v %s", err, b)
		}
	})
	t.Run("cancel child group", func(t *testing.T) {
		pidfile := filepath.Join(root, "child-pid")
		c := exec.Command(bin, "config", "env", "exec", "--path", repo, "--", "/bin/sh", "-c", `trap '' TERM; sleep 60 & echo $! > "$1"; wait`, "test", pidfile)
		c.Env = env
		var output bytes.Buffer
		c.Stdout, c.Stderr = &output, &output
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		defer c.Process.Kill()
		deadline := time.Now().Add(5 * time.Second)
		for {
			if _, err := os.Stat(pidfile); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("child did not start")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := c.Process.Signal(syscall.SIGTERM); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- c.Wait() }()
		select {
		case err := <-done:
			if err == nil || c.ProcessState.ExitCode() != 137 {
				t.Fatalf("exit: %v %s", err, output.String())
			}
		case <-time.After(5 * time.Second):
			t.Fatal("cancellation hung")
		}
		if !strings.Contains(output.String(), `"code":137`) {
			t.Fatal(output.String())
		}
		data, _ := os.ReadFile(pidfile)
		var pid int
		fmt.Sscanf(string(data), "%d", &pid)
		if data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil && !strings.Contains(string(data), ") Z ") {
			t.Fatal("descendant remains running")
		}
	})
	manifest := projectenv.Manifest{Project: "demo", Profiles: []string{"local", "prod"}, Variables: map[string]projectenv.Variable{"REQUIRED_MISSING": {Required: true}}}
	b, _ := yaml.Marshal(manifest)
	os.WriteFile(filepath.Join(repo, projectenv.ManifestName), b, 0o644)
	c := exec.Command(bin, "config", "env", "shell", "--path", repo, "-o", "plain")
	c.Env = env
	stdout, e := c.Output()
	if e == nil || len(stdout) > 0 {
		t.Fatal("missing required produced shell exports")
	}
}
