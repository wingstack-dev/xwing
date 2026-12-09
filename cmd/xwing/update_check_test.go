package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

func TestUpdateCheckMapsLocalSourceAndDirtyStates(t *testing.T) {
	clean, dirty := false, true
	for _, test := range []struct {
		state string
		dirty *bool
		want  string
	}{{"same_revision", &clean, "current"}, {"same_revision", &dirty, "unknown"}, {"source_ahead", &clean, "update_available"}, {"source_behind", &clean, "ahead"}, {"diverged", &clean, "diverged"}, {"unavailable", nil, "unknown"}} {
		got := updateComparison(versionReport{Tool: "xwing", Version: "fixture", Commit: strings.Repeat("a", 40), Executable: "/fixture/bin", Check: &versionCheck{SourcePath: "/fixture/source", State: test.state, SourceDirty: test.dirty}})
		if got.Status != test.want || got.Strategy != "source" || got.Target != "cli" || got.Available.Path != "/fixture/source" {
			t.Fatalf("%s: %+v", test.state, got)
		}
	}
}

func TestUpdateCheckRefusesHiddenIndexStateWithoutMutation(t *testing.T) {
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			dir, revision := versionFixture(t)
			versionFixtureGit(t, dir, "update-index", flag, "go.mod")
			body, err := os.ReadFile(filepath.Join(dir, "go.mod"))
			if err != nil {
				t.Fatal(err)
			}
			if err = os.WriteFile(filepath.Join(dir, "go.mod"), append(body, []byte("// hidden change\n")...), 0o600); err != nil {
				t.Fatal(err)
			}
			before := versionTree(t, dir)
			result := checkVersionSource(dir, revision, false)
			if result.State != "unavailable" || !strings.Contains(result.Reason, "skip-worktree") {
				t.Fatalf("hidden state accepted: %+v", result)
			}
			if !reflect.DeepEqual(before, versionTree(t, dir)) {
				t.Fatal("check rewrote hidden index/source state")
			}
		})
	}
	dir, _ := versionFixture(t)
	destination := t.TempDir()
	result := checkVersionSource(dir, "--output="+filepath.Join(destination, "unexpected"), false)
	if result.State != "unavailable" {
		t.Fatalf("unsafe revision accepted: %+v", result)
	}
	entries, err := os.ReadDir(destination)
	if err != nil || len(entries) != 0 {
		t.Fatal("revision input wrote output", err)
	}
}

