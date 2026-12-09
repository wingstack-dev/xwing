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

func TestSetReferencesSelectionAndAttach(t *testing.T) {
	bin := buildXwing(t)
	root := t.TempDir()
	first := initWorkspaceRepo(t, filepath.Join(root, "first"))
	second := initWorkspaceRepo(t, filepath.Join(root, "second"))
	third := initWorkspaceRepo(t, filepath.Join(root, "third"))
	cfg := filepath.Join(root, "config.yaml")
	body := "repositories:\n  second:\n    path: " + second + "\n  third:\n    path: " + third + "\n"
	if err := os.WriteFile(cfg, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(second, ".env"), []byte("SOURCE=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		cmd.Env = append(gitenv.Environ(), "XWING_HOME="+filepath.Join(root, "home"), "XWING_CONFIG="+cfg, "XWING_SOURCE_DIR="+root)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	for _, selection := range []string{"all", "none", "second"} {
		t.Run(selection, func(t *testing.T) {
			args := []string{"env", "set", "--new", "--offline", "-o", "json"}
			if selection != "all" {
				args = append(args, "--references", selection)
			}
			var created struct {
				Environment env.Session `json:"environment"`
				Root        string      `json:"root"`
			}
			if err := json.Unmarshal(run(first, args...), &created); err != nil {
				t.Fatal(err)
			}
			want := map[string]int{"all": 2, "none": 0, "second": 1}[selection]
			if len(created.Environment.References) != want || len(created.Environment.Repositories) != 1 {
				t.Fatalf("selection %s: %+v", selection, created.Environment)
			}
			if selection != "second" {
				return
			}
			pretty := string(run(created.Root, "env", "context", "-o", "pretty"))
			if !strings.Contains(pretty, "References: 1") || !strings.Contains(pretty, "Reference: second (detached)") {
				t.Fatalf("pretty context=%s", pretty)
			}
			ref := created.Environment.References[0]
			if ref.Branch != "" || len(ref.Dependencies) != 0 {
				t.Fatalf("reference=%+v", ref)
			}
			if _, err := os.Stat(filepath.Join(ref.Path, ".env")); !os.IsNotExist(err) {
				t.Fatalf("reference copied source files: %v", err)
			}
			if err := os.WriteFile(filepath.Join(ref.Path, ".env"), []byte("LOCAL=1\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var context workspaceContext
			if err := json.Unmarshal(run(created.Root, "env", "context", "-o", "json"), &context); err != nil {
				t.Fatal(err)
			}
			found := false
			for _, check := range context.Health.Checks {
				if check.Code == "reference.dirty" {
					found = true
				}
			}
			if !found || len(context.Session.References) != 1 || len(context.Session.Repositories) != 1 {
				t.Fatalf("reference context=%+v", context)
			}
			doctor := string(run(created.Root, "env", "doctor", "-o", "json"))
			if !strings.Contains(doctor, "reference.dirty") {
				t.Fatalf("doctor=%s", doctor)
			}
			run(ref.Path, "env", "attach", "--repo", "second")
			context = workspaceContext{}
			if err := json.Unmarshal(run(created.Root, "env", "context", "-o", "json"), &context); err != nil {
				t.Fatal(err)
			}
			if len(context.Session.References) != 0 || len(context.Session.Repositories) != 2 {
				t.Fatalf("promotion=%+v", context.Session)
			}
			got, err := os.ReadFile(filepath.Join(ref.Path, ".env"))
			if err != nil || string(got) != "LOCAL=1\n" {
				t.Fatalf("promotion overwrote local copy %q %v", got, err)
			}
		})
	}
}

func TestReferencesRejectCreationSelectionWhenJoining(t *testing.T) {
	if _, err := parseSet([]string{"--join", "one", "--references", "none"}); err == nil || !strings.Contains(err.Error(), "--references") {
		t.Fatalf("join accepted creation selection: %v", err)
	}
}
