package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestEnvShowHonorsOutputFlagForms(t *testing.T) {
	bin := buildXwing(t)
	tempHome(t)
	session, _, err := env.CreateSession("show-output", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	for _, flags := range [][]string{{"-o=pretty"}, {"--output=pretty"}, {"--output", "pretty"}} {
		args := append([]string{"env", "show", "--session", session.ID}, flags...)
		stdout, err := applicationCLI(t, bin, args...)
		if err != nil || json.Valid(stdout) || !strings.Contains(string(stdout), "show-output") {
			t.Fatalf("show %v: %v: %s", flags, err, stdout)
		}
	}
}

func TestSwitchEditSelectsTheChosenSession(t *testing.T) {
	tempHome(t)
	for _, name := range []string{"first", "second"} {
		if _, _, err := env.CreateSession(name, "", env.FreshnessOff, env.PublishedDeny); err != nil {
			t.Fatal(err)
		}
	}
	bin := t.TempDir()
	marker := filepath.Join(bin, "edited")
	scripts := map[string]string{
		"fzf":    "#!/bin/sh\nIFS= read -r line\nprintf 'ctrl-e\\n%s\\n' \"$line\"\n",
		"editor": "#!/bin/sh\nprintf '%s' \"$1\" > \"$XWING_TEST_EDIT_TARGET\"\n",
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("EDITOR", filepath.Join(bin, "editor"))
	t.Setenv("XWING_TEST_EDIT_TARGET", marker)
	if err := cmdSwitch([]string{"--output", "pretty"}); err != nil {
		t.Fatal(err)
	}
	path, err := os.ReadFile(marker)
	if err != nil || !strings.HasSuffix(string(path), "/.xwing") {
		t.Fatalf("selected manifest did not reach editor: %q, %v", path, err)
	}
}

func TestRootRejectsRetiredCommands(t *testing.T) {
	bin := buildXwing(t)
	for _, command := range []string{"set", "adopt", "run", "runs", "build", "test", "install", "commands", "land", "show", "find", "recent", "refresh", "enter", "add", "cp", "profile", "shell-init", "completion", "up", "down", "status", "logs", "mcp"} {
		_, stderr, code := runXwing(t, bin, command)
		if code != 2 || !strings.Contains(stderr, "unknown command") {
			t.Errorf("retired %s: code=%d stderr=%s", command, code, stderr)
		}
	}
}

func TestEnvCreatePrettyShowsNumberAndRoot(t *testing.T) {
	bin := buildXwing(t)
	for _, flags := range [][]string{{"-o", "pretty"}, {"--output", "pretty"}, {"--output=pretty"}} {
		home := t.TempDir()
		args := append([]string{"env", "create", "--name", "readable"}, flags...)
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_CONFIG="+filepath.Join(home, "config.yaml"), "XWING_SOURCE_DIR="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("create: %v: %s", err, out)
		}
		if !strings.Contains(string(out), "#001") || !strings.Contains(string(out), filepath.Join(home, "envs", "1")) {
			t.Fatalf("creation omitted number or root: %s", out)
		}
		if _, err := os.Stat(filepath.Join(home, "envs", "1", ".xwing")); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEnvArchiveHelpAndOutputModes(t *testing.T) {
	bin := buildXwing(t)
	home := t.TempDir()
	run := func(args ...string) ([]byte, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+home, "XWING_CONFIG="+filepath.Join(home, "config.yaml"), "XWING_SOURCE_DIR="+home)
		return cmd.CombinedOutput()
	}
	out, err := run("env", "archive", "--session", "missing", "--help", "--output=json")
	var help struct{ Kind, Text string }
	if err != nil || json.Unmarshal(out, &help) != nil || help.Kind != "help" || !strings.Contains(help.Text, "--run-hooks") {
		t.Fatalf("archive help: %v: %s", err, out)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("archive help created state: %v, %v", entries, err)
	}
	if out, err := run("env", "archive", "--output=invalid", "--help"); err == nil {
		t.Fatalf("archive help accepted invalid output: %s", out)
	}
	for _, mode := range []string{"json", "plain"} {
		out, err = run("env", "create", "--name", mode, "--output=json")
		var created struct{ Session env.Session }
		if err != nil || json.Unmarshal(out, &created) != nil || created.Session.ID == "" {
			t.Fatalf("create archive fixture: %v: %s", err, out)
		}
		out, err = run("env", "archive", "--session", created.Session.ID, "--output", mode)
		if err != nil {
			t.Fatalf("archive: %v: %s", err, out)
		}
		want := created.Session.Path
		if mode == "plain" {
			if strings.TrimSpace(string(out)) != want {
				t.Fatalf("plain archive path: %s", out)
			}
		} else {
			var record struct{ Kind, ID, Path, Status string }
			if json.Unmarshal(out, &record) != nil || record.ID != created.Session.ID || record.Path != want || record.Status != "archived" {
				t.Fatalf("archive identity: %s", out)
			}
		}
	}
}

func TestAppChildHelpIsNotGroupHelp(t *testing.T) {
	bin := buildXwing(t)
	stdout, stderr, code := runXwing(t, bin, "app", "run", "--help")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "--detach") || strings.Contains(stdout, "Application workflows declared") {
		t.Fatalf("child help: code=%d stdout=%s stderr=%s", code, stdout, stderr)
	}
}

func TestRootHelpOutputModes(t *testing.T) {
	bin := buildXwing(t)
	for _, args := range [][]string{{"--help"}, {"help", "--output=json"}, {"--output", "json", "--help"}} {
		stdout, stderr, code := runXwing(t, bin, args...)
		var record struct{ Kind, Text string }
		if code != 0 || stderr != "" || json.Unmarshal([]byte(stdout), &record) != nil || record.Kind != "help" || !strings.Contains(record.Text, "app") {
			t.Fatalf("help %v: %d %s %s", args, code, stdout, stderr)
		}
	}
	stdout, stderr, code := runXwing(t, bin, "--help", "--output", "plain")
	if code != 0 || stderr != "" || !strings.HasPrefix(stdout, "xwing -") {
		t.Fatalf("plain help: %d %s %s", code, stdout, stderr)
	}
	for _, mode := range []string{"", "bad", "human"} {
		stdout, stderr, code := runXwing(t, bin, "--help", "--output", mode)
		if code == 0 || stdout != "" || !strings.Contains(stderr, "valid formats") {
			t.Fatalf("invalid mode %q: %d %s %s", mode, code, stdout, stderr)
		}
	}
}

func TestRootHelpOnPTY(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 needed for PTY fixture")
	}
	bin := buildXwing(t)
	script := `import errno,os,pty,subprocess,sys
master,slave=pty.openpty()
p=subprocess.Popen(sys.argv[1:],stdin=subprocess.DEVNULL,stdout=slave,stderr=slave)
os.close(slave)
try:
 while True:
  try: data=os.read(master,65536)
  except OSError as e:
   if e.errno==errno.EIO: break
   raise
  if not data: break
  sys.stdout.buffer.write(data)
finally: os.close(master)
sys.exit(p.wait())
`
	for _, mode := range []string{"", "json"} {
		args := []string{"-c", script, bin, "--help"}
		if mode != "" {
			args = append(args, "--output", mode)
		}
		out, err := exec.Command(python, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("PTY help: %v: %s", err, out)
		}
		if mode == "json" && !json.Valid(out) || mode == "" && !strings.HasPrefix(string(out), "xwing -") {
			t.Fatalf("PTY mode %q: %s", mode, out)
		}
	}
}
