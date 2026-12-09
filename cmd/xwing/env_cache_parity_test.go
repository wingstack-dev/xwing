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

func TestEnvGoCacheParity(t *testing.T) {
	bin := buildXwing(t)
	root := t.TempDir()
	repo := initWorkspaceRepo(t, filepath.Join(root, "app"))
	for name, body := range map[string]string{
		"go.mod":    "module example.test/xwing-cache-parity\n\ngo 1.23\n",
		"answer.go": "package parity\nfunc answer() int { return 42 }\n",
		"answer_test.go": `package parity
import "testing"
func TestAnswer(t *testing.T) {
	t.TempDir()
	if answer() != 42 { t.Fatal("answer changed") }
}
`,
	} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitForEnvCLI(t, repo, "add", "go.mod", "answer.go", "answer_test.go")
	gitForEnvCLI(t, repo, "commit", "-m", "Go cache fixture")
	config := filepath.Join(root, "config.yaml")
	if err := os.WriteFile(config, []byte("repositories: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	processEnv := append(gitenv.Environ(),
		"XWING_HOME="+filepath.Join(root, "xwing-home"),
		"XWING_CONFIG="+config,
		"XWING_SOURCE_DIR="+root,
	)
	run := func(dir, program string, args ...string) ([]byte, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, program, args...)
		cmd.Dir, cmd.Env = dir, processEnv
		return cmd.CombinedOutput()
	}
	xwing := func(args ...string) []byte {
		t.Helper()
		out, err := run(root, bin, args...)
		if err != nil {
			t.Fatalf("xwing %v: %v\n%s", args, err, out)
		}
		return out
	}
	var created struct {
		Session env.Session `json:"session"`
	}
	if err := json.Unmarshal(xwing("env", "create", "--name", "cache-parity", "--freshness", "off", "-o", "json"), &created); err != nil {
		t.Fatal(err)
	}
	var added createOutput
	if err := json.Unmarshal(xwing("env", "add", "--session", created.Session.ID, "--repo", repo, "--branch", "cache-parity", "-o", "json"), &added); err != nil {
		t.Fatal(err)
	}
	envGo := []string{"env", "exec", "--session", created.Session.ID, "--", "go"}
	keys := []string{"GOCACHE", "GOMODCACHE", "GOVERSION", "GOFLAGS", "GOTOOLCHAIN", "GOOS", "GOARCH", "CGO_ENABLED"}
	goEnvArgs := append([]string{"env", "-json"}, keys...)
	mainEnv, err := run(repo, "go", goEnvArgs...)
	if err != nil {
		t.Fatalf("read source Go settings: %v", err)
	}
	var sourceSettings, worktreeSettings map[string]string
	if err := json.Unmarshal(mainEnv, &sourceSettings); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(xwing(append(envGo, goEnvArgs...)...), &worktreeSettings); err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		if sourceSettings[key] != worktreeSettings[key] {
			t.Errorf("%s differs between source and environment", key)
		}
	}
	for _, target := range []struct {
		name, dir, program string
		args               []string
	}{
		{"main", repo, "go", []string{"test", "."}},
		{"environment", root, bin, append(envGo, "test", ".")},
	} {
		for attempt := 1; attempt <= 2; attempt++ {
			started := time.Now()
			out, err := run(target.dir, target.program, target.args...)
			cached := strings.Contains(string(out), "\t(cached)")
			t.Logf("%s attempt %d: %s, cached=%t", target.name, attempt, time.Since(started).Round(time.Millisecond), cached)
			if err != nil {
				t.Fatalf("%s go test: %v\n%s", target.name, err, out)
			}
			if attempt == 2 && !cached {
				t.Errorf("%s second go test did not reuse the test result cache", target.name)
			}
		}
	}
	if err := os.WriteFile(filepath.Join(added.Path, "answer.go"), []byte("package parity\nfunc answer() int { return 0 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := run(root, bin, append(envGo, "test", ".")...)
	if err == nil || !strings.Contains(string(out), "answer changed") {
		t.Fatalf("changed source must fail instead of reusing a stale result: %v\n%s", err, out)
	}
}
