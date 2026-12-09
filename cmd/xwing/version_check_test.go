package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func versionFixtureGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	// safety: fixture setup is not an update check, so it runs without the check's time budget.
	out, err := versionGitContext(context.Background(), dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return out
}

func versionFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	versionFixtureGit(t, dir, "init", "-q")
	versionFixtureGit(t, dir, "config", "user.name", "fixture")
	versionFixtureGit(t, dir, "config", "user.email", "fixture@example.invalid")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module github.com/wingstack-dev/xwing\n\ngo 1.25\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	versionFixtureGit(t, dir, "add", "go.mod")
	versionFixtureGit(t, dir, "-c", "core.hooksPath=/dev/null", "commit", "-qm", "initial")
	return dir, versionFixtureGit(t, dir, "rev-parse", "HEAD")
}

func TestVersionCheckRelationships(t *testing.T) {
	dir, first := versionFixture(t)
	if got := checkVersionSource(dir, first, false); got.State != "same_revision" || got.SourceDirty == nil || *got.SourceDirty {
		t.Fatalf("same: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "next"), []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	versionFixtureGit(t, dir, "add", "next")
	versionFixtureGit(t, dir, "-c", "core.hooksPath=/dev/null", "commit", "-qm", "second")
	second := versionFixtureGit(t, dir, "rev-parse", "HEAD")
	if got := checkVersionSource(dir, first, false); got.State != "source_ahead" || got.Ahead != 1 || got.Behind != 0 {
		t.Fatalf("ahead: %+v", got)
	}
	versionFixtureGit(t, dir, "checkout", "--detach", "-q", first)
	if got := checkVersionSource(dir, second, false); got.State != "source_behind" || got.Behind != 1 {
		t.Fatalf("behind: %+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "other"), []byte("branch"), 0o600); err != nil {
		t.Fatal(err)
	}
	versionFixtureGit(t, dir, "add", "other")
	versionFixtureGit(t, dir, "-c", "core.hooksPath=/dev/null", "commit", "-qm", "branch")
	if got := checkVersionSource(dir, second, false); got.State != "diverged" || got.Ahead != 1 || got.Behind != 1 {
		t.Fatalf("diverged: %+v", got)
	}
	for _, tc := range []struct {
		commit string
		dirty  bool
	}{{"", false}, {first, true}, {"0123456789012345678901234567890123456789", false}} {
		if got := checkVersionSource(dir, tc.commit, tc.dirty); got.State != "unavailable" || got.Reason == "" {
			t.Fatalf("unavailable: %+v", got)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "untracked"), []byte("dirty"), 0o600); err != nil {
		t.Fatal(err)
	}
	head := versionFixtureGit(t, dir, "rev-parse", "HEAD")
	if got := checkVersionSource(dir, head, false); got.State != "same_revision" || got.SourceDirty == nil || !*got.SourceDirty {
		t.Fatalf("dirty source: %+v", got)
	}
}

func TestVersionCheckDoesNotWriteOrLaunchMonitor(t *testing.T) {
	dir, commit := versionFixture(t)
	marker := filepath.Join(t.TempDir(), "monitor-called")
	script := filepath.Join(t.TempDir(), "monitor")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	versionFixtureGit(t, dir, "config", "core.fsmonitor", script)
	before := versionTree(t, dir)
	got := checkVersionSource(dir, commit, false)
	if got.State != "same_revision" {
		t.Fatalf("check: %+v", got)
	}
	if !reflect.DeepEqual(versionTree(t, dir), before) {
		t.Fatal("check changed source files or timestamps")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("filesystem monitor executed: %v", err)
	}
	versionFixtureGit(t, dir, "config", "remote.test.promisor", "true")
	if got := checkVersionSource(dir, commit, false); got.State != "unavailable" {
		t.Fatalf("partial clone check: %+v", got)
	}
}

type versionFile struct {
	Body     string
	Modified int64
}

func versionTree(t *testing.T, root string) map[string]versionFile {
	t.Helper()
	out := map[string]versionFile{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		out[path] = versionFile{string(body), info.ModTime().UnixNano()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestVersionSourceModule(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{"module github.com/wingstack-dev/xwing\n", true},
		{"module \"github.com/wingstack-dev/xwing\" // source\n", true},
		{"// module github.com/wingstack-dev/xwing\nmodule wrong\n", false},
		{"module wrong\n// module github.com/wingstack-dev/xwing\n", false},
	} {
		if got := versionSourceModule(tc.body, "github.com/wingstack-dev/xwing"); got != tc.want {
			t.Fatalf("%q = %v", tc.body, got)
		}
	}
}

func TestVersionCheckRefusesEffectiveFilters(t *testing.T) {
	for _, scope := range []string{"local", "included"} {
		for _, filter := range []string{"clean", "process"} {
			t.Run(scope+"/"+filter, func(t *testing.T) {
				dir, commit := versionFixture(t)
				marker := filepath.Join(t.TempDir(), "filter-ran")
				script := filepath.Join(t.TempDir(), "filter")
				if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\ncat\n"), 0o700); err != nil {
					t.Fatal(err)
				}
				if scope == "local" {
					versionFixtureGit(t, dir, "config", "filter.probe."+filter, script)
				} else {
					config := filepath.Join(t.TempDir(), "filters.gitconfig")
					if err := os.WriteFile(config, []byte("[filter \"probe\"]\n"+filter+" = "+script+"\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					versionFixtureGit(t, dir, "config", "include.path", config)
				}
				if err := os.WriteFile(filepath.Join(dir, ".gitattributes"), []byte("go.mod filter=probe\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				body, err := os.ReadFile(filepath.Join(dir, "go.mod"))
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "go.mod"), append(body, []byte("// changed\n")...), 0o600); err != nil {
					t.Fatal(err)
				}
				got := checkVersionSource(dir, commit, false)
				if got.State != "unavailable" || got.SourceCommit != commit {
					t.Fatalf("filter check: %+v", got)
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("filter executed: %v", err)
				}
			})
		}
	}
}

func TestVersionCheckRefusesIncompleteHistoryAndSubmodules(t *testing.T) {
	t.Run("shallow", func(t *testing.T) {
		dir, first := versionFixture(t)
		versionFixtureGit(t, dir, "-c", "core.hooksPath=/dev/null", "commit", "--allow-empty", "-qm", "second")
		second := versionFixtureGit(t, dir, "rev-parse", "HEAD")
		if err := os.WriteFile(filepath.Join(dir, ".git", "shallow"), []byte(second+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got := checkVersionSource(dir, first, false)
		if got.State != "unavailable" || got.SourceCommit != second {
			t.Fatalf("shallow: %+v", got)
		}
	})
	t.Run("submodule", func(t *testing.T) {
		dir, commit := versionFixture(t)
		versionFixtureGit(t, dir, "update-index", "--add", "--cacheinfo", "160000,"+commit+",nested")
		got := checkVersionSource(dir, commit, false)
		if got.State != "unavailable" || got.SourceDirty != nil {
			t.Fatalf("submodule: %+v", got)
		}
	})
}
