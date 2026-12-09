package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestInstallTimerSchedulesGCAndMaintenanceWithLaunchd(t *testing.T) {
	bin := buildXwing(t)
	home := tempHome(t)
	tools := t.TempDir()
	calls := filepath.Join(t.TempDir(), "launchctl.log")
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %q\n", calls)
	if err := os.WriteFile(filepath.Join(tools, "launchctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(gitenv.Environ(), "PATH="+tools+":/usr/bin:/bin")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("xwing %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	run("env", "maintain", "--install-timer")
	plist := filepath.Join(home, "Library", "LaunchAgents", "xwing-maintain.plist")
	if out, err := exec.Command("plutil", "-lint", plist).CombinedOutput(); err != nil {
		t.Fatalf("agent is not a valid property list: %v\n%s", err, out)
	}
	extract := func(key, format string) string {
		t.Helper()
		out, err := exec.Command("plutil", "-extract", key, format, "-o", "-", plist).Output()
		if err != nil {
			t.Fatalf("extract %s: %v", key, err)
		}
		return strings.TrimSpace(string(out))
	}
	if got := extract("StartInterval", "raw"); got != "21600" {
		t.Fatalf("StartInterval = %s, want the default six hours", got)
	}
	var program []string
	if err := json.Unmarshal([]byte(extract("ProgramArguments", "json")), &program); err != nil {
		t.Fatal(err)
	}
	if len(program) != 6 || program[4] != bin || !strings.Contains(program[2], "env gc --apply") || !strings.Contains(program[2], "env maintain") {
		t.Fatalf("agent program = %q, want gc --apply then maintain through %s", program, bin)
	}
	logged, err := os.ReadFile(calls)
	if err != nil || !strings.Contains(string(logged), fmt.Sprintf("bootstrap gui/%d %s", os.Getuid(), plist)) {
		t.Fatalf("launchctl calls = %q, %v; want the agent bootstrapped", logged, err)
	}

	scheduled := exec.Command(program[0], program[1:]...)
	scheduled.Env = append(gitenv.Environ(), "PATH="+tools+":/usr/bin:/bin")
	if out, err := scheduled.CombinedOutput(); err != nil {
		t.Fatalf("scheduled run: %v\n%s", err, out)
	}
	report, err := os.ReadFile(program[5])
	if err != nil || (!strings.Contains(string(report), "junk") && !strings.Contains(string(report), "deferred")) {
		t.Fatalf("scheduled log = %q, %v; want the maintenance report or deferral notice", report, err)
	}

	run("env", "maintain", "--remove-timer")
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Fatalf("agent survived removal: %v", err)
	}
	if logged, _ := os.ReadFile(calls); !strings.Contains(string(logged), fmt.Sprintf("bootout gui/%d/xwing-maintain", os.Getuid())) {
		t.Fatalf("launchctl calls = %q; want the agent booted out", logged)
	}
}
