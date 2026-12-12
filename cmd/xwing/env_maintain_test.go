package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestMaintainReportsStorageBudgetInEveryFormat(t *testing.T) {
	for _, mode := range []string{"apply", "dry-run", "partial-error"} {
		t.Run(mode, func(t *testing.T) {
			dryRun, partialError := mode == "dry-run", mode == "partial-error"
			if partialError && os.Geteuid() == 0 {
				t.Skip("root bypasses directory write permissions")
			}
			tempHome(t)
			now := time.Now()
			old := now.Add(-48 * time.Hour)
			candidates := filepath.Join(env.Home(), "candidates")
			writeCandidate := func(name string) (string, int64) {
				t.Helper()
				dir := filepath.Join(candidates, name)
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(dir, "tool")
				if err := os.WriteFile(path, bytes.Repeat([]byte("fixture!"), 1024), 0o600); err != nil {
					t.Fatal(err)
				}
				for _, path := range []string{path, dir} {
					if err := os.Chtimes(path, old, old); err != nil {
						t.Fatal(err)
					}
				}
				var st unix.Stat_t
				if err := unix.Stat(path, &st); err != nil {
					t.Fatal(err)
				}
				if st.Blocks == 0 {
					t.Fatalf("storage fixture has no allocated blocks: %s", path)
				}
				return dir, st.Blocks * 512
			}
			orphan, orphanBytes := writeCandidate("gone")
			wantBefore, wantAfter, wantItems := orphanBytes, int64(0), 1
			blockedTool := filepath.Join(candidates, "blocked", "tool")
			if partialError {
				blocked, blockedBytes := writeCandidate("blocked")
				if err := os.Chmod(blocked, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(blocked, 0o755) })
				wantBefore, wantAfter, wantItems = orphanBytes+blockedBytes, blockedBytes, 2
			}

			limit := wantBefore - 1
			trim, err := env.TrimStorage(now, limit, 0, 24*time.Hour, dryRun)
			if (err != nil) != partialError {
				t.Fatalf("trim error = %v, partial-error = %v", err, partialError)
			}
			report := maintainReport{DryRun: dryRun, Storage: &trim, StorageMax: limit}
			if err != nil {
				report.Warnings = []string{"storage: " + err.Error()}
			}
			for _, format := range []string{"json", "pretty", "plain"} {
				t.Run(format, func(t *testing.T) {
					var output bytes.Buffer
					if err := printMaintainReport(&output, report, format); err != nil {
						t.Fatal(err)
					}
					if format == "json" {
						var summary maintainSummary
						if err := json.Unmarshal(bytes.TrimSpace(output.Bytes()), &summary); err != nil {
							t.Fatal(err)
						}
						s := summary.Storage
						if summary.Kind != "summary" || summary.DryRun != dryRun || summary.StorageMax != limit || s == nil ||
							s.Before != wantBefore || s.After != wantAfter || s.Items != wantItems || s.Removed != 1 || len(s.Dirs) != 3 {
							t.Fatalf("storage summary = %+v, storage %+v", summary, s)
						}
						if partialError && !strings.Contains(strings.Join(summary.Warnings, "\n"), "storage:") {
							t.Fatalf("storage failure missing from warnings: %v", summary.Warnings)
						}
						return
					}
					verb := "removed"
					if dryRun {
						verb = "would remove"
					}
					stdout := output.String()
					if !strings.Contains(stdout, "storage\t") ||
						!strings.Contains(stdout, fmt.Sprintf("%s 1 of %d items; limit %s", verb, wantItems, humanBytes(limit))) ||
						!strings.Contains(stdout, candidates) {
						t.Fatalf("storage text report missing sizes, removals or roots:\n%s", stdout)
					}
					if partialError && !strings.Contains(stdout, "warning\tstorage:") {
						t.Fatalf("storage failure missing from text report:\n%s", stdout)
					}
				})
			}
			if _, err := os.Stat(orphan); dryRun && err != nil || !dryRun && !os.IsNotExist(err) {
				t.Fatalf("orphan after dry-run=%v: %v", dryRun, err)
			}
			if partialError {
				if _, err := os.Stat(blockedTool); err != nil {
					t.Fatalf("blocked candidate payload was not retained: %v", err)
				}
			}
		})
	}
}

