package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestEnvironmentSelectorsOutsideEnvironment(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	selected, _, err := env.CreateSession("selected", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	other := activeCLIEnvironment(t, repo, "other")
	archiveCLI(t, bin, repo, "env", "attach", "--session", strconv.Itoa(selected.Number), "--repo", repo, "--branch", "selected-branch")
	selected, err = env.FindSession(selected.ID)
	if err != nil {
		t.Fatal(err)
	}
	member := selected.Repositories[0]
	archiveCLI(t, bin, other.Repositories[0].Path, "env", "branch", "rename", "--session", selected.Name, "--repo", member.Name, "--name", "renamed-selected", "-o", "json")
	selected, err = env.FindSession(selected.ID)
	if err != nil {
		t.Fatal(err)
	}
	if selected.Repositories[0].Branch != "renamed-selected" {
		t.Fatal("selected branch was not renamed")
	}
	unchanged, err := env.FindSession(other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if unchanged.Repositories[0].Branch != "other" {
		t.Fatal("changed enclosing environment")
	}
	source := filepath.Join(repo, "copy-me.local")
	if err := os.WriteFile(source, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	archiveCLI(t, bin, repo, "env", "copy", "--session="+selected.ID, "--repo", member.Name, "--path", "copy-me.local")
	content, err := os.ReadFile(filepath.Join(member.Path, "copy-me.local"))
	if err != nil || string(content) != "fixture" {
		t.Fatalf("copied=%q err=%v", content, err)
	}
	output, _ := archiveCLI(t, bin, repo, "env", "current", "--session", selected.ID, "-o", "json")
	var current struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(output), &current); err != nil || current.ID != selected.ID {
		t.Fatalf("current=%s err=%v", output, err)
	}
	archiveCLI(t, bin, repo, "env", "set", "--session", selected.ID, "--description", "selected-note", "--offline", "-o", "json")
	selected, err = env.FindSession(selected.ID)
	if err != nil || len(selected.Notes) != 1 || selected.Notes[0].Value != "selected-note" {
		t.Fatalf("set did not annotate selected environment: %+v %v", selected, err)
	}
	path, _ := archiveCLI(t, bin, repo, "env", "open", "--session", selected.Name, "--repo", member.Name)
	if strings.TrimSpace(path) != member.Path {
		t.Fatalf("open returned %q", path)
	}
	archiveCLI(t, bin, repo, "env", "remove", "--session", selected.ID, "--repo", member.Name, "--force", "--keep-branch", "-o", "json")
	if _, err := os.Stat(member.Path); !os.IsNotExist(err) {
		t.Fatalf("selected repository remains: %v", err)
	}
	if _, err := os.Stat(other.Repositories[0].Path); err != nil {
		t.Fatal("removed enclosing environment repository", err)
	}
	missing := activeCLIEnvironment(t, repo, "missing")
	if err := os.RemoveAll(missing.Repositories[0].Path); err != nil {
		t.Fatal(err)
	}
	archiveCLI(t, bin, repo, "env", "prune", "--session", missing.Name, "--repo", missing.Repositories[0].Name, "-o", "json")
	missing, err = env.FindSession(missing.ID)
	if err != nil || len(missing.Repositories) != 0 {
		t.Fatalf("prune left missing repository: %+v %v", missing, err)
	}
}
