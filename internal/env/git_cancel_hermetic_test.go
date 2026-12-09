package env

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

type hostileGitEnvironment struct {
	name string
	vars map[string]string
}

// hostileGitEnvironments are the environment-backed vectors that reach a git child
// through gitenv.Environ, which strips only the GIT_DIR binding family.
// emptyGnupgHome must hold no secret key, so the signing vectors fail on every
// machine rather than only where no key is loaded.
func hostileGitEnvironments(emptyGnupgHome string) []hostileGitEnvironment {
	return []hostileGitEnvironment{
		{"GIT_ALLOW_PROTOCOL omits git", map[string]string{
			"GIT_ALLOW_PROTOCOL": "https",
		}},
		{"GIT_CONFIG_COUNT signs commits", map[string]string{
			"GIT_CONFIG_COUNT":   "1",
			"GIT_CONFIG_KEY_0":   "commit.gpgsign",
			"GIT_CONFIG_VALUE_0": "true",
			"GNUPGHOME":          emptyGnupgHome,
		}},
		{"GIT_CONFIG_PARAMETERS signs commits", map[string]string{
			"GIT_CONFIG_PARAMETERS": "'commit.gpgsign=true'",
			"GNUPGHOME":             emptyGnupgHome,
		}},
		{"GIT_CONFIG_COUNT forbids the git protocol", map[string]string{
			"GIT_CONFIG_COUNT":   "1",
			"GIT_CONFIG_KEY_0":   "protocol.git.allow",
			"GIT_CONFIG_VALUE_0": "never",
		}},
		{"GIT_TRACE pollutes git's output", map[string]string{
			"GIT_TRACE": "1",
		}},
		{"GIT_PROXY_COMMAND fails the git transport", map[string]string{
			"GIT_PROXY_COMMAND": "/bin/false",
		}},
		{"every vector at once", map[string]string{
			"GIT_ALLOW_PROTOCOL":    "https",
			"GIT_CONFIG_COUNT":      "2",
			"GIT_CONFIG_KEY_0":      "commit.gpgsign",
			"GIT_CONFIG_VALUE_0":    "true",
			"GIT_CONFIG_KEY_1":      "protocol.git.allow",
			"GIT_CONFIG_VALUE_1":    "never",
			"GIT_CONFIG_PARAMETERS": "'commit.gpgsign=true'",
			"GIT_TRACE":             "1",
			"GIT_PROXY_COMMAND":     "/bin/false",
			"GNUPGHOME":             emptyGnupgHome,
		}},
	}
}

// The environment tier outranks the repository-local config the fixture writes, so
// a hardened runner must not be able to decide whether these tests pass.
func TestHostileGitEnvironmentsDoNotReachTheCancellationFixture(t *testing.T) {
	for _, hostile := range hostileGitEnvironments(t.TempDir()) {
		t.Run(hostile.name, func(t *testing.T) {
			armHostileGitEnvironment(t, hostile)
			isolateGitConfig(t)
			if err := exerciseCancellationFixture(t, t.TempDir()); err != nil {
				t.Fatalf("a hostile git environment reached the fixture: %v", err)
			}
		})
	}
}

// Negative control: with only the file-backed half in place every vector breaks the
// fixture, so removing the environment half fails loudly instead of quietly
// reducing coverage.
func TestWithoutEnvironmentIsolationAHostileGitEnvironmentBreaksTheFixture(t *testing.T) {
	for _, hostile := range hostileGitEnvironments(t.TempDir()) {
		t.Run(hostile.name, func(t *testing.T) {
			armHostileGitEnvironment(t, hostile)
			isolateGitConfigFiles(t)
			err := exerciseCancellationFixture(t, t.TempDir())
			if err == nil {
				t.Fatal("the fixture survived with the environment tier open, so closing it is not what keeps the fixture standing")
			}
			t.Logf("broke the fixture, as it must: %v", err)
		})
	}
}

func armHostileGitEnvironment(t *testing.T, hostile hostileGitEnvironment) {
	t.Helper()
	for name, value := range hostile.vars {
		t.Setenv(name, value)
	}
}

// exerciseCancellationFixture runs the three things ambient git configuration can
// reach: the shared repository setup, a numeric git output read back, and the
// git:// fetch. It returns the first failure so both directions can assert on it.
func exerciseCancellationFixture(t *testing.T, dir string) error {
	t.Helper()
	repo, err := buildRepoForCancel(dir)
	if err != nil {
		return err
	}
	out, err := git(repo, "rev-list", "--count", "HEAD")
	if err != nil {
		return err
	}
	if _, err := strconv.Atoi(strings.TrimSpace(out)); err != nil {
		return fmt.Errorf("git printed %q where the process-group test parses a number: %w", out, err)
	}
	return reachesTheBlockingRemote(t, repo)
}

// reachesTheBlockingRemote reports whether a git:// fetch blocked at the remote. A
// transport git refuses to speak never blocks, so it gives the test nothing to
// cancel.
func reachesTheBlockingRemote(t *testing.T, repo string) error {
	t.Helper()
	restore := bindForTest(t)
	defer restore()

	remote, asked := blockedGitRemote(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	BindCancellation(ctx)

	done := make(chan error, 1)
	go func() {
		_, fetchErr := git(repo, "fetch", remote)
		done <- fetchErr
	}()
	select {
	case <-asked:
		cancel()
		<-done
		return nil
	case err := <-done:
		return fmt.Errorf("git fetch returned without reaching the remote: %w", err)
	case <-time.After(20 * time.Second):
		cancel()
		<-done
		return errors.New("git fetch never reached the remote")
	}
}