func TestMaintenanceDueRecordsABaselineThenWaitsForTimeOrGrowth(t *testing.T) {
	tempHome(t)
	limits := config.Maintenance{GoCacheMaxGB: 40}.WithDefaults()
	now := time.Now()
	disk := uint64(100 * gib)
	used := func(string) uint64 { return disk }

	if maintenanceDue(now, limits, used) {
		t.Fatal("a home without a stamp started a pass instead of recording a baseline")
	}
	if _, err := os.Stat(maintainStampPath()); err != nil {
		t.Fatalf("baseline stamp not written: %v", err)
	}
	if maintenanceDue(now.Add(time.Hour), limits, used) {
		t.Fatal("due an hour after the baseline with no growth")
	}
	if !maintenanceDue(now.Add(6*time.Hour), limits, used) {
		t.Fatal("not due once the interval passed")
	}

	if err := writeMaintainStamp(maintainStamp{At: now, GoCacheBytes: 32 * gib, DiskUsed: uint64(100 * gib)}); err != nil {
		t.Fatal(err)
	}
	disk = uint64(107 * gib)
	if maintenanceDue(now.Add(time.Minute), limits, used) {
		t.Fatal("due while the cache estimate (39GB) is under its limit")
	}
	disk = uint64(109 * gib)
	if !maintenanceDue(now.Add(time.Minute), limits, used) {
		t.Fatal("not due once disk growth puts the cache estimate (41GB) over its limit")
	}

	if err := writeMaintainStamp(maintainStamp{At: now, GoCacheBytes: 39 * gib, DiskUsed: uint64(120 * gib)}); err != nil {
		t.Fatal(err)
	}
	disk = uint64(95 * gib)
	if maintenanceDue(now.Add(time.Minute), limits, used) {
		t.Fatal("due after other storage was freed")
	}
	stamp, _ := readMaintainStamp()
	if !stamp.At.Equal(now) || stamp.GoCacheBytes != 39*gib || stamp.DiskUsed != uint64(95*gib) {
		t.Fatalf("shrink did not rebase only the disk baseline: %+v", stamp)
	}
	if maintenanceDue(now.Add(90*time.Second), limits, func(string) uint64 { return 0 }) {
		t.Fatal("failed disk measurement triggered maintenance")
	}
	if failed, _ := readMaintainStamp(); failed.DiskUsed != stamp.DiskUsed || !failed.At.Equal(stamp.At) {
		t.Fatalf("failed measurement changed the baseline: %+v", failed)
	}
	disk = uint64(97 * gib)
	if !maintenanceDue(now.Add(2*time.Minute), limits, used) {
		t.Fatal("cache growth after freed storage did not count from the new floor")
	}
	if maintenanceDue(now.Add(time.Hour), limits, func(string) uint64 { return uint64(95 * gib) }) {
		t.Fatal("rebased baseline moved the timer")
	}
	if !maintenanceDue(now.Add(6*time.Hour), limits, used) {
		t.Fatal("rebased baseline delayed the timer")
	}
}

