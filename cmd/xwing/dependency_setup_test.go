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

func TestConfiguredNestedDependencyLifecycleThroughCLI(t *testing.T) {
	bin := buildXwing(t)
	root := t.TempDir()
	home := filepath.Join(root, "xwing-home")
	repo := initWorkspaceRepo(t, filepath.Join(root, "app"))
	if err := os.MkdirAll(filepath.Join(repo, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		".gitignore":            "node_modules/\n",
		"web/package.json":      `{"name":"app","private":true}` + "\n",
		"web/package-lock.json": `{"lockfileVersion":3,"packages":{}}` + "\n",
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitForEnvCLI(t, repo, "add", ".gitignore", "web/package.json", "web/package-lock.json")
	gitForEnvCLI(t, repo, "commit", "-m", "frontend")

	tools := filepath.Join(root, "tools")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tools, "node"), []byte("#!/bin/sh\necho v20.1.0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	npmLog := filepath.Join(root, "npm.log")
	npm := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 10.8.0; exit 0; fi\nif [ \"$*\" = 'config get cache' ]; then echo \"$npm_config_cache\"; exit 0; fi\nprintf '%s\\n' \"$*\" >> \"$FAKE_NPM_LOG\"\nif [ -n \"$FAKE_NPM_FAIL\" ]; then echo registry unavailable >&2; exit 17; fi\nmkdir -p node_modules \"$npm_config_cache\"\necho ready > node_modules/.fixture\n"
	if err := os.WriteFile(filepath.Join(tools, "npm"), []byte(npm), 0o755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "config.yaml")
	configBody := "repositories:\n  app:\n    path: " + repo + "\n    dependencies:\n      - path: web\n        manager: npm\nprofiles:\n  frontend:\n    repositories: [app]\n"
	if err := os.WriteFile(configPath, []byte(configBody), 0o644); err != nil {
		t.Fatal(err)
	}
	processEnv := append(gitenv.Environ(),
		"XWING_HOME="+home,
		"XWING_CONFIG="+configPath,
		"XWING_SOURCE_DIR="+t.TempDir(),
		"FAKE_NPM_LOG="+npmLog,
		"npm_config_cache="+filepath.Join(root, "npm-cache"),
		"PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	run := func(args ...string) []byte {
		t.Helper()
		command := exec.Command(bin, args...)
		command.Dir = root
		command.Env = processEnv
		out, err := command.CombinedOutput()
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return out
	}
	npmInstallCount := func() int {
		t.Helper()
		data, err := os.ReadFile(npmLog)
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		trimmed := strings.TrimSpace(string(data))
		if trimmed == "" {
			return 0
		}
		return len(strings.Split(trimmed, "\n"))
	}

	var lightweight struct {
		Environment        env.Session `json:"environment"`
		DependencyWarnings []string    `json:"dependency_warnings"`
	}
	if err := json.Unmarshal(run("env", "set", "--profile", "frontend", "--profile-only", "--offline", "-o", "json"), &lightweight); err != nil {
		t.Fatal(err)
	}
	lightWorktree := lightweight.Environment.Repositories[0].Path
	lightModules := filepath.Join(lightWorktree, "web", "node_modules")
	if got := lightweight.Environment.Repositories[0].Dependencies[0]; got.Status != "missing" {
		t.Fatalf("default set dependency = %+v, want status=missing", got)
	}
	if len(lightweight.DependencyWarnings) != 0 {
		t.Fatalf("default set emitted dependency_warnings = %+v", lightweight.DependencyWarnings)
	}
	if _, err := os.Stat(lightModules); !os.IsNotExist(err) {
		t.Fatalf("default set created node_modules: %v", err)
	}
	if got := npmInstallCount(); got != 0 {
		t.Fatalf("default set invoked npm %d times, want 0", got)
	}

	run("env", "open", "--session", lightweight.Environment.ID)
	var enteredLight struct {
		Path               string   `json:"path"`
		DependencyWarnings []string `json:"dependency_warnings"`
	}
	if err := json.Unmarshal(run("env", "enter", "--session", lightweight.Environment.ID, "-o", "json"), &enteredLight); err != nil {
		t.Fatal(err)
	}
	if enteredLight.Path != lightWorktree || len(enteredLight.DependencyWarnings) != 0 {
		t.Fatalf("default enter = %+v, want clean path and no warnings", enteredLight)
	}
	if out := string(run("env", "exec", "--session", lightweight.Environment.ID, "--", "git", "rev-parse", "--show-toplevel")); strings.Contains(out, "dependency warning:") {
		t.Fatalf("default exec emitted dependency warning: %q", out)
	}
	run("env", "set", "--join", lightweight.Environment.ID, "-o", "json")
	if got := npmInstallCount(); got != 0 {
		t.Fatalf("open/enter/exec/join without --install invoked npm %d times, want 0", got)
	}
	run("env", "remove", "--session", lightweight.Environment.ID, "--force", "-o", "json")

	gitForEnvCLI(t, repo, "branch", "pr-review-branch")
	var adoptedLight struct {
		Environment        env.Session `json:"environment"`
		DependencyWarnings []string    `json:"dependency_warnings"`
	}
	if err := json.Unmarshal(run("env", "adopt", "--branch", "pr-review-branch", "--repo", "app", "-o", "json"), &adoptedLight); err != nil {
		t.Fatal(err)
	}
	if got := adoptedLight.Environment.Repositories[0].Dependencies[0]; got.Status != "missing" {
		t.Fatalf("default adopt dependency = %+v, want status=missing", got)
	}
	if len(adoptedLight.DependencyWarnings) != 0 || npmInstallCount() != 0 {
		t.Fatalf("default adopt installed or warned: warnings=%+v installs=%d", adoptedLight.DependencyWarnings, npmInstallCount())
	}
	run("env", "adopt", "--branch", "pr-review-branch", "--repo", "app", "--jump", "-o", "json")
	if got := npmInstallCount(); got != 0 {
		t.Fatalf("adopt --jump without --install invoked npm %d times, want 0", got)
	}
	run("env", "adopt", "--branch", "pr-review-branch", "--repo", "app", "--jump", "--install", "-o", "json")
	if got := npmInstallCount(); got != 1 {
		t.Fatalf("adopt --jump --install npm count = %d, want 1", got)
	}
	if err := os.RemoveAll(filepath.Join(adoptedLight.Environment.Repositories[0].Path, "web", "node_modules")); err != nil {
		t.Fatal(err)
	}
	run("env", "open", "--session", adoptedLight.Environment.ID, "--install")
	if got := npmInstallCount(); got != 2 {
		t.Fatalf("open --install npm count = %d, want 2", got)
	}
	if help := string(run("env", "open", "--help")); !strings.Contains(help, "--install") {
		t.Fatalf("env open --help missing --install: %q", help)
	}
	run("env", "remove", "--session", adoptedLight.Environment.ID, "--force", "-o", "json")

	var created struct {
		Environment env.Session `json:"environment"`
	}
	if err := json.Unmarshal(run("env", "set", "--profile", "frontend", "--profile-only", "--offline", "--install", "-o", "json"), &created); err != nil {
		t.Fatal(err)
	}
	dependency := created.Environment.Repositories[0].Dependencies[0]
	worktree := created.Environment.Repositories[0].Path
	modules := filepath.Join(worktree, "web", "node_modules")
	if dependency.Status != "ready" || dependency.Identity != "node@v20.1.0/npm@10.8.0" {
		t.Fatalf("created dependency = %+v", dependency)
	}
	if info, err := os.Lstat(modules); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("node_modules = %v, %v", info, err)
	}

	if err := os.RemoveAll(modules); err != nil {
		t.Fatal(err)
	}
	var doctor healthReport
	if err := json.Unmarshal(run("env", "doctor", "--session", created.Environment.ID, "-o", "json"), &doctor); err != nil {
		t.Fatal(err)
	}
	foundMissing := false
	for _, check := range doctor.Checks {
		foundMissing = foundMissing || check.Code == "dependencies.missing" && strings.Contains(check.Message, "node_modules is missing")
	}
	if !foundMissing || doctor.DependencyIssues != 1 {
		t.Fatalf("doctor = %+v", doctor)
	}
	run("env", "refresh", "--session", created.Environment.ID, "-o", "json")
	if info, err := os.Lstat(modules); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("refreshed node_modules = %v, %v", info, err)
	}
	run("env", "remove", worktree, "--force", "-o", "json")
	if _, err := os.Stat(worktree); !os.IsNotExist(err) {
		t.Fatalf("worktree still exists after remove: %v", err)
	}
	if info, err := os.Stat(dependency.CachePath); err != nil || !info.IsDir() {
		t.Fatalf("shared cache should survive remove: %v, %v", info, err)
	}

	badCreate := exec.Command(bin, "env", "create", "--name", "empty-bad", "--install")
	badCreate.Dir, badCreate.Env = root, processEnv
	if out, err := badCreate.CombinedOutput(); err == nil || !strings.Contains(string(out), "--install requires --repo") {
		t.Fatalf("create --install without --repo = %v, %q; want error", err, out)
	}

	forms := []struct {
		name        string
		args        []string
		wantReady   bool
		wantInstall bool
	}{
		{"named session lightweight", []string{"env", "create", "--name", "named-light", "--repo", "app", "--branch", "named-light-work", "--freshness", "off", "-o", "json"}, false, false},
		{"named session with install", []string{"env", "create", "--name", "named-deps", "--repo", "app", "--branch", "named-deps-work", "--freshness", "off", "--install", "-o", "json"}, true, true},
		{"repo branch compatibility with install", []string{"env", "create", "--repo", "app", "--branch", "legacy-deps-work", "--freshness", "off", "--install", "-o", "json"}, true, true},
	}
	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			before := npmInstallCount()
			var output createOutput
			if err := json.Unmarshal(run(form.args...), &output); err != nil {
				t.Fatal(err)
			}
			wantStatus := "missing"
			if form.wantReady {
				wantStatus = "ready"
			}
			if len(output.Dependencies) != 1 || output.Dependencies[0].Status != wantStatus || output.Dependencies[0].Path != "web" {
				t.Fatalf("create output = %+v, want status=%s", output, wantStatus)
			}
			modules := filepath.Join(output.Path, "web", "node_modules")
			info, err := os.Lstat(modules)
			if form.wantInstall {
				if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
					t.Fatalf("node_modules = %v, %v", info, err)
				}
				if npmInstallCount() != before+1 {
					t.Fatalf("expected 1 npm install, got %d", npmInstallCount()-before)
				}
			} else {
				if !os.IsNotExist(err) || npmInstallCount() != before || len(output.DependencyWarnings) != 0 {
					t.Fatalf("lightweight create installed or warned: stat=%v installs=%d warnings=%+v", err, npmInstallCount()-before, output.DependencyWarnings)
				}
			}
			run("env", "remove", "--session", output.SessionID, "--force", "-o", "json")
		})
	}

	var emptySession struct {
		Session env.Session `json:"session"`
	}
	if err := json.Unmarshal(run("env", "create", "--name", "attach-check", "--freshness", "off", "-o", "json"), &emptySession); err != nil {
		t.Fatal(err)
	}
	beforeAttach := npmInstallCount()
	run("env", "attach", "--session", emptySession.Session.ID, "--repo", "app", "--branch", "attach-light")
	if npmInstallCount() != beforeAttach {
		t.Fatalf("default env attach invoked npm %d times, want 0", npmInstallCount()-beforeAttach)
	}
	run("env", "attach", "--session", emptySession.Session.ID, "--repo", "app", "--branch", "attach-light", "--install")
	if npmInstallCount() != beforeAttach+1 {
		t.Fatalf("env attach --install invoked npm %d times, want 1", npmInstallCount()-beforeAttach)
	}
	run("env", "remove", "--session", emptySession.Session.ID, "--force", "-o", "json")

	processEnv = append(processEnv, "FAKE_NPM_FAIL=1")
	var failed createOutput
	if err := json.Unmarshal(run("env", "create", "--name", "best-effort", "--repo", "app", "--branch", "best-effort-work", "--freshness", "off", "--install", "-o", "json"), &failed); err != nil {
		t.Fatal(err)
	}
	if len(failed.Dependencies) != 1 || failed.Dependencies[0].Status != "error" || len(failed.DependencyWarnings) != 1 {
		t.Fatalf("best-effort create --install = %+v", failed)
	}
	entered := string(run("env", "enter", "--session", failed.SessionID, "--install", "-o", "plain"))
	if !strings.Contains(entered, failed.Path) || !strings.Contains(entered, "dependency warning:") {
		t.Fatalf("enter --install output = %q; want warning and %q", entered, failed.Path)
	}
	var enteredJSON struct {
		Path               string   `json:"path"`
		DependencyWarnings []string `json:"dependency_warnings"`
	}
	if err := json.Unmarshal(run("env", "enter", "--session", failed.SessionID, "--install", "-o", "json"), &enteredJSON); err != nil {
		t.Fatal(err)
	}
	if enteredJSON.Path != failed.Path || len(enteredJSON.DependencyWarnings) != 1 {
		t.Fatalf("enter --install JSON dependency warning contract = %+v", enteredJSON)
	}
	executed := string(run("env", "exec", "--session", failed.SessionID, "--install", "--", "git", "rev-parse", "--show-toplevel"))
	if !strings.Contains(executed, failed.Path) || !strings.Contains(executed, "dependency warning:") {
		t.Fatalf("exec --install output = %q; want dependency warning and successful Git command in %q", executed, failed.Path)
	}
	if _, err := os.Stat(failed.Path); err != nil {
		t.Fatalf("failed dependency setup removed worktree: %v", err)
	}
	var warm struct {
		Environment        env.Session `json:"environment"`
		Warnings           []string    `json:"warnings"`
		DependencyWarnings []string    `json:"dependency_warnings"`
	}
	if err := json.Unmarshal(run("env", "set", "--profile", "frontend", "--profile-only", "--offline", "--install", "-o", "json"), &warm); err != nil {
		t.Fatal(err)
	}
	if len(warm.Warnings) != 0 || len(warm.DependencyWarnings) != 1 || warm.Environment.Repositories[0].Dependencies[0].Status != "error" {
		t.Fatalf("workspace dependency warning contract = %+v", warm)
	}
	refresh := exec.Command(bin, "env", "refresh", "--session", failed.SessionID, "-o", "json")
	refresh.Dir = root
	refresh.Env = processEnv
	refreshOutput, refreshErr := refresh.CombinedOutput()
	if refreshErr == nil || !strings.Contains(string(refreshOutput), `"status":"error"`) || !strings.Contains(string(refreshOutput), "refresh dependencies") {
		t.Fatalf("explicit refresh = %v, %q; want printed state and nonzero dependency error", refreshErr, refreshOutput)
	}
}

func TestParseSetRejectsInstallValueForms(t *testing.T) {
	for _, arg := range []string{"--install=false", "--install=true", "-install"} {
		if opts, err := parseSet([]string{arg}); err == nil || opts.install {
			t.Fatalf("parseSet(%q) = (%+v, %v), want error with install=false", arg, opts, err)
		}
	}
	if opts, err := parseSet([]string{"--install"}); err != nil || !opts.install {
		t.Fatalf("parseSet(--install) = (%+v, %v), want install=true", opts, err)
	}
}
