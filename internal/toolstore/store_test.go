package toolstore

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// toolRepo builds a binary printing a marker, so a test can tell two revisions
// apart by running them.
type toolRepo struct {
	dir  string
	tool string
}

func newToolRepo(t *testing.T) *toolRepo {
	t.Helper()
	t.Setenv("GOFLAGS", "")
	dir := t.TempDir()
	r := &toolRepo{dir: dir, tool: "pinme"}
	write(t, filepath.Join(dir, "go.mod"), "module example.com/pinme\n\ngo 1.24\n")
	run(t, dir, "git", "init", "--quiet", "-b", "main")
	run(t, dir, "git", "config", "user.email", "t@example.com")
	run(t, dir, "git", "config", "user.name", "t")
	run(t, dir, "git", "config", "commit.gpgsign", "false")
	return r
}

func (r *toolRepo) commit(t *testing.T, marker string) string {
	t.Helper()
	write(t, filepath.Join(r.dir, "cmd", r.tool, "main.go"),
		"package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\""+marker+"\") }\n")
	run(t, r.dir, "git", "add", "-A")
	run(t, r.dir, "git", "commit", "--quiet", "-m", marker)
	cmd := exec.Command("git", "-C", r.dir, "rev-parse", "HEAD")
	cmd.Env = gitenv.Environ()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("rev-parse: %v", err)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	// hack: same scrub as gitenv.Environ() in production: GIT_INDEX_FILE, set by the gate
	// runner, would misdirect git to the test runner's repo.
	cmd.Env = gitenv.Environ()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// output proves which revision a path actually resolves rather than trusting the
// path's name.
func output(t *testing.T, bin string) string {
	t.Helper()
	out, err := exec.Command(bin).Output()
	if err != nil {
		t.Fatalf("run %s: %v", bin, err)
	}
	return strings.TrimSpace(string(out))
}

func useStore(t *testing.T) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), "toolstore")
	t.Setenv("XWING_TOOLSTORE", root)
	return root
}

func TestInstallWritesARevisionAndMovesTheCurrentPointer(t *testing.T) {
	useStore(t)
	repo := newToolRepo(t)
	rev := repo.commit(t, "one")

	res, err := Install(repo.dir, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Rev != rev || !res.Built || !res.Promoted {
		t.Fatalf("unexpected install result %+v (want rev %s, built, promoted)", res, rev)
	}
	if got := output(t, res.Path); got != "one" {
		t.Errorf("store binary printed %q, want %q", got, "one")
	}
	cur, err := Current(repo.tool)
	if err != nil || cur != rev {
		t.Fatalf("current = %q (%v), want %s", cur, err, rev)
	}
}

func TestInstallRefusesACheckoutWithUncommittedChanges(t *testing.T) {
	useStore(t)
	repo := newToolRepo(t)
	repo.commit(t, "one")
	write(t, filepath.Join(repo.dir, "cmd", repo.tool, "main.go"),
		"package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"scratch\") }\n")

	_, err := Install(repo.dir, "", "", true)
	if err == nil {
		t.Fatal("expected a refusal: a modified tree has no commit to file the build under")
	}
	if !strings.Contains(err.Error(), "uncommitted changes") {
		t.Errorf("error should name the dirty tree, got: %v", err)
	}
}

// The admission check stops a build with no usable identity from being filed under
// a revision name.
func TestInstallRefusesABuildStampedWithADifferentCommit(t *testing.T) {
	useStore(t)
	repo := newToolRepo(t)
	first := repo.commit(t, "one")
	second := repo.commit(t, "two")

	if _, err := Install(repo.dir, second, "", true); err != nil {
		t.Fatal(err)
	}
	built := BinPath(repo.tool, second)

	err := verifyRevision(built, first)
	if err == nil {
		t.Fatal("expected a refusal: the binary is not built from the requested commit")
	}
	for _, want := range []string{first[:12], second[:12]} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error should name both commits, got: %v", err)
		}
	}
}