func TestMaintainTimerPathKeepsOnlyXwingGoDockerAndSystemDirs(t *testing.T) {
	shims := t.TempDir()
	script := "#!/bin/sh\n[ \"$1 $2\" = \"env GOROOT\" ] && echo /opt/asdf/installs/golang/1.25.1/go\n"
	if err := os.WriteFile(filepath.Join(shims, "go"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shims+":/mnt/c/Windows/System32:/usr/bin:/bin")

	goBin := goToolchainBin()
	if goBin != "/opt/asdf/installs/golang/1.25.1/go/bin" {
		t.Fatalf("go toolchain bin = %q, want the GOROOT the shim reports", goBin)
	}
	service, _ := maintainUnits("/home/me/go/bin/xwing", timerPath("/home/me/go/bin/xwing", goBin, "/home/me/.local/bin"), "", 6)
	want := `Environment="PATH=/home/me/go/bin:/opt/asdf/installs/golang/1.25.1/go/bin:/home/me/.local/bin:/usr/local/bin:/usr/bin:/bin"`
	if !strings.Contains(service, want) {
		t.Fatalf("service PATH is not minimal:\n%s", service)
	}
	if strings.Contains(service, "/mnt/c") || strings.Contains(service, shims) {
		t.Fatalf("service copied the interactive PATH:\n%s", service)
	}
	gc, pass := strings.Index(service, `ExecStart=-"/home/me/go/bin/xwing" env gc --apply`), strings.Index(service, `ExecStart="/home/me/go/bin/xwing" env maintain`)
	if gc < 0 || pass < gc {
		t.Fatalf("service does not run gc, tolerating its failure, before the pass:\n%s", service)
	}
	if strings.Contains(service, "--defer-when-busy") || !strings.Contains(service, "Nice=10") || !strings.Contains(service, "IOSchedulingClass=idle") {
		t.Fatalf("scheduled pass must run at low priority instead of deferring:\n%s", service)
	}
	if strings.Contains(maintainAgentScript, "--defer-when-busy") {
		t.Fatalf("launchd agent defers its pass: %s", maintainAgentScript)
	}
	if got := timerPath("/usr/local/bin/xwing", "", "/usr/bin"); got != "/usr/local/bin:/usr/bin:/bin" {
		t.Fatalf("timer PATH without go = %q", got)
	}
}

func TestFreeSpaceWarningIsAdvisoryAndOptIn(t *testing.T) {
	dir := t.TempDir()
	free := func(avail uint64) func(string) (uint64, error) {
		return func(string) (uint64, error) { return avail, nil }
	}
	for _, tc := range []struct {
		name   string
		limits config.Maintenance
		free   func(string) (uint64, error)
		want   string
	}{
		{"disabled without threshold", config.Maintenance{FreeSpacePath: dir}, free(0), ""},
		{"disabled with negative threshold", config.Maintenance{FreeSpaceWarnGB: -1, FreeSpacePath: dir}, free(0), ""},
		{"ample free space", config.Maintenance{FreeSpaceWarnGB: 20, FreeSpacePath: dir}, free(uint64(20 * gib)), ""},
		{"below threshold", config.Maintenance{FreeSpaceWarnGB: 20, FreeSpacePath: dir}, free(uint64(19*gib + gib/2)), "19.5 GiB free"},
		{"threshold beyond any disk", config.Maintenance{FreeSpaceWarnGB: math.MaxInt, FreeSpacePath: dir}, free(math.MaxUint64), "GiB free"},
		{"missing path", config.Maintenance{FreeSpaceWarnGB: 20}, free(0), "free_space_path"},
		{"relative path", config.Maintenance{FreeSpaceWarnGB: 20, FreeSpacePath: "mnt/c"}, free(0), "absolute"},
		{"unreadable path", config.Maintenance{FreeSpaceWarnGB: 20, FreeSpacePath: filepath.Join(dir, "gone")}, freeSpace, "cannot measure"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := freeSpaceWarning(tc.limits, tc.free)
			if tc.want == "" && got != "" || !strings.Contains(got, tc.want) {
				t.Fatalf("warning = %q, want %q", got, tc.want)
			}
		})
	}
	if avail, err := freeSpace(dir); err != nil || avail == 0 {
		t.Fatalf("free space of a real directory = %d, %v", avail, err)
	}
}

