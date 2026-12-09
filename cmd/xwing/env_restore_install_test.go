package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestRestoreNamesDroppedInstallsAndReinstallsThemWithInstall(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	files := map[string]string{
		".gitignore":      "node_modules/\n.setup/\n",
		".xwing-env.yaml": "project: demo\ncommands:\n  install:\n    argv: [sh, setup.sh]\n    outputs: [.setup/done]\n",
		"setup.sh":        "mkdir -p node_modules .setup && echo ok > node_modules/installed && : > .setup/done\n",
		"package.json":    "{}\n",
		"pnpm-lock.yaml":  "lockfileVersion: '9.0'\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitForEnvCLI(t, repo, "add", ".")
	gitForEnvCLI(t, repo, "commit", "-m", "declare install")
	s := activeCLIEnvironment(t, repo, "restore-install")
	worktree := s.Repositories[0]
	installed := filepath.Join(worktree.Path, "node_modules", "installed")
	archiveCLI(t, bin, worktree.Path, "app", "install")
	if _, err := os.Stat(installed); err != nil {
		t.Fatalf("fixture install did not run: %v", err)
	}

	for _, install := range []bool{false, true} {
		if _, err := env.ArchiveSession(s.ID); err != nil {
			t.Fatal(err)
		}
		args := []string{"env", "restore", "--session", s.ID}
		if install {
			args = append(args, "--install")
		}
		stdout, stderr := archiveCLI(t, bin, filepath.Dir(repo), args...)
		if strings.TrimSpace(stdout) != env.SessionPath(s.ID) {
			t.Fatalf("restore stdout = %q, want only the environment path", stdout)
		}
		_, statErr := os.Stat(installed)
		if !install {
			want := "xwing app install --session id:" + s.ID + " --repo " + worktree.Name
			if !os.IsNotExist(statErr) || !strings.Contains(stderr, want) {
				t.Fatalf("restore without --install: install %v, stderr %q; want it missing and %q named", statErr, stderr, want)
			}
			continue
		}
		if statErr != nil {
			t.Fatalf("restore --install did not reinstall: %v\nstderr: %s", statErr, stderr)
		}
	}
}

func TestRestoreInstallFailureKeepsTheEnvironmentRestored(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	files := map[string]string{
		".gitignore":      "node_modules/\n",
		".xwing-env.yaml": "project: demo\ncommands:\n  install:\n    argv: [sh, setup.sh]\n",
		"setup.sh":        "[ -f fail ] && exit 3; mkdir -p node_modules && touch node_modules/installed\n",
		"package.json":    "{}\n",
		"pnpm-lock.yaml":  "lockfileVersion: '9.0'\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitForEnvCLI(t, repo, "add", ".")
	gitForEnvCLI(t, repo, "commit", "-m", "declare install")
	s := activeCLIEnvironment(t, repo, "restore-failure")
	archiveCLI(t, bin, s.Repositories[0].Path, "app", "install")
	if err := os.WriteFile(filepath.Join(s.Repositories[0].Path, "fail"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := env.ArchiveSession(s.ID); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(bin, "env", "restore", "--session", s.ID, "--install")
	cmd.Dir, cmd.Env = filepath.Dir(repo), gitenv.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err == nil || !strings.Contains(stderr.String(), "reinstalling its dependencies failed") {
		t.Fatalf("failed install: %v, stderr %q", err, &stderr)
	}
	if strings.TrimSpace(stdout.String()) != env.SessionPath(s.ID) {
		t.Fatalf("stdout = %q, want only the environment path", &stdout)
	}
	if restored, err := env.FindSession("id:" + s.ID); err != nil || restored.Status == "archived" {
		t.Fatalf("environment after failed install = %+v, %v; want it restored", restored, err)
	}
}
