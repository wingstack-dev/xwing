package staleness

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

type testRepo struct {
	t   *testing.T
	dir string
}

func newTestRepo(t *testing.T) *testRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	r := &testRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q")
	return r
}

func (r *testRepo) git(args ...string) string {
	r.t.Helper()
	base := []string{
		"-C", r.dir,
		"-c", "user.name=t", "-c", "user.email=t@t",
		"-c", "commit.gpgsign=false",
	}
	cmd := exec.Command("git", append(base, args...)...)
	cmd.Env = gitenv.Environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (r *testRepo) commit(name, subject, body string) string {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, name), []byte(subject), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", "-A")
	msg := subject
	if body != "" {
		msg += "\n\n" + body
	}
	r.git("commit", "-q", "-m", msg)
	return r.head()
}

func (r *testRepo) head() string {
	return trimNL(r.git("rev-parse", "HEAD"))
}

func trimNL(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}

func TestChangesClassifiesConventionalCommits(t *testing.T) {
	r := newTestRepo(t)
	from := r.commit("a", "chore: seed", "")
	r.commit("b", "feat(env): isolated state dir", "")
	r.commit("c", "fix: prune stale worktrees", "")
	r.commit("d", "feat!: drop XWING_STATE_DIR env var", "")
	to := r.commit("e", "refactor(env): rename source dir var",
		"BREAKING CHANGE: XWING_SOURCE is now XWING_SOURCE_DIR")

	changes, err := Changes(r.dir, from, to)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if len(changes) != 4 {
		t.Fatalf("expected 4 commits in range, got %d: %+v", len(changes), changes)
	}

	byType := map[string]Change{}
	for _, c := range changes {
		byType[c.Subject] = c
	}

	feat := byType["feat(env): isolated state dir"]
	if feat.Type != "feat" || feat.Breaking {
		t.Errorf("feat misclassified: %+v", feat)
	}
	fix := byType["fix: prune stale worktrees"]
	if fix.Type != "fix" || fix.Breaking {
		t.Errorf("fix misclassified: %+v", fix)
	}
	bang := byType["feat!: drop XWING_STATE_DIR env var"]
	if bang.Type != "feat" || !bang.Breaking {
		t.Errorf("feat! not marked breaking: %+v", bang)
	}
	footer := byType["refactor(env): rename source dir var"]
	if footer.Type != "refactor" || !footer.Breaking {
		t.Errorf("BREAKING CHANGE footer not detected: %+v", footer)
	}
	if footer.BreakingBody != "XWING_SOURCE is now XWING_SOURCE_DIR" {
		t.Errorf("breaking body not captured: %q", footer.BreakingBody)
	}
}

func TestChangesEmptyRange(t *testing.T) {
	r := newTestRepo(t)
	head := r.commit("a", "feat: one", "")
	changes, err := Changes(r.dir, head, head)
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("expected empty range, got %d", len(changes))
	}
}

func TestChangesUnknownFromErrors(t *testing.T) {
	r := newTestRepo(t)
	head := r.commit("a", "feat: one", "")
	if _, err := Changes(r.dir, "deadbeefdeadbeefdeadbeefdeadbeefdeadbeef", head); err == nil {
		t.Fatal("expected error for a from-commit the checkout doesn't contain")
	}
}

func TestCompareURLFromGitHubRemote(t *testing.T) {
	r := newTestRepo(t)
	r.git("remote", "add", "origin", "git@github.com:wingstack-dev/xwing.git")
	got := CompareURL(r.dir, "aaaa", "bbbb")
	want := "https://github.com/wingstack-dev/xwing/compare/aaaa...bbbb"
	if got != want {
		t.Fatalf("CompareURL = %q, want %q", got, want)
	}
}

func TestCompareURLNoRemote(t *testing.T) {
	r := newTestRepo(t)
	if got := CompareURL(r.dir, "aaaa", "bbbb"); got != "" {
		t.Fatalf("expected empty compare URL with no remote, got %q", got)
	}
}

func TestRemoteToHTTPS(t *testing.T) {
	cases := map[string]string{
		"git@github.com:owner/repo.git":       "https://github.com/owner/repo",
		"https://github.com/owner/repo.git":   "https://github.com/owner/repo",
		"https://github.com/owner/repo":       "https://github.com/owner/repo",
		"ssh://git@github.com/owner/repo.git": "https://github.com/owner/repo",
		"/local/path/repo":                    "",
		"":                                    "",
	}
	for in, want := range cases {
		if got := remoteToHTTPS(in); got != want {
			t.Errorf("remoteToHTTPS(%q) = %q, want %q", in, got, want)
		}
	}
}
