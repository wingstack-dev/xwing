//go:build linux

package main

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/processowner"
)

func scratchFixture(t *testing.T) (string, env.Session, string) {
	t.Helper()
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	repo := initWorkspaceRepo(t, filepath.Join(t.TempDir(), "source"))
	session, _, err := env.CreateSession("scratch", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, member, err := env.AddRepository(session.ID, repo, "scratch", "main")
	if err != nil {
		t.Fatal(err)
	}
	session.Path = env.SessionPath(session.ID)
	return buildXwing(t), session, member.Path
}

func scratchOwnerFixture(t *testing.T, cmd *exec.Cmd, session env.Session, run string) (processowner.Options, processowner.Reference) {
	t.Helper()
	owners, err := filepath.Glob(filepath.Join(run, "*.json"))
	if err != nil || len(owners) != 1 {
		t.Fatalf("owner records: %v: %v", owners, err)
	}
	options := processowner.Options{Root: run, Scope: session.ID + "/scratch/" + filepath.Base(run)}
	ref := processowner.Reference{Path: owners[0], Scope: options.Scope}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if _, err := os.Stat(ref.Path); os.IsNotExist(err) {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := processowner.Stop(ctx, options, ref); err != nil {
			t.Errorf("fixture owner cleanup: %v", err)
		}
	})
	return options, ref
}

