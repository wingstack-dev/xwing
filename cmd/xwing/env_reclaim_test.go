package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestEnvReclaimRemovesNestedIgnoredDependencyFiles(t *testing.T) {
	repo := archiveCLIHome(t)
	bin := buildXwing(t)
	nested := "apps/suite/packages/web/node_modules"
	mixed := "apps/suite/packages/api/node_modules"
	tracked := filepath.Join(mixed, "kept.js")
	writePublishFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\ndist/\n", 0o644)
	writePublishFile(t, filepath.Join(repo, "apps/suite/packages/web/package.json"), "{}\n", 0o644)
	writePublishFile(t, filepath.Join(repo, tracked), "tracked\n", 0o644)
	gitForEnvCLI(t, repo, "add", "-f", ".gitignore", "apps/suite/packages/web/package.json", tracked)
	gitForEnvCLI(t, repo, "commit", "-m", "track workspace fixture")
	gitForEnvCLI(t, repo, "push")
	s := activeCLIEnvironment(t, repo, "reclaim-ignored-dependencies")
	root := s.Repositories[0].Path
	for _, modules := range []string{nested, mixed} {
		writePublishFile(t, filepath.Join(root, modules, "generated.js"), "ignored\n", 0o644)
	}
	dist := filepath.Join(root, "dist", "output.js")
	scratch := filepath.Join(env.SessionExchangePath(s.ID), "scratch", "keep")
	writePublishFile(t, dist, "output\n", 0o644)
	writePublishFile(t, scratch, "scratch\n", 0o644)
	for _, protection := range []struct {
		name              string
		register, release []string
	}{
		{
			"hold",
			[]string{"hold", "register", "--owner", "fixture", "--key", "reclaim", "--label", "Keep environment"},
			[]string{"hold", "release", "--owner", "fixture", "--key", "reclaim"},
		},
		{"pin", []string{"pin"}, []string{"unpin"}},
	} {
		t.Run(protection.name, func(t *testing.T) {
			archiveCLI(t, bin, repo, append(append([]string{"env"}, protection.register...), "--session", "id:"+s.ID)...)
			t.Cleanup(func() {
				archiveCLI(t, bin, repo, append(append([]string{"env"}, protection.release...), "--session", "id:"+s.ID)...)
			})
			args := []string{"env", "reclaim", "--idle", "0", "--dependencies", "-o", "plain"}
			out, _ := archiveCLI(t, bin, repo, args...)
			for _, path := range []string{filepath.Join(root, nested), filepath.Dir(dist), filepath.Dir(scratch)} {
				if strings.Contains(out, path) {
					t.Errorf("reported protected storage %s: %s", path, out)
				}
			}
			archiveCLI(t, bin, repo, append(args, "--apply")...)
			for _, path := range []string{filepath.Join(root, nested, "generated.js"), dist, scratch} {
				if _, err := os.Stat(path); err != nil {
					t.Errorf("protected storage %s was removed: %v", path, err)
				}
			}
		})
		if t.Failed() {
			return
		}
	}

	out, _ := archiveCLI(t, bin, repo, "env", "reclaim", "--idle", "0", "--dependencies", "-o", "plain")
	if !strings.Contains(out, filepath.Join(root, nested)) {
		t.Errorf("reclaim did not report the undeclared nested install: %s", out)
	}
	if _, err := os.Stat(filepath.Join(root, nested)); err != nil {
		t.Fatalf("preview changed the nested install: %v", err)
	}
	archiveCLI(t, bin, repo, "env", "reclaim", "--idle", "0", "--dependencies", "--apply")
	if _, err := os.Stat(filepath.Join(root, nested)); !os.IsNotExist(err) {
		t.Errorf("undeclared nested install remains: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, mixed, "generated.js")); !os.IsNotExist(err) {
		t.Errorf("ignored file beside tracked dependency file remains: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(root, tracked)); err != nil || string(got) != "tracked\n" {
		t.Errorf("tracked dependency file = %q, %v", got, err)
	}
}

func TestParseAgeAcceptsRetentionUnitsAndRejectsNonsense(t *testing.T) {
	day := 24 * time.Hour
	for _, tt := range []struct {
		value string
		want  time.Duration
	}{
		{"7d", 7 * day},
		{"4h", 4 * time.Hour},
		{"1w", 7 * day},
		{"90m", 90 * time.Minute},
		{"1w2d", 9 * day},
		{"3h30m", 3*time.Hour + 30*time.Minute},
		{"0", 0},
		{"0s", 0},
		{"168h", 7 * day},
		{"0.5d", 12 * time.Hour},
		{" 2d ", 2 * day},
	} {
		got, err := parseAge("--idle", tt.value)
		if err != nil || got != tt.want {
			t.Errorf("parseAge(%q) = %v, %v; want %v", tt.value, got, err, tt.want)
		}
	}
	for _, value := range []string{"", "7dx", "d", "7", "-3d", "7 d", "abc", "7d4"} {
		if got, err := parseAge("--older-than", value); err == nil {
			t.Errorf("parseAge(%q) = %v, want an error", value, got)
		}
	}
}
