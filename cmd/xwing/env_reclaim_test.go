package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestEnvReclaimRemovesNestedIgnoredDependencyFiles(t *testing.T) {
	repo := archiveCLIHome(t)
	bin := buildXwing(t)
	nested := "apps/suite/packages/web/node_modules"
	mixed := "apps/suite/packages/api/node_modules"
	tracked := filepath.Join(mixed, "kept.js")
	writePublishFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n", 0o644)
	writePublishFile(t, filepath.Join(repo, "apps/suite/packages/web/package.json"), "{}\n", 0o644)
	writePublishFile(t, filepath.Join(repo, tracked), "tracked\n", 0o644)
	gitForEnvCLI(t, repo, "add", "-f", ".gitignore", "apps/suite/packages/web/package.json", tracked)
	gitForEnvCLI(t, repo, "commit", "-m", "track workspace fixture")
	gitForEnvCLI(t, repo, "push")
	s := activeCLIEnvironment(t, repo, "reclaim-ignored-dependencies")
	archiveCLI(t, bin, repo, "env", "hold", "register", "--session", "id:"+s.ID, "--owner", "fixture", "--key", "dependency-reclaim", "--label", "Keep environment")
	root := s.Repositories[0].Path
	for _, modules := range []string{nested, mixed} {
		writePublishFile(t, filepath.Join(root, modules, "generated.js"), "ignored\n", 0o644)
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