func TestUpdateCheckBinaryStatusesAndReadOnlyContract(t *testing.T) {
	source, first := versionFixture(t)
	versionFixtureGit(t, source, "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "second")
	second := versionFixtureGit(t, source, "rev-parse", "HEAD")
	binary := filepath.Join(t.TempDir(), "xwing")
	build := exec.Command("go", "build", "-ldflags", "-s -w -X github.com/wingstack-dev/xwing/internal/buildmeta.artifactIdentity=xwing-build-identity:"+second+":false:end", "-o", binary, ".")
	build.Env = append(os.Environ(), "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build check fixture: %v %s", err, out)
	}
	invoker := filepath.Join(t.TempDir(), "invoker")
	artifact, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(invoker, artifact, 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	outside := t.TempDir()
	ambient := append(os.Environ(), "HOME="+home, "GOBIN="+filepath.Dir(binary), "XDG_CONFIG_HOME="+filepath.Join(home, "config"), "XWING_SOURCE_DIR="+source, "XWING_HOME="+filepath.Join(home, "xwing"))
	run := func(want string, code int, args ...string) {
		t.Helper()
		before := versionTree(t, source)
		homeBefore := versionTree(t, home)
		cmd := exec.Command(invoker, args...)
		cmd.Dir = outside
		cmd.Env = ambient
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		actual := 0
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			actual = exit.ExitCode()
		} else if err != nil {
			t.Fatal(err)
		}
		if actual != code || stderr.Len() != 0 {
			t.Fatalf("%v: exit%d error%v stderr%s", args, actual, err, stderr.String())
		}
		var report updateCheckReport
		if json.Unmarshal(output, &report) != nil || report.Status != want || report.Available.Path != source || report.Installed.Path != binary || bytes.Count(output, []byte("\n")) != 1 {
			t.Fatalf("%v: %s", args, output)
		}
		if !reflect.DeepEqual(before, versionTree(t, source)) || !reflect.DeepEqual(homeBefore, versionTree(t, home)) {
			t.Fatal("read-only command changed source or home")
		}
	}
	run("current", 0, "update", "--check", "--output=json")
	versionFixtureGit(t, source, "checkout", "--detach", "-q", first)
	run("ahead", 0, "--output=json", "update", "--check")
	versionFixtureGit(t, source, "checkout", "--detach", "-q", second)
	versionFixtureGit(t, source, "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "third")
	run("update_available", 1, "update", "--check", "-o=json")
	versionFixtureGit(t, source, "checkout", "--detach", "-q", first)
	if err := os.WriteFile(filepath.Join(source, "branch"), []byte("branch"), 0o600); err != nil {
		t.Fatal(err)
	}
	versionFixtureGit(t, source, "add", "branch")
	versionFixtureGit(t, source, "-c", "core.hooksPath=/dev/null", "commit", "-qm", "diverged")
	run("diverged", 2, "update", "--check")
	versionFixtureGit(t, source, "checkout", "--detach", "-q", second)
	if err := os.WriteFile(filepath.Join(source, "dirty"), []byte("dirty"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("unknown", 2, "update", "--check")

	if err = os.Remove(filepath.Join(source, "dirty")); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(binary); err != nil {
		t.Fatal(err)
	}
	run("update_available", 1, "update", "--check")
	marker := filepath.Join(filepath.Dir(binary), "executed")
	if err = os.WriteFile(binary, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run("unknown", 2, "update", "--check")
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("check executed opaque installed artifact")
	}
	for _, args := range [][]string{{"update", "--check", "--to", "HEAD"}, {"update", "--check", "--yes"}, {"update", "--check", "--output=bad"}, {"update", "--help", "--output="}, {"update", "--to="}, {"version", "--check"}} {
		before := versionTree(t, source)
		cmd := exec.Command(invoker, args...)
		cmd.Env = ambient
		cmd.Dir = outside
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		if err == nil || len(output) != 0 || stderr.Len() == 0 {
			t.Fatalf("invalid arguments accepted: %v %s", args, output)
		}
		if !reflect.DeepEqual(before, versionTree(t, source)) {
			t.Fatal("invalid arguments changed source")
		}
	}
	plain := exec.Command(invoker, "update", "--check", "--output=plain")
	plain.Env = ambient
	out, _ := plain.Output()
	if string(out) != "unknown\n" {
		t.Fatalf("plain status: %q", out)
	}
}

func TestVersionCheckRejectsRewrittenHistoryAndWrongWorktree(t *testing.T) {
	for _, kind := range []string{"replacement", "graft", "worktree"} {
		t.Run(kind, func(t *testing.T) {
			source, first := versionFixture(t)
			versionFixtureGit(t, source, "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "next")
			second := versionFixtureGit(t, source, "rev-parse", "HEAD")
			switch kind {
			case "replacement":
				versionFixtureGit(t, source, "replace", first, second)
			case "graft":
				if err := os.WriteFile(filepath.Join(source, ".git", "info", "grafts"), []byte(second+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "worktree":
				versionFixtureGit(t, source, "config", "core.worktree", t.TempDir())
			}
			before := versionTree(t, source)
			got := checkVersionSource(source, second, false)
			if got.State != "unavailable" || got.Reason == "" {
				t.Fatalf("rewritten history/worktree accepted: %+v", got)
			}
			if !reflect.DeepEqual(before, versionTree(t, source)) {
				t.Fatal("check changed history or source")
			}
		})
	}
}

func TestSourceModuleReaderRejectsSpecialAndOversizedFiles(t *testing.T) {
	for _, kind := range []string{"directory", "fifo", "symlink", "large"} {
		t.Run(kind, func(t *testing.T) {
			source, head := versionFixture(t)
			path := filepath.Join(source, "go.mod")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			var err error
			switch kind {
			case "directory":
				err = os.Mkdir(path, 0o700)
			case "fifo":
				err = syscall.Mkfifo(path, 0o600)
			case "symlink":
				err = os.Symlink(os.DevNull, path)
			case "large":
				err = os.WriteFile(path, []byte(strings.Repeat("x", 1024*1024+1)), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := checkVersionSource(source, head, false); got.State != "unavailable" {
				t.Fatalf("invalid module declaration accepted: %+v", got)
			}
		})
	}
}
