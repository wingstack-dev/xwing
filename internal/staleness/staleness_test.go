package staleness

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestCheckStaysSilentWhenNotBehind(t *testing.T) {
	cases := []struct {
		name       string
		dir, rev   string
		dirty      bool
		head       string
		behind     int
		resolveErr error
	}{
		{name: "no source dir", dir: "", rev: "abc"},
		{name: "no build revision", dir: "/repo", rev: ""},
		{name: "dirty build", dir: "/repo", rev: "abc", dirty: true},
		{name: "current", dir: "/repo", rev: "abc", head: "abc", behind: 0},
		{name: "binary ahead", dir: "/repo", rev: "abc", head: "def", behind: 0},
		{name: "unreadable checkout", dir: "/repo", rev: "abc", resolveErr: exec.ErrNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resolve := func(string, string) (string, int, error) {
				return tc.head, tc.behind, tc.resolveErr
			}
			if got := check("xwing", tc.dir, tc.rev, tc.dirty, resolve); got != "" {
				t.Fatalf("expected no nudge, got %q", got)
			}
		})
	}
}

func TestCheckNudgesWhenBehind(t *testing.T) {
	resolve := func(string, string) (string, int, error) { return "def456", 2, nil }
	got := check("xwing", "/repo", "abc123", false, resolve)
	if !strings.Contains(got, "2 commits behind") {
		t.Fatalf("nudge missing distance: %q", got)
	}
	if !strings.Contains(got, "xwing update") {
		t.Fatalf("nudge missing fix hint: %q", got)
	}
}

func TestMessageSingularAndTool(t *testing.T) {
	one := Message("xwing", "/src", "aaaaaaaaaaaaaa", "bbbbbbbbbbbbbb", 1)
	if !strings.Contains(one, "1 commit behind") {
		t.Fatalf("singular not used: %q", one)
	}
	if !strings.Contains(one, "xwing update") {
		t.Fatalf("tool name not threaded: %q", one)
	}
	if strings.Contains(one, "aaaaaaaaaaaaaa") {
		t.Fatalf("revision not shortened: %q", one)
	}
}

// The real git-backed path end to end: a binary built from the first commit reports
// itself one behind after a second commit lands.
func TestCheckAgainstRealRepo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	dir := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		base := []string{
			"-C", dir,
			"-c", "user.name=t", "-c", "user.email=t@t",
			"-c", "commit.gpgsign=false",
		}
		cmd := exec.Command("git", append(base, args...)...)
		cmd.Env = gitenv.Environ()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "one")
	first := git("rev-parse", "HEAD")

	if msg := Check("xwing", dir, first, false); msg != "" {
		t.Fatalf("expected no nudge at HEAD, got %q", msg)
	}

	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "-A")
	git("commit", "-q", "-m", "two")

	msg := Check("xwing", dir, first, false)
	if !strings.Contains(msg, "1 commit behind") {
		t.Fatalf("expected one-behind nudge, got %q", msg)
	}
}