func TestFreeSpaceWarningCoversOnlyCommandsThatAddDisk(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"env", "exec", "--repo", "/r", "--", "go", "test"}, true},
		{[]string{"env", "create", "--name", "x"}, true},
		{[]string{"app", "build"}, true},
		{[]string{"tool", "install", "sparkwing"}, true},
		{[]string{"env", "exec", "--help"}, false},
		{[]string{"env", "status"}, false},
		{[]string{"env", "maintain"}, false},
		{[]string{"env", "reclaim", "--apply"}, false},
		{[]string{"env", "delete", "1"}, false},
		{[]string{"env", "land"}, false},
		{[]string{"env"}, false},
		{[]string{"info"}, false},
	} {
		if got := addsDisk(tc.args[0], tc.args[1:]); got != tc.want {
			t.Errorf("addsDisk(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestFreeSpaceWarningLeavesCommandResultIntact(t *testing.T) {
	bin := buildXwing(t)
	root := t.TempDir()
	repo := initWorkspaceRepo(t, filepath.Join(root, "app"))
	cfg := filepath.Join(root, "config.yaml")
	body := fmt.Sprintf("repositories: {}\nmaintenance:\n  free_space_warn_gb: %d\n  free_space_path: %s\n", math.MaxInt, root)
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	processEnv := append(gitenv.Environ(),
		"HOME="+root,
		"XWING_HOME="+filepath.Join(root, "xwing-home"),
		"XWING_CONFIG="+cfg,
		"XWING_SOURCE_DIR="+root,
	)
	run := func(args ...string) (stdout, stderr string, code int) {
		t.Helper()
		var out, errOut strings.Builder
		c := exec.Command(bin, args...)
		c.Dir, c.Env, c.Stdout, c.Stderr = root, processEnv, &out, &errOut
		err := c.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			code = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		return out.String(), errOut.String(), code
	}

	stdout, stderr, code := run("env", "create", "--name", "space", "--freshness", "off", "-o", "json")
	var created struct {
		Session env.Session `json:"session"`
	}
	if code != 0 || json.Unmarshal([]byte(stdout), &created) != nil {
		t.Fatalf("create exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "warning: "+root) {
		t.Fatalf("create stderr lacks the free space warning: %q", stderr)
	}
	if _, stderr, code = run("env", "add", "--session", created.Session.ID, "--repo", repo, "--branch", "space", "-o", "json"); code != 0 {
		t.Fatalf("add exit %d: %s", code, stderr)
	}
	for _, want := range []int{0, 23} {
		stdout, stderr, code = run("env", "exec", "--session", created.Session.ID, "--", "sh", "-c", fmt.Sprintf("printf payload; exit %d", want))
		if code != want || stdout != "payload" || !strings.Contains(stderr, "GiB free") {
			t.Fatalf("exec exit %d (want %d), stdout %q, stderr %q", code, want, stdout, stderr)
		}
	}
	if _, stderr, _ = run("env", "status", "--session", created.Session.ID); strings.Contains(stderr, "GiB free") {
		t.Fatalf("status warned: %q", stderr)
	}
}

func TestMaintainBusyReasonDefersOnLoadOrSparkwing(t *testing.T) {
	idleLoad := func() (float64, bool) { return 1.0, true }
	highLoad := func() (float64, bool) { return 9.0, true }
	idleQueue := func(context.Context) ([]byte, error) {
		return []byte(`{"resources":[{"held":0}],"expected_clear_ms":0}`), nil
	}
	heldQueue := func(context.Context) ([]byte, error) {
		return []byte(`{"resources":[{"held":2}],"expected_clear_ms":0}`), nil
	}
	queuedQueue := func(context.Context) ([]byte, error) {
		return []byte(`{"resources":[{"held":0}],"expected_clear_ms":5000}`), nil
	}
	waitersQueue := func(context.Context) ([]byte, error) {
		return []byte(`{"resources":[{"held":0}],"waiters":[{"run_id":"r1"}]}`), nil
	}
	missingQueue := func(context.Context) ([]byte, error) {
		return nil, errors.New("not installed")
	}

	if reason := maintainBusyReason(context.Background(), idleLoad, 10, idleQueue); reason != "" {
		t.Fatalf("idle machine deferred: %q", reason)
	}
	if reason := maintainBusyReason(context.Background(), idleLoad, 10, missingQueue); reason != "" {
		t.Fatalf("missing sparkwing deferred: %q", reason)
	}
	if reason := maintainBusyReason(context.Background(), highLoad, 10, idleQueue); !strings.Contains(reason, "host load") {
		t.Fatalf("high load reason = %q, want host load deferral", reason)
	}
	if reason := maintainBusyReason(context.Background(), idleLoad, 10, heldQueue); !strings.Contains(reason, "sparkwing") {
		t.Fatalf("held work reason = %q, want sparkwing deferral", reason)
	}
	if reason := maintainBusyReason(context.Background(), idleLoad, 10, queuedQueue); !strings.Contains(reason, "sparkwing") {
		t.Fatalf("queued work reason = %q, want sparkwing deferral", reason)
	}
	if reason := maintainBusyReason(context.Background(), idleLoad, 10, waitersQueue); !strings.Contains(reason, "sparkwing") {
		t.Fatalf("waiters reason = %q, want sparkwing deferral", reason)
	}
}

func TestRunMaintenanceDefersWithoutUpdatingStamp(t *testing.T) {
	tempHome(t)
	limits := config.Maintenance{}.WithDefaults()
	report := runMaintenanceWithBusyCheck(
		context.Background(),
		limits,
		maintainOptions{DeferWhenBusy: true, SkipIdle: true},
		func(context.Context) string { return "sparkwing has admitted work" },
	)
	if report.Deferred != "sparkwing has admitted work" {
		t.Fatalf("deferred = %q, want sparkwing deferral", report.Deferred)
	}
	if _, err := os.Stat(maintainStampPath()); !os.IsNotExist(err) {
		t.Fatalf("deferred run wrote maintain stamp: %v", err)
	}
}

func TestMaintainTimerInstalledDetectsInstalledTimer(t *testing.T) {
	home := tempHome(t)
	prev := maintainTimerLoadedCheck
	t.Cleanup(func() { maintainTimerLoadedCheck = prev })
	loaded := false
	maintainTimerLoadedCheck = func() bool { return loaded }

	if maintainTimerInstalled() {
		t.Fatal("fresh temp home reported timer installed")
	}
	agentPath, err := maintainAgentPath()
	if err != nil {
		t.Fatal(err)
	}
	systemdDir := filepath.Join(home, ".config", "systemd", "user")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	for _, path := range []string{agentPath, filepath.Join(systemdDir, maintainUnit+".timer")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("installed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if maintainTimerInstalled() {
		t.Fatal("unloaded timer file falsely reported timer installed")
	}
	loaded = true
	if !maintainTimerInstalled() {
		t.Fatal("installed and loaded timer not detected")
	}
}
