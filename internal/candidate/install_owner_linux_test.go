//go:build linux

package candidate

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

func installChild(t *testing.T, pidFile string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if body, e := os.ReadFile(pidFile); e == nil {
			pid, e := strconv.Atoi(strings.TrimSpace(string(body)))
			if e == nil {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("installer child did not report its identity")
	return 0
}

func TestInstallerCancellationReapsOwnedDescendant(t *testing.T) {
	s, session, source := fixture(t)
	cleanupInstallerFixtures(t, source)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	script := "sleep 60 &\nchild=$!\nprintf '%s\\n' \"$child\" > " + quote(pidFile) + "\nwait\n"
	go func() { _, err := s.Install(ctx, session, source, "bitwing", hook(script), io.Discard); done <- err }()
	pid := installChild(t, pidFile)
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0); _ = unix.Close(fd) }()
	cancel()
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("canceled hook succeeded")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("installer cancellation did not finish")
	}
	if err = unix.Kill(pid, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("owned installer descendant remains: %v", err)
	}
	if p, e := s.Pending(session, "bitwing"); e != nil || p != nil {
		t.Fatalf("verified cleanup left pending marker: %+v %v", p, e)
	}
}

func TestExitedInstallerLeaderDoesNotLeaveItsChild(t *testing.T) {
	s, session, source := fixture(t)
	cleanupInstallerFixtures(t, source)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := "sleep 60 &\nprintf '%s\\n' \"$!\" > " + quote(pidFile) + "\n" + goodHook
	_, err := s.Install(context.Background(), session, source, "bitwing", hook(script), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	pid := installChild(t, pidFile)
	if err = unix.Kill(pid, 0); !errors.Is(err, unix.ESRCH) {
		t.Fatalf("descendant survived successful hook: %v", err)
	}
}

func TestIncompleteFirstInstallerRetainsMarkerAndStaging(t *testing.T) {
	s, session, source := fixture(t)
	cleanupInstallerFixtures(t, source)
	// safety: the payload kills only its own retained owner to exercise lost acknowledgement.
	_, err := s.Install(context.Background(), session, source, "bitwing", hook(lostOwnerHook), io.Discard)
	var incomplete *processowner.IncompleteError
	if !errors.As(err, &incomplete) {
		t.Fatalf("owner loss was not explicit: %v", err)
	}
	p, e := s.Pending(session, "bitwing")
	if e != nil || p == nil {
		t.Fatalf("owner loss lost pending marker: %+v %v", p, e)
	}
	if _, e = os.Stat(p.Stage); e != nil {
		t.Fatal("unverified staging was deleted")
	}
	dir, _ := s.toolDir(session, "bitwing")
	if _, e = os.Stat(filepath.Join(dir, "record.json")); !os.IsNotExist(e) {
		t.Fatalf("first incomplete attempt published candidate metadata: %v", e)
	}
	rows, e := s.List(session, false)
	if e != nil || len(rows) != 1 || rows[0].Kind != "pending_install" {
		t.Fatalf("incomplete attempt hidden: %+v %v", rows, e)
	}
	if e = s.Remove(session, "bitwing"); e == nil {
		t.Fatal("unverified installer was forgotten")
	}
	if _, e = os.Stat(source); e != nil {
		t.Fatal("source was removed")
	}
}

func cleanupInstallerFixtures(t *testing.T, source string) {
	t.Helper()
	t.Cleanup(func() {
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return
		}
		marker := "XWING_TOOL_SOURCE=" + source
		for _, entry := range entries {
			pid, e := strconv.Atoi(entry.Name())
			if e != nil {
				continue
			}
			path := filepath.Join("/proc", entry.Name(), "environ")
			body, e := os.ReadFile(path)
			if e != nil || !containsEnvironment(body, marker) {
				continue
			}
			fd, e := unix.PidfdOpen(pid, 0)
			if e != nil {
				continue
			}
			again, e := os.ReadFile(path)
			if e == nil && containsEnvironment(again, marker) {
				_ = unix.PidfdSendSignal(fd, unix.SIGKILL, nil, 0)
			}
			_ = unix.Close(fd)
		}
	})
}

func containsEnvironment(body []byte, entry string) bool {
	for _, item := range strings.Split(string(body), "\x00") {
		if item == entry {
			return true
		}
	}
	return false
}

const lostOwnerHook = `case "$(tr '\0' ' ' </proc/$PPID/cmdline)" in *__xwing-process-owner*) kill -KILL "$PPID";; *) exit 77;; esac
exit 0
`

func TestIncompleteReinstallRetainsPreviousArtifact(t *testing.T) {
	s, session, source := fixture(t)
	cleanupInstallerFixtures(t, source)
	previous, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.Install(context.Background(), session, source, "bitwing", hook(lostOwnerHook), io.Discard)
	var incomplete *processowner.IncompleteError
	if !errors.As(err, &incomplete) {
		t.Fatalf("lost owner was not reported: %v", err)
	}
	current, err := s.Load(session, "bitwing", false)
	if err != nil {
		t.Fatal(err)
	}
	if current.Binary != previous.Binary || current.ArtifactDigest != previous.ArtifactDigest || current.PendingInstall == nil || current.Status != "cleanup_unverified" {
		t.Fatalf("prior artifact or pending ownership lost: %+v", current)
	}
	if _, err = os.Stat(previous.Binary); err != nil {
		t.Fatal("previous artifact removed")
	}
	if _, err = os.Stat(current.PendingInstall.Stage); err != nil {
		t.Fatal("unverified stage removed")
	}
}

func TestInstallerDoesNotLaunchWhenOwnershipRegistrationFails(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("directory write denial requires an unprivileged process")
	}
	s, session, source := fixture(t)
	cleanupInstallerFixtures(t, source)
	previous, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	dir, _ := s.toolDir(session, "bitwing")
	if err = os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	marker := filepath.Join(t.TempDir(), "payload-ran")
	_, err = s.Install(context.Background(), session, source, "bitwing", hook("touch "+quote(marker)), io.Discard)
	var notStarted *processowner.NotStartedError
	if !errors.As(err, &notStarted) {
		t.Fatalf("registration failure did not prove no dispatch: %v", err)
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("payload ran without durable ownership registration")
	}
	if _, err = os.Stat(previous.Binary); err != nil {
		t.Fatal("prior artifact removed")
	}
	if pending, err := s.Pending(session, "bitwing"); err != nil || pending != nil {
		t.Fatalf("never-dispatched attempt left a false pending owner: %+v %v", pending, err)
	}
}