func TestEnvExecScratchCleansSuccessAndFailure(t *testing.T) {
	bin, session, repo := scratchFixture(t)
	parentTmp := os.Getenv("TMPDIR")
	external := filepath.Join(t.TempDir(), "external")
	if err := os.Mkdir(external, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(external, "keep"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(external, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(external, 0o700) })
	moduleCache := `mkdir -p "$TMPDIR/mod/example.com/m@v1"; printf data > "$TMPDIR/mod/example.com/m@v1/go.mod"; chmod 0444 "$TMPDIR/mod/example.com/m@v1/go.mod"; chmod 0555 "$TMPDIR/mod/example.com/m@v1" "$TMPDIR/mod/example.com" "$TMPDIR/mod"; ln -s "$2" "$TMPDIR/external"`
	for _, code := range []string{"0", "23"} {
		cmd := exec.Command(bin, "env", "exec", "--session", session.ID, "--scratch", "--", "sh", "-c", `printf '%s\n' "$TMPDIR"; cat; printf data > "$TMPDIR/file"; `+moduleCache+`; exit "$1"`, "fixture", code, external)
		cmd.Dir, cmd.Env, cmd.Stdin = repo, os.Environ(), strings.NewReader("input\n")
		out, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if code == "0" && err != nil || code == "23" && (!errors.As(err, &exit) || exit.ExitCode() != 23) {
			t.Fatalf("exit %s: %v: %s", code, err, out)
		}
		if code == "23" && (!strings.Contains(string(out), "command exited with status 23") || strings.Contains(string(out), "candidate exited")) {
			t.Fatalf("foreground failure wording: %s", out)
		}
		lines := strings.Split(string(out), "\n")
		if len(lines) < 3 || lines[1] != "input" {
			t.Fatalf("stdin/output: %q", out)
		}
		tmp := lines[0]
		root := filepath.Join(env.Home(), "scratch", session.ID)
		if !strings.HasPrefix(tmp, root+string(filepath.Separator)) || filepath.Base(tmp) != "tmp" {
			t.Fatalf("TMPDIR %q outside %q", tmp, root)
		}
		if _, err := os.Stat(filepath.Dir(tmp)); !os.IsNotExist(err) {
			t.Fatalf("completed scratch survived: %v", err)
		}
	}
	if os.Getenv("TMPDIR") != parentTmp {
		t.Fatal("parent TMPDIR changed")
	}
	if info, err := os.Stat(external); err != nil || info.Mode().Perm() != 0o555 {
		t.Fatalf("symlink target changed: %v %v", info, err)
	}
	if data, err := os.ReadFile(filepath.Join(external, "keep")); err != nil || string(data) != "outside" {
		t.Fatalf("symlink target contents changed: %q %v", data, err)
	}
}

func TestEnvExecScratchAvoidsEmptyGitAncestor(t *testing.T) {
	bin, session, repo := scratchFixture(t)
	if err := os.Mkdir(filepath.Join(session.Path, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(session.Path, ".exchange", "fixture")
	if err := os.Mkdir(fixture, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"go.mod": "module example.com/scratch\n\ngo 1.24\n", "main.go": "package main\nfunc main() {}\n"} {
		if err := os.WriteFile(filepath.Join(fixture, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	baseline := exec.Command("go", "build", "-buildvcs=true", ".")
	baseline.Dir, baseline.Env = fixture, append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	if out, err := baseline.CombinedOutput(); err == nil || !strings.Contains(string(out), "error obtaining VCS status") {
		t.Fatalf("empty .git reproduction: %v: %s", err, out)
	}
	cmd := exec.Command(bin, "env", "exec", "--session", session.ID, "--scratch", "--", "sh", "-c", `mkdir "$TMPDIR/fixture"; cp "$1/go.mod" "$1/main.go" "$TMPDIR/fixture/"; go -C "$TMPDIR/fixture" build -buildvcs=true .`, "fixture", fixture)
	cmd.Dir, cmd.Env = repo, append(os.Environ(), "GOWORK=off", "GOFLAGS=")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("scratch fixture build: %v: %s", err, out)
	}
}

func TestEnvExecScratchReclaimsOnlyCompletedOwnersBelowBudget(t *testing.T) {
	bin, session, repo := scratchFixture(t)
	cmd := exec.Command(bin, "env", "exec", "--session", session.ID, "--scratch", "--", "sh", "-c", `mkdir "$TMPDIR/mod"; printf data > "$TMPDIR/mod/payload"; chmod 0555 "$TMPDIR/mod"; printf '%s\n' "$TMPDIR"; sleep 60 & wait`)
	cmd.Dir, cmd.Env = repo, os.Environ()
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	tmp, err := bufio.NewReader(output).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	run := filepath.Dir(strings.TrimSpace(tmp))
	options, ref := scratchOwnerFixture(t, cmd, session, run)
	item := env.Reclaimable{SessionID: session.ID, Kind: env.ReclaimCommandScratch, Path: run}
	if err := env.Reclaim(item); err == nil {
		t.Fatal("active scope was reclaimable")
	}
	if info, err := os.Stat(filepath.Join(run, "tmp", "mod")); err != nil || info.Mode().Perm() != 0o555 {
		t.Fatalf("active scope permissions changed: %v %v", info, err)
	}
	missing := filepath.Join(filepath.Dir(run), "run-missing")
	corrupt := filepath.Join(filepath.Dir(run), "run-corrupt")
	for _, path := range []string{missing, corrupt} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "keep"), []byte("uncertain"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(corrupt, "owner.json"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(env.SessionExchangePath(session.ID), "artifacts", "keep")
	if err := os.MkdirAll(filepath.Dir(artifact), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(artifact, []byte("evidence"), 0o600); err != nil {
		t.Fatal(err)
	}
	const budget = 1 << 40
	trim, err := env.TrimStorage(time.Now(), budget, budget, 24*time.Hour, false)
	if err != nil || trim.Removed != 0 {
		t.Fatalf("active maintenance: %+v: %v", trim, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := processowner.Stop(ctx, options, ref); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.RegisterHold("id:"+session.ID, "fixture", "scratch", "Keep command scratch", ""); err != nil {
		t.Fatal(err)
	}
	held, err := env.ReclaimableItems(env.ReclaimOptions{Now: time.Now()})
	if err != nil || len(held.Items) != 0 {
		t.Fatalf("held command scratch report: %+v, %v", held, err)
	}
	if err := env.Reclaim(item); err == nil || !strings.Contains(err.Error(), "held by fixture scratch") {
		t.Fatalf("reclaim of held command scratch = %v", err)
	}
	if _, _, err := env.ReleaseHold("id:"+session.ID, "fixture", "scratch"); err != nil {
		t.Fatal(err)
	}
	preview, err := env.TrimStorage(time.Now(), budget, budget, 24*time.Hour, true)
	if err != nil || preview.Removed != 1 || preview.Before <= preview.After {
		t.Fatalf("completed preview: %+v: %v", preview, err)
	}
	if _, err := os.Stat(run); err != nil {
		t.Fatal("dry run removed scratch", err)
	}
	alias := filepath.Join(filepath.Dir(run), "run-alias")
	if err := os.Symlink(run, alias); err != nil {
		t.Fatal(err)
	}
	if err := env.Reclaim(env.Reclaimable{Kind: env.ReclaimCommandScratch, Path: alias}); err == nil {
		t.Fatal("scratch symlink accepted")
	}
	t.Run("maintenance reports blocked scratch cleanup", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses directory write permissions")
		}
		if err := os.Chmod(run, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(run, 0o700) })
		t.Setenv("HOME", t.TempDir())
		t.Setenv("PATH", t.TempDir())
		limits := config.Maintenance{StorageMaxGB: 2}.WithDefaults()
		report := runMaintenance(ctx, limits, maintainOptions{SkipIdle: true})
		if report.StorageMax != 2*gib || report.Storage == nil ||
			report.Storage.Items != 1 || report.Storage.Removed != 0 || report.Storage.Before <= 0 {
			t.Fatalf("storage limit = %d, report = %+v", report.StorageMax, report.Storage)
		}
		if warnings := strings.Join(report.Warnings, "\n"); !strings.Contains(warnings, "storage: ") ||
			!strings.Contains(warnings, "permission denied") || !strings.Contains(warnings, filepath.Join(run, "tmp")) {
			t.Fatalf("storage cleanup warning missing: %v", report.Warnings)
		}
	})
	trim, err = env.TrimStorage(time.Now(), budget, budget, 24*time.Hour, false)
	if err != nil || trim.Removed != 1 {
		t.Fatalf("completed maintenance: %+v: %v", trim, err)
	}
	if _, err := os.Stat(run); !os.IsNotExist(err) {
		t.Fatalf("completed scratch survived: %v", err)
	}
	for _, path := range []string{missing, corrupt, artifact, repo} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("protected path %s: %v", path, err)
		}
	}
	if err := env.Reclaim(env.Reclaimable{Kind: env.ReclaimCommandScratch, Path: repo}); err == nil {
		t.Fatal("source accepted as scratch")
	}
}

func TestEnvExecScratchSignalCleans(t *testing.T) {
	bin, session, repo := scratchFixture(t)
	cmd := exec.Command(bin, "env", "exec", "--session", session.ID, "--scratch", "--", "sh", "-c", `printf '%s\n' "$TMPDIR"; sleep 60 & wait`)
	cmd.Dir, cmd.Env = repo, os.Environ()
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	reader := bufio.NewReader(output)
	tmp, err := reader.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	scratchOwnerFixture(t, cmd, session, filepath.Dir(strings.TrimSpace(tmp)))
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("interrupted command succeeded")
	}
	if _, err := os.Stat(filepath.Dir(strings.TrimSpace(tmp))); !os.IsNotExist(err) {
		t.Fatalf("interrupted scratch survived: %v", err)
	}
}
