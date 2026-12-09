package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateGate(t *testing.T) {
	cases := []struct {
		name                  string
		hasBreaking, yes, tty bool
		want                  updateAction
	}{
		{"clean range proceeds", false, false, false, actionProceed},
		{"clean range proceeds even on tty", false, false, true, actionProceed},
		{"breaking with --yes proceeds", true, true, false, actionProceed},
		{"breaking on tty prompts", true, false, true, actionPrompt},
		{"breaking unattended refuses", true, false, false, actionRefuse},
		{"breaking --yes wins over no tty", true, true, false, actionProceed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := updateGate(tc.hasBreaking, tc.yes, tc.tty); got != tc.want {
				t.Fatalf("updateGate(%v,%v,%v) = %d, want %d",
					tc.hasBreaking, tc.yes, tc.tty, got, tc.want)
			}
		})
	}
}

func TestChangelogBreakingLines(t *testing.T) {
	dir := t.TempDir()
	changelog := `# Changelog

## [Unreleased]
### Changed
- **env (Breaking):** renamed XWING_SOURCE to XWING_SOURCE_DIR. See migrations.
- **cli:** a non-breaking line.

## [older]
- **cli (Breaking):** an old break that must not be reported.
`
	if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte(changelog), 0o644); err != nil {
		t.Fatal(err)
	}
	lines := changelogBreakingLines(dir)
	if len(lines) != 1 {
		t.Fatalf("expected 1 breaking line from [Unreleased], got %d: %v", len(lines), lines)
	}
	if want := "- **env (Breaking):** renamed XWING_SOURCE to XWING_SOURCE_DIR. See migrations."; lines[0] != want {
		t.Fatalf("breaking line = %q, want %q", lines[0], want)
	}
}

// Prose and fenced code in [Unreleased] can name the marker without being an
// entry. Only list items are entries.
func TestChangelogBreakingLinesIgnoresNonBullets(t *testing.T) {
	dir := t.TempDir()
	changelog := "# Changelog\n\n" +
		"## [Unreleased]\n" +
		"Breaking changes carry an inline (Breaking) marker; see VERSIONING.md.\n" +
		"\n" +
		"```\n" +
		"- **cli (Breaking):** a code sample, not an entry.\n" +
		"```\n" +
		"\n" +
		"- **cli:** a non-breaking entry.\n"
	if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte(changelog), 0o644); err != nil {
		t.Fatal(err)
	}
	if lines := changelogBreakingLines(dir); len(lines) != 0 {
		t.Fatalf("prose and fenced code must not count as entries, got %v", lines)
	}
}

func TestChangelogBreakingLinesMissingFile(t *testing.T) {
	if lines := changelogBreakingLines(t.TempDir()); lines != nil {
		t.Fatalf("expected nil for missing CHANGELOG, got %v", lines)
	}
}

// syncFixture returns a clone of a bare origin whose main is one commit ahead.
func syncFixture(t *testing.T) (source, originHead string) {
	t.Helper()
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	versionFixtureGit(t, root, "init", "-q", "--bare", "-b", "main", origin)
	commit := func(dir, name string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		versionFixtureGit(t, dir, "add", name)
		versionFixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "-qm", name)
	}
	pusher := filepath.Join(root, "pusher")
	versionFixtureGit(t, root, "clone", "-q", origin, pusher)
	commit(pusher, "first")
	versionFixtureGit(t, pusher, "push", "-q", "origin", "HEAD:main")
	source = filepath.Join(root, "source")
	versionFixtureGit(t, root, "clone", "-q", origin, source)
	commit(pusher, "second")
	versionFixtureGit(t, pusher, "push", "-q", "origin", "HEAD:main")
	return source, versionFixtureGit(t, pusher, "rev-parse", "HEAD")
}

func TestSyncSourceFastForwardsOnlyACleanDefaultBranch(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		prepare    func(t *testing.T, dir string)
	}{
		{"clean main", "fast-forwarded", func(*testing.T, string) {}},
		{"uncommitted", "uncommitted or untracked changes", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "draft"), []byte("wip"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"ignored file in the way", "the fast-forward failed", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, ".git", "info", "exclude"), []byte("second\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "second"), []byte("local data"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"other branch", `on "topic", not main`, func(t *testing.T, dir string) {
			versionFixtureGit(t, dir, "checkout", "-q", "-b", "topic")
		}},
		{"local commit", "1 commit not on origin/main", func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, "local"), []byte("local"), 0o600); err != nil {
				t.Fatal(err)
			}
			versionFixtureGit(t, dir, "add", "local")
			versionFixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "local")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, originHead := syncFixture(t)
			tc.prepare(t, source)
			before := versionFixtureGit(t, source, "rev-parse", "HEAD")
			var out strings.Builder
			syncSource(&out, source)
			after := versionFixtureGit(t, source, "rev-parse", "HEAD")
			if !strings.Contains(out.String(), tc.want) {
				t.Fatalf("message %q does not say %q", out.String(), tc.want)
			}
			if tc.want == "fast-forwarded" {
				if after != originHead {
					t.Fatalf("HEAD %s, want origin/main %s", after, originHead)
				}
				return
			}
			if after != before {
				t.Fatal("an unsafe checkout moved")
			}
			if !strings.Contains(out.String(), "behind origin/main") {
				t.Fatalf("message %q does not say the checkout is behind", out.String())
			}
		})
	}
}

func TestSyncSourceIsSilentWhenCurrentAndNamesAMissingOrigin(t *testing.T) {
	source, _ := syncFixture(t)
	var out strings.Builder
	syncSource(&out, source)
	out.Reset()
	syncSource(&out, source)
	if out.Len() != 0 {
		t.Fatalf("current checkout printed %q", out.String())
	}
	dir, _ := versionFixture(t)
	syncSource(&out, dir)
	if !strings.Contains(out.String(), "no origin remote") {
		t.Fatalf("missing origin message: %q", out.String())
	}
}