func TestInstallRefusesABinaryCarryingNoBuildStamp(t *testing.T) {
	useStore(t)
	bin := filepath.Join(t.TempDir(), "notgo")
	write(t, bin, "#!/bin/sh\nexit 0\n")

	err := verifyRevision(bin, strings.Repeat("a", 40))
	if err == nil {
		t.Fatal("expected a refusal: nothing identifies a binary with no build stamp")
	}
}

// An environment holding a pin keeps resolving its own revision through a release,
// and one created afterward picks up the new one.
func TestAPinnedEnvironmentKeepsItsRevisionThroughARelease(t *testing.T) {
	useStore(t)
	repo := newToolRepo(t)
	old := repo.commit(t, "one")
	if _, err := Install(repo.dir, "", "", true); err != nil {
		t.Fatal(err)
	}

	held := filepath.Join(t.TempDir(), "held")
	heldState := filepath.Join(t.TempDir(), "held-state")
	if err := os.MkdirAll(held, 0o755); err != nil {
		t.Fatal(err)
	}
	pinned, err := Pin(held, heldState)
	if err != nil {
		t.Fatal(err)
	}
	if pinned.Tools[repo.tool] != old {
		t.Fatalf("pinned %s, want %s", pinned.Tools[repo.tool], old)
	}

	next := repo.commit(t, "two")
	res, err := Install(repo.dir, "", "", true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Promoted || res.Rev != next {
		t.Fatalf("release did not move the pointer: %+v", res)
	}

	// safety: running through the shim proves it -- not the path's name, the binary's output.
	if got := output(t, filepath.Join(pinned.Bin, repo.tool)); got != "one" {
		t.Errorf("held environment ran %q after the release, want %q", got, "one")
	}
	after, _, err := Load(heldState)
	if err != nil {
		t.Fatal(err)
	}
	if after.Tools[repo.tool] != old {
		t.Errorf("held manifest now says %s, want %s", after.Tools[repo.tool], old)
	}

	fresh := filepath.Join(t.TempDir(), "fresh")
	freshState := filepath.Join(t.TempDir(), "fresh-state")
	if err := os.MkdirAll(fresh, 0o755); err != nil {
		t.Fatal(err)
	}
	m, err := Pin(fresh, freshState)
	if err != nil {
		t.Fatal(err)
	}
	if m.Tools[repo.tool] != next {
		t.Fatalf("fresh environment pinned %s, want %s", m.Tools[repo.tool], next)
	}
	if got := output(t, filepath.Join(m.Bin, repo.tool)); got != "two" {
		t.Errorf("fresh environment ran %q, want %q", got, "two")
	}
}

// A pin must never resolve the environment's own build: a tool is often the harness
// reporting on the change being made to it.
func TestPinResolvesTheCurrentPointerAndNotTheWorktreeBuild(t *testing.T) {
	useStore(t)
	repo := newToolRepo(t)
	released := repo.commit(t, "released")
	if _, err := Install(repo.dir, "", "", true); err != nil {
		t.Fatal(err)
	}
	// safety: committed in the worktree and deliberately never installed, so the pointer still
	// names the release.
	wip := repo.commit(t, "work-in-progress")
	if wip == released {
		t.Fatal("fixture did not produce a second commit")
	}

	worktree := repo.dir
	state := filepath.Join(t.TempDir(), "state")
	m, err := Pin(worktree, state)
	if err != nil {
		t.Fatal(err)
	}
	if m.Tools[repo.tool] != released {
		t.Fatalf("pin resolved %s, want the released %s", m.Tools[repo.tool], released)
	}
	if got := output(t, filepath.Join(m.Bin, repo.tool)); got != "released" {
		t.Errorf("environment ran %q, want the released build %q", got, "released")
	}
}

func TestPromoteRefusesARevisionTheStoreDoesNotHold(t *testing.T) {
	useStore(t)
	err := Promote("pinme", strings.Repeat("b", 40))
	if err == nil {
		t.Fatal("expected a refusal: the pointer must never name a missing revision")
	}
	if !strings.Contains(err.Error(), "not in the tool store") {
		t.Errorf("error should say the revision is absent, got: %v", err)
	}
}

func TestConcurrentPromotionsKeepRevisionsAvailable(t *testing.T) {
	useStore(t)
	const tool = "pinme"
	const workers = 32
	revs := []string{strings.Repeat("a", 40), strings.Repeat("b", 40)}
	for _, rev := range revs {
		write(t, BinPath(tool, rev), rev)
	}
	if err := Promote(tool, revs[0]); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, workers)
	for worker := 0; worker < workers; worker++ {
		go func(worker int) {
			<-start
			for attempt := 0; attempt < 8; attempt++ {
				if err := Promote(tool, revs[worker%len(revs)]); err != nil {
					results <- err
					return
				}
				if data, err := os.ReadFile(filepath.Join(currentLink(tool), tool)); err != nil {
					results <- err
					return
				} else if string(data) != revs[0] && string(data) != revs[1] {
					results <- fmt.Errorf("current points to unexpected binary %q", data)
					return
				}
			}
			results <- nil
		}(worker)
	}
	close(start)
	for worker := 0; worker < workers; worker++ {
		if err := <-results; err != nil {
			t.Errorf("concurrent promotion: %v", err)
		}
	}
	for _, rev := range revs {
		if data, err := os.ReadFile(BinPath(tool, rev)); err != nil || string(data) != rev {
			t.Errorf("revision %s changed: %q, %v", rev, data, err)
		}
	}
	entries, err := os.ReadDir(ToolDir(tool))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "current" && entry.Name() != "revs" {
			t.Errorf("promotion left temporary path %s", entry.Name())
		}
	}
}

