package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// tempHome isolates state and shell startup files.
func tempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	// safety: empty XWING_HOME makes env.Home() fall back to $HOME/.xwing; a stray value from
	// the outer env would skew the asserts.
	t.Setenv("XWING_HOME", "")
	return home
}

const zshIntegration = `eval "$(xwing config shell-init --shell zsh --output plain)"`

func TestInitEnsuresDirsAndSourceExport(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")

	if err := cmdInit(nil); err != nil {
		t.Fatalf("init: %v", err)
	}

	for _, d := range []string{
		filepath.Join(home, ".xwing"),
		filepath.Join(home, ".xwing", "envs"),
		filepath.Join(home, ".xwing", "worktrees"),
		filepath.Join(home, ".xwing", "state"),
	} {
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			t.Errorf("expected dir %s: err=%v", d, err)
		}
	}

	profile := filepath.Join(home, ".zshrc")
	got := readFile(t, profile)
	want := `export XWING_SOURCE_DIR="$HOME/code/xwing"`
	if !strings.Contains(got, want) {
		t.Errorf("profile missing export.\ngot:  %q\nwant contains: %q", got, want)
	}

	if err := cmdInit(nil); err != nil {
		t.Fatalf("second init: %v", err)
	}
	if n := strings.Count(readFile(t, profile), "XWING_SOURCE_DIR"); n != 1 {
		t.Errorf("export appears %d times after re-run, want 1", n)
	}
}

func TestInitRespectsExistingSourceExport(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc_profile")
	existing := "# my profile\nexport XWING_SOURCE_DIR=\"/custom/path/xwing\"\n"
	if err := os.WriteFile(profile, []byte(existing), 0o644); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	if err := cmdInit(nil); err != nil {
		t.Fatalf("init: %v", err)
	}

	if got := readFile(t, profile); !strings.Contains(got, existing) || !strings.Contains(got, zshIntegration) {
		t.Errorf("init did not preserve the export and add shell integration.\ngot: %q", got)
	}
}

func TestInitForceReplacesExistingSourceExport(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc_profile")
	existing := "# my profile\nexport XWING_SOURCE_DIR=\"/custom/path/xwing\"\nalias k=kubectl\n"
	if err := os.WriteFile(profile, []byte(existing), 0o644); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	if err := cmdInit([]string{"--force"}); err != nil {
		t.Fatalf("init --force: %v", err)
	}

	got := readFile(t, profile)
	want := `export XWING_SOURCE_DIR="$HOME/code/xwing"`
	if !strings.Contains(got, want) {
		t.Errorf("--force did not write the default export.\ngot: %q", got)
	}
	if strings.Contains(got, "/custom/path/xwing") {
		t.Errorf("--force left the old value behind.\ngot: %q", got)
	}
	if n := strings.Count(got, "XWING_SOURCE_DIR"); n != 1 {
		t.Errorf("export appears %d times after --force, want 1", n)
	}
	if !strings.Contains(got, "# my profile") || !strings.Contains(got, "alias k=kubectl") {
		t.Errorf("--force disturbed unrelated lines.\ngot: %q", got)
	}
}

func TestInitTreatsGuardedLoaderAsPresent(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc_profile")
	existing := `export XWING_SOURCE_DIR="$HOME/code/xwing"
if command -v xwing >/dev/null 2>&1; then
    _load_cached_zsh_script xwing-shell-init xwing config shell-init --shell zsh --output plain
fi
`
	if err := os.WriteFile(profile, []byte(existing), 0o644); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	if err := cmdInit(nil); err != nil {
		t.Fatalf("init: %v", err)
	}

	if got := readFile(t, profile); got != existing {
		t.Errorf("init rewrote a profile that already loads the integration.\ngot:  %q\nwant: %q", got, existing)
	}
}

func TestInitTreatsPlainEvalAsPresent(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc_profile")
	existing := "export XWING_SOURCE_DIR=\"$HOME/code/xwing\"\n" + zshIntegration + "\n"
	if err := os.WriteFile(profile, []byte(existing), 0o644); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	if err := cmdInit(nil); err != nil {
		t.Fatalf("init: %v", err)
	}

	if got := readFile(t, profile); got != existing {
		t.Errorf("init appended over an existing eval.\ngot:  %q\nwant: %q", got, existing)
	}
}

func TestInitReplacesGeneratedLegacyShellLoader(t *testing.T) {
	for _, existingCurrent := range []bool{false, true} {
		t.Run(fmt.Sprint(existingCurrent), func(t *testing.T) {
			home := tempHome(t)
			t.Setenv("SHELL", "/bin/zsh")
			profile := filepath.Join(home, ".zshrc_profile")
			prefix := "export XWING_SOURCE_DIR=/custom/source\nalias k=kubectl\n"
			body := prefix + "eval \"$(xwing shell-init zsh)\"\n"
			if existingCurrent {
				body += zshIntegration + "\n"
			}
			if err := os.WriteFile(profile, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := cmdInit(nil); err != nil {
				t.Fatal(err)
			}
			want := prefix + zshIntegration + "\n"
			if existingCurrent {
				want += zshIntegration + "\n"
			}
			if got := readFile(t, profile); got != want {
				t.Fatalf("shell loader migration: got %q, want %q", got, want)
			}
			if err := cmdInit(nil); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, profile); got != want {
				t.Fatalf("repeat init changed migrated profile: %q", got)
			}
		})
	}
}

