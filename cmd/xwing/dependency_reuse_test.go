package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestActualNPMRefreshAndExecKeepExistingInstall(t *testing.T) {
	for _, tool := range []string{"node", "npm"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is unavailable", tool)
		}
	}
	bin := buildXwing(t)
	root := t.TempDir()
	repo := initWorkspaceRepo(t, filepath.Join(root, "app"))
	projectCache := filepath.Join(root, "project-npm-cache")
	for name, body := range map[string]string{
		".gitignore":        "node_modules/\ninstalls.log\n",
		".npmrc":            "cache=" + projectCache + "\n",
		"package.json":      `{"name":"reuse-fixture","version":"1.0.0","private":true,"scripts":{"postinstall":"node install.cjs"}}` + "\n",
		"package-lock.json": `{"name":"reuse-fixture","version":"1.0.0","lockfileVersion":3,"requires":true,"packages":{"":{"name":"reuse-fixture","version":"1.0.0","hasInstallScript":true}}}` + "\n",
		"install.cjs":       "require('node:fs').appendFileSync('installs.log', 'installed\\n');\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitForEnvCLI(t, repo, "add", ".gitignore", ".npmrc", "package.json", "package-lock.json", "install.cjs")
	gitForEnvCLI(t, repo, "commit", "-m", "local npm lifecycle fixture")
	configPath := filepath.Join(root, "config.yaml")
	config := "repositories:\n  app:\n    path: " + repo + "\n    dependencies:\n      - path: .\n        manager: npm\n"
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	var processEnv []string
	for _, entry := range gitenv.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, "npm_config_cache") {
			processEnv = append(processEnv, entry)
		}
	}
	processEnv = append(processEnv,
		"XWING_HOME="+filepath.Join(root, "xwing-home"),
		"XWING_CONFIG="+configPath,
		"XWING_SOURCE_DIR="+root,
		"npm_config_offline=true",
		"npm_config_ignore_scripts=false",
		"npm_config_update_notifier=false",
	)
	run := func(args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir, cmd.Env = root, processEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return out
	}
	var created struct {
		Session env.Session `json:"session"`
	}
	if err := json.Unmarshal(run("env", "create", "--name", "npm-reuse", "--freshness", "off", "-o", "json"), &created); err != nil {
		t.Fatal(err)
	}
	var addedLight createOutput
	if err := json.Unmarshal(run("env", "add", "--session", created.Session.ID, "--repo", "app", "--branch", "npm-reuse", "-o", "json"), &addedLight); err != nil {
		t.Fatal(err)
	}
	if len(addedLight.Dependencies) != 1 || addedLight.Dependencies[0].Status != "missing" {
		t.Fatalf("default env add should not install dependencies: %+v", addedLight.Dependencies)
	}
	if _, err := os.Stat(filepath.Join(addedLight.Path, "installs.log")); !os.IsNotExist(err) {
		t.Fatalf("default env add ran npm lifecycle script: %v", err)
	}
	var added createOutput
	if err := json.Unmarshal(run("env", "add", "--session", created.Session.ID, "--repo", "app", "--branch", "npm-reuse", "--install", "-o", "json"), &added); err != nil {
		t.Fatal(err)
	}
	if len(added.Dependencies) != 1 || added.Dependencies[0].CachePath != projectCache {
		t.Fatalf("dependency cache must follow the project's .npmrc: %+v", added.Dependencies)
	}
	assertInstalls := func(want string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(added.Path, "installs.log"))
		if err != nil || string(data) != want {
			t.Fatalf("npm lifecycle log = %q, %v; want %q", data, err, want)
		}
	}
	assertInstalls("installed\n")
	overrideCache := filepath.Join(root, "override-npm-cache")
	processEnv = append(processEnv, "npm_config_cache="+overrideCache)
	var refreshed env.Session
	if err := json.Unmarshal(run("env", "refresh", "--session", created.Session.ID, "-o", "json"), &refreshed); err != nil {
		t.Fatal(err)
	}
	if len(refreshed.Repositories) != 1 || len(refreshed.Repositories[0].Dependencies) != 1 || refreshed.Repositories[0].Dependencies[0].CachePath != overrideCache {
		t.Fatalf("dependency cache must follow npm_config_cache: %+v", refreshed.Repositories)
	}
	assertInstalls("installed\n")
	run("env", "exec", "--session", created.Session.ID, "--", "node", "--version")
	assertInstalls("installed\n")

	run("env", "exec", "--session", created.Session.ID, "--", "npm", "ci", "--offline", "--no-audit", "--no-fund")
	assertInstalls("installed\ninstalled\n")
}
