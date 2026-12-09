package env

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A worktree removal that outlives xwing can still be deleting files a caller was
// told are gone.
func TestBoundCancellationStopsGit(t *testing.T) {
	restore := bindForTest(t)
	defer restore()

	repo := initRepoForCancel(t, t.TempDir())
	remote, asked := blockedGitRemote(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	BindCancellation(ctx)

	done := make(chan error, 1)
	go func() {
		_, fetchErr := git(repo, "fetch", remote)
		done <- fetchErr
	}()

	// safety: git speaks the fetch request from inside the child, so a remote that never
	// answers leaves that child blocked on the pipe git() gave it.
	select {
	case <-asked:
	case err := <-done:
		t.Fatalf("git returned before it ever blocked on the remote: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("git never reached the remote, so nothing is being canceled")
	}
	select {
	case err := <-done:
		t.Fatalf("git returned while its request was still unanswered: %v", err)
	default:
	}

	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a canceled git call reported success")
		}
		assertKilledByCancellation(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("a canceled git call never returned")
	}
}

// A caller that never binds cancellation gets a plain, uncanceled git.
func TestUnboundCancellationLeavesGitUncanceled(t *testing.T) {
	restore := bindForTest(t)
	defer restore()
	cancellation.Store(nil)

	repo := initRepoForCancel(t, t.TempDir())
	out, err := git(repo, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		t.Fatalf("uncanceled git failed: %v", err)
	}
	if strings.TrimSpace(out) == "" {
		t.Fatal("uncanceled git returned nothing")
	}
}

// blockedGitRemote returns a git:// URL served by a listener that reads the fetch
// request and never answers, plus a channel closed once the request arrives, so
// "git is blocked" is observed rather than waited out.
func blockedGitRemote(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("could not open a local git remote: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	held := make(chan struct{})
	t.Cleanup(func() { close(held) })
	asked := make(chan struct{})
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		if _, readErr := conn.Read(make([]byte, 1)); readErr != nil {
			return
		}
		close(asked)
		<-held
	}()
	return "git://" + listener.Addr().String() + "/blocked.git", asked
}

func bindForTest(t *testing.T) func() {
	t.Helper()
	previous := cancellation.Load()
	return func() { cancellation.Store(previous) }
}

// isolateGitConfig closes the environment configuration tier, which outranks the
// repository-local config initRepoForCancel writes, so the fixture's own
// commit.gpgsign=false cannot defend itself. It closes it by allowing rather than
// blocking: a list of known-hostile names cannot promise completeness.
func isolateGitConfig(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, _, ok := strings.Cut(kv, "="); ok && strings.HasPrefix(name, "GIT_") {
			unsetenvForTest(t, name)
		}
	}
	isolateGitConfigFiles(t)
	// safety: git:// is the transport the blocking fixture depends on.
	t.Setenv("GIT_ALLOW_PROTOCOL", "git")
}

// isolateGitConfigFiles closes only the file-backed tier, kept separate so the
// hermeticity negative control can run with the environment tier open.
func isolateGitConfigFiles(t *testing.T) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
}

// t.Setenv registers the restoration; the os.Unsetenv after it makes the variable
// genuinely absent rather than empty, which git reads differently -- an empty
// GIT_CONFIG_COUNT is a parse error.
func unsetenvForTest(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	os.Unsetenv(name)
}

func initRepoForCancel(t *testing.T, dir string) string {
	t.Helper()
	isolateGitConfig(t)
	repo, err := buildRepoForCancel(dir)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

// buildRepoForCancel returns the first failure instead of ending the test, so the
// hermeticity negative control can require one.
func buildRepoForCancel(dir string) (string, error) {
	repo := filepath.Join(dir, "repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		return "", err
	}
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@example.com"},
		{"config", "user.name", "test"},
		{"config", "commit.gpgsign", "false"},
		{"commit", "--allow-empty", "-q", "-m", "root"},
	} {
		if _, err := git(repo, args...); err != nil {
			return "", err
		}
	}
	return repo, nil
}