func TestShellLoaderMigrationPreservesConditionalBody(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profile")
	body := "if true; then\n  eval \"$(xwing shell-init zsh)\"\nfi\n" + zshIntegration + "\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureShellIntegration(path, zshIntegration); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("migration broke shell syntax: %v: %s", err, out)
	}
	if strings.Contains(readFile(t, path), "$(xwing shell-init") {
		t.Fatal("legacy invocation remains")
	}
}

func TestInitAppendsWhenShellInitIsOnlyCommentedOut(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc_profile")
	existing := "export XWING_SOURCE_DIR=\"$HOME/code/xwing\"\n# eval \"$(xwing config shell-init --shell zsh --output plain)\"\n"
	if err := os.WriteFile(profile, []byte(existing), 0o644); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	if err := cmdInit(nil); err != nil {
		t.Fatalf("init: %v", err)
	}

	got := readFile(t, profile)
	if !strings.HasPrefix(got, existing) {
		t.Errorf("init disturbed the seeded lines.\ngot: %q", got)
	}
	if !strings.Contains(strings.TrimPrefix(got, existing), zshIntegration) {
		t.Errorf("init did not append the integration past the commented line.\ngot: %q", got)
	}
}

func TestInitAppendsShellIntegrationWhenAbsent(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc_profile")
	if err := os.WriteFile(profile, []byte("alias k=kubectl\n"), 0o644); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	if err := cmdInit(nil); err != nil {
		t.Fatalf("init: %v", err)
	}

	got := readFile(t, profile)
	if !strings.Contains(got, zshIntegration) {
		t.Errorf("init did not append the integration.\ngot: %q", got)
	}
	if n := strings.Count(got, "xwing config shell-init"); n != 1 {
		t.Errorf("integration appears %d times, want 1", n)
	}
}

func TestInitIgnoresCommentedSourceExport(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc_profile")
	if err := os.WriteFile(profile, []byte("# export XWING_SOURCE_DIR=\"/old/path\"\n"), 0o644); err != nil {
		t.Fatalf("seed profile: %v", err)
	}

	if err := cmdInit(nil); err != nil {
		t.Fatalf("init: %v", err)
	}

	if got := readFile(t, profile); !strings.Contains(got, xwingSourceExport) {
		t.Errorf("init treated a commented assignment as present.\ngot: %q", got)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func TestInitPrettyPrintsReloadHintAfterChangingSourceExport(t *testing.T) {
	home := tempHome(t)
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(profile, []byte(zshIntegration+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	hint := fmt.Sprintf("open a new shell or run: source %q", profile)
	for _, tc := range []struct {
		name string
		args []string
		want bool
	}{
		{"append export", []string{"-o", "pretty"}, true},
		{"replace export", []string{"-o", "pretty", "--force"}, true},
		{"unchanged profile", []string{"-o", "pretty"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := captureCmdStdout(t, func() error { return cmdInit(tc.args) })
			if err != nil || strings.Contains(out, hint) != tc.want {
				t.Fatalf("reload hint wanted = %v, error = %v, output = %s", tc.want, err, out)
			}
		})
	}
}

func TestInitSelectsShellStartupFile(t *testing.T) {
	for _, tc := range []struct {
		name, shell, profile, loader string
		legacy                       bool
	}{
		{"zsh", "/bin/zsh", ".zshrc", "zsh", false},
		{"bash", "/bin/bash", ".bashrc", "bash", false},
		{"existing zsh profile", "/bin/zsh", ".zshrc_profile", "zsh", true},
		{"bash with existing zsh profile", "/bin/bash", ".bashrc", "bash", true},
		{"unsupported shell", "/bin/fish", ".zshrc", "zsh", false},
		{"empty shell", "", ".zshrc", "zsh", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := tempHome(t)
			t.Setenv("SHELL", tc.shell)
			const existing = "# existing profile\n"
			legacy := filepath.Join(home, ".zshrc_profile")
			if tc.legacy {
				if err := os.WriteFile(legacy, []byte(existing), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			for i := 0; i < 2; i++ {
				if err := cmdInit(nil); err != nil {
					t.Fatal(err)
				}
			}
			got := readFile(t, filepath.Join(home, tc.profile))
			line := fmt.Sprintf(`eval "$(xwing config shell-init --shell %s --output plain)"`, tc.loader)
			if strings.Count(got, line) != 1 || strings.Count(got, xwingSourceExport) != 1 {
				t.Fatalf("expected one export and one %s loader in %s, got %q", tc.loader, tc.profile, got)
			}
			switch {
			case !tc.legacy:
				if _, err := os.Stat(legacy); !os.IsNotExist(err) {
					t.Fatalf("unexpected legacy profile: %v", err)
				}
			case tc.loader == "bash":
				if got := readFile(t, legacy); got != existing {
					t.Fatalf("zsh profile changed during Bash setup: %q", got)
				}
			}
		})
	}
}