func TestFailedPromotionRemovesTemporaryPath(t *testing.T) {
	useStore(t)
	const tool = "pinme"
	rev := strings.Repeat("a", 40)
	write(t, BinPath(tool, rev), rev)
	if err := os.Mkdir(currentLink(tool), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := Promote(tool, rev); err == nil {
		t.Fatal("promotion should fail when current is a directory")
	}
	entries, err := os.ReadDir(ToolDir(tool))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.Name() != "current" && entry.Name() != "revs" {
			t.Errorf("failed promotion left temporary path %s", entry.Name())
		}
	}
}

func TestLinkedInstallBuildsRequestedRevisionAndCleansFailedStaging(t *testing.T) {
	root := useStore(t)
	repo := newToolRepo(t)
	first := repo.commit(t, "one")
	second := repo.commit(t, "two")
	linked := filepath.Join(t.TempDir(), "linked")
	run(t, repo.dir, "git", "worktree", "add", "--detach", linked, second)
	res, err := Install(linked, first, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyRevision(res.Path, first); err != nil {
		t.Fatal(err)
	}
	if got := output(t, res.Path); got != "one" {
		t.Fatalf("built %q", got)
	}
	secondBuild, err := Install(linked, second, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyRevision(secondBuild.Path, second); err != nil {
		t.Fatal(err)
	}
	run(t, linked, "git", "config", "status.showUntrackedFiles", "no")
	write(t, filepath.Join(linked, "new.go"), "package main\n")
	if _, err := Install(linked, second, "", true); err == nil {
		t.Fatal("dirty source admitted")
	}
	if err := os.Remove(filepath.Join(linked, "new.go")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(linked, "cmd", repo.tool, "main.go"), "not Go\n")
	run(t, linked, "git", "add", ".")
	run(t, linked, "git", "-c", "core.hooksPath=/dev/null", "commit", "-qm", "broken")
	if _, err := Install(linked, "HEAD", "", true); err == nil {
		t.Fatal("broken source admitted")
	}
	if cur, err := Current(repo.tool); err != nil || cur != first {
		t.Fatalf("current=%s err=%v", cur, err)
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(root), "xwing-toolstore-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatalf("staging remains: %v %v", leftovers, err)
	}
}
