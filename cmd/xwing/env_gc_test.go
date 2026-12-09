package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestEnvGCRejectsPositionalsAndRemovedFlags(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	if err := cmdEnvGC([]string{"everything"}); err == nil || !strings.Contains(err.Error(), "positional") {
		t.Errorf("a positional must error naming the problem, got: %v", err)
	}
	for _, flag := range []string{"--archived", "--fetch", "--grace"} {
		if err := cmdEnvGC([]string{flag}); err == nil {
			t.Errorf("gc accepted removed flag %s", flag)
		}
	}
}

func TestEnvGCReclaimsAnInterruptedCreation(t *testing.T) {
	repo := archiveCLIHome(t)
	s := activeCLIEnvironment(t, repo, "interrupted")
	path := s.Repositories[0].Path
	manifest := filepath.Join(env.SessionPath(s.ID), ".xwing")
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := yaml.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	fields["repositories"] = []any{}
	if data, err = yaml.Marshal(fields); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifest, data, 0o600); err != nil {
		t.Fatal(err)
	}
	dotGit, err := os.ReadFile(filepath.Join(path, ".git"))
	if err != nil {
		t.Fatal(err)
	}
	gitdir := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(dotGit)), "gitdir:"))
	lock := filepath.Join(gitdir, "locked")
	if err := os.WriteFile(lock, []byte("initializing\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lockedAt := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, lockedAt, lockedAt); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(gitdir, "index")); err != nil {
		t.Fatal(err)
	}

	reloaded, err := env.LookupSession("id:" + s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if summary := lifecycleSummary(env.AssessLifecycle(reloaded, time.Now())); !strings.Contains(summary, "due for automatic reclaiming") {
		t.Fatalf("lifecycle summary = %q, want a due reclaim", summary)
	}
	var out bytes.Buffer
	if err := runEnvGC(&out, env.LifecycleOptions{Now: time.Now()}, true, "json"); err != nil {
		t.Fatalf("gc: %v\n%s", err, &out)
	}
	var summary gcSummary
	if err := json.NewDecoder(strings.NewReader(out.String())).Decode(&summary); err != nil {
		t.Fatal(err)
	}
	if summary.Reclaimed != 1 {
		t.Fatalf("summary = %+v, want one reclaimed environment\n%s", summary, &out)
	}
	if _, err := os.Stat(env.SessionPath(s.ID)); !os.IsNotExist(err) {
		t.Fatalf("environment directory survived: %v", err)
	}
	if _, err := os.Stat(gitdir); !os.IsNotExist(err) {
		t.Fatalf("worktree registration survived: %v", err)
	}
}
