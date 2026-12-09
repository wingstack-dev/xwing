package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestComposableEnvironmentsCopySelectedLocalFiles(t *testing.T) {
	bin := buildXwing(t)
	for _, mode := range []string{"add", "named-create", "compatible-create"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			repo := initWorkspaceRepo(t, filepath.Join(root, "app"))
			write := func(path, body string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(filepath.Join(repo, ".gitignore"), ".env*\n*.local\n")
			gitForEnvCLI(t, repo, "add", ".gitignore")
			gitForEnvCLI(t, repo, "commit", "-m", "ignore local configuration")
			for _, name := range []string{".envrc", ".env", "global.local", "repo.local", "excluded.local"} {
				write(filepath.Join(repo, name), "fixture=original\n")
			}
			configPath := filepath.Join(root, "config.yaml")
			writeConfig := func(global, include string) {
				write(configPath, "copy:\n  include: ["+global+"]\n  exclude: [.env]\nrepositories:\n  app:\n    path: "+repo+"\n    copy:\n      include: ["+include+"]\n      exclude: [excluded.local]\n")
			}
			writeConfig("global.local", "repo.local, excluded.local")
			run := func(args ...string) []byte {
				t.Helper()
				cmd := exec.Command(bin, args...)
				cmd.Dir = root
				cmd.Env = append(gitenv.Environ(), "XWING_HOME="+filepath.Join(root, "home"), "XWING_CONFIG="+configPath, "XWING_SOURCE_DIR="+root)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("xwing %v: %v\n%s", args, err, out)
				}
				return out
			}
			var output []byte
			switch mode {
			case "add":
				run("env", "create", "--name", "fixture", "-o", "json")
				output = run("env", "add", "--session", "fixture", "--repo", "app", "--branch", "fixture", "-o", "json")
			case "named-create":
				output = run("env", "create", "--name", "fixture", "--repo", "app", "--branch", "fixture", "-o", "json")
			case "compatible-create":
				output = run("env", "create", "--repo", "app", "--branch", "fixture", "-o", "json")
			}
			var result env.Result
			if err := json.Unmarshal(output, &result); err != nil {
				t.Fatalf("decode %s: %v", output, err)
			}
			for _, name := range []string{".envrc", "global.local", "repo.local"} {
				body, err := os.ReadFile(filepath.Join(result.Path, name))
				if err != nil || string(body) != "fixture=original\n" {
					t.Errorf("copied %s = %q, %v", name, body, err)
				}
			}
			for _, name := range []string{".env", "excluded.local"} {
				if _, err := os.Stat(filepath.Join(result.Path, name)); !os.IsNotExist(err) {
					t.Errorf("excluded %s exists: %v", name, err)
				}
			}
			write(filepath.Join(result.Path, "repo.local"), "fixture=edited\n")
			write(filepath.Join(repo, "new.local"), "fixture=new\n")
			writeConfig("new.local", "new.local")
			if err := os.Remove(filepath.Join(result.Path, "global.local")); err != nil {
				t.Fatal(err)
			}
			run("env", "add", "--session", "fixture", "--repo", "app", "-o", "json")
			body, err := os.ReadFile(filepath.Join(result.Path, "repo.local"))
			if err != nil || string(body) != "fixture=edited\n" {
				t.Errorf("existing destination overwritten: %q, %v", body, err)
			}
			if _, err := os.Stat(filepath.Join(result.Path, "new.local")); !os.IsNotExist(err) {
				t.Errorf("mutable config replaced captured copy policy: %v", err)
			}
			if _, err := os.Stat(filepath.Join(result.Path, "global.local")); err != nil {
				t.Errorf("captured global include was not restored: %v", err)
			}
		})
	}
}
