//go:build unix

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestStorageCommandsReportUnreadableEntriesAndFailOnlyWhenChangingFiles(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks require an unprivileged user")
	}
	bin := buildXwing(t)
	tempHome(t)
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("XWING_CONFIG", cfgPath)
	if err := os.WriteFile(cfgPath, []byte("maintenance:\n  storage_max_gb: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	malformedEnv := filepath.Join(env.SessionsRoot(), "853b4e74b575e64a")
	if err := os.MkdirAll(malformedEnv, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(malformedEnv, ".xwing"), []byte("{{{ not yaml"), 0o600); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(env.Home(), "candidates", "gone", "locked")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	tools := t.TempDir()
	for name, script := range map[string]string{
		"go":     "#!/bin/sh\nprintf '%s\\n' \"$GOCACHE\"\n",
		"docker": "#!/bin/sh\nexit 1\n",
	} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOCACHE", t.TempDir())

	maintain := func(args ...string) (string, string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), runTimeout(t))
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, append([]string{"env", "maintain"}, args...)...)
		cmd.Env = gitenv.Environ()
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}

	out, stderr, err := maintain("--dry-run", "-o", "plain")
	if err != nil {
		t.Fatalf("a report-only pass fails on unreadable storage: %v\n%s%s", err, out, stderr)
	}
	wants := []string{
		"storage\tat least ",
		"limit state unknown: 1 entry could not be measured",
		"unreadable\t" + locked + "\tpermission denied; you own it; to make it readable: chmod -R u+rwX '" + locked + "'",
	}
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Fatalf("dry run missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "within limit 1.0GB") {
		t.Fatalf("an unmeasured total was reported within the limit:\n%s", out)
	}

	out, _, err = maintain("--dry-run", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var summary maintainSummary
	if err := json.Unmarshal([]byte(lines[0]), &summary); err != nil || summary.Storage == nil || summary.Storage.Measured || summary.Unreadable != 2 {
		t.Fatalf("summary = %+v: %v\n%s", summary, err, out)
	}
	foundLocked := false
	for _, line := range lines[1:] {
		var rec unreadableRecord
		if err := json.Unmarshal([]byte(line), &rec); err == nil && rec.Kind == "unreadable" && rec.Path == locked {
			foundLocked = true
		}
	}
	if !foundLocked {
		t.Fatalf("missing unreadable record for %s in:\n%s", locked, out)
	}

	out, stderr, err = maintain("-o", "plain")
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 || !strings.Contains(stderr, "2 entries could not be read") {
		t.Fatalf("a pass that changes files must fail on unreadable storage: %v\n%s%s", err, out, stderr)
	}
	if _, err := os.Lstat(locked); err != nil {
		t.Fatalf("unreadable storage removed: %v", err)
	}

	release, err := lockMaintenance()
	if err != nil {
		t.Fatal(err)
	}
	out, stderr, err = maintain("-o", "plain")
	release()
	if err != nil || out != "" || !strings.Contains(stderr, "another maintenance pass is running; this pass is skipped") {
		t.Fatalf("a pass blocked by a running one must succeed quietly: %v\n%s%s", err, out, stderr)
	}

	opts := env.ReclaimOptions{Now: time.Now()}
	var report strings.Builder
	if err := runEnvReclaim(&report, opts, false, "plain"); err != nil || !strings.Contains(report.String(), "1 entry could not be read") {
		t.Fatalf("reclaim preview: %v\n%s", err, &report)
	}
	if err := runEnvReclaim(&report, opts, true, "plain"); err == nil || !strings.Contains(err.Error(), "1 entry could not be read") {
		t.Fatalf("reclaim --apply ignored unreadable entries: %v", err)
	}
	if err := runEnvGC(&report, env.LifecycleOptions{Now: time.Now()}, false, "plain"); err != nil {
		t.Fatalf("gc preview: %v", err)
	}
	if err := runEnvGC(&report, env.LifecycleOptions{Now: time.Now()}, true, "plain"); err == nil {
		t.Fatal("gc --apply ignored an unreadable archive")
	}
}
