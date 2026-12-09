package env

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLiveLockOwnerSurvivesTheStaleThreshold(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	const name = "live-owner"
	release, err := acquireLockWithTiming(name, time.Second, time.Millisecond, 5*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(Home(), "locks", name)
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}

	if second, secondErr := acquireLockWithTiming(name, 60*time.Millisecond, time.Millisecond, 5*time.Millisecond); secondErr == nil {
		second()
		t.Fatal("a second holder entered while the stale-looking owner process was still live")
	} else if !strings.Contains(secondErr.Error(), "timed out") {
		t.Fatalf("second acquire error = %v", secondErr)
	}
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("waiting process deleted the live owner's lock: %v", err)
	}

	release()
	second, err := acquireLockWithTiming(name, time.Second, time.Millisecond, 5*time.Millisecond)
	if err != nil {
		t.Fatalf("released lock could not be acquired: %v", err)
	}
	second()
}

func TestOldReleaseCannotDeleteReplacementOwner(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	const name = "replacement-owner"
	release, err := acquireLock(name)
	if err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(Home(), "locks", name)
	replacement := lockOwner{PID: os.Getpid(), Token: "replacement"}
	data, err := json.Marshal(replacement)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lock, "owner.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}

	release()
	if _, err := os.Stat(lock); err != nil {
		t.Fatalf("old release deleted the replacement owner's lock: %v", err)
	}
	releaseOwnedLock(lock, replacement)
}

func TestStaleDeadOwnerIsRecovered(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	const name = "dead-owner"
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadPID := cmd.Process.Pid
	if err := cmd.Wait(); err != nil {
		t.Fatalf("wait for lock owner helper: %v", err)
	}
	if got := platformProcessLiveness(deadPID); got != processDead {
		t.Fatalf("exited helper process liveness = %v, want dead", got)
	}
	lock := filepath.Join(Home(), "locks", name)
	if err := os.MkdirAll(lock, 0o755); err != nil {
		t.Fatal(err)
	}
	dead := lockOwner{PID: deadPID, Token: "dead"}
	data, err := json.Marshal(dead)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lock, "owner.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}

	release, err := acquireLockWithTiming(name, time.Second, time.Millisecond, 5*time.Millisecond)
	if err != nil {
		t.Fatalf("stale dead owner was not recovered: %v", err)
	}
	release()
}

func TestStaleOwnerlessLockFromLiveOlderReleaseFailsClosed(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	const name = "legacy-ownerless"
	lock := filepath.Join(Home(), "locks", name)
	ready := filepath.Join(t.TempDir(), "ready")
	stop := filepath.Join(t.TempDir(), "stop")
	cmd := exec.Command(os.Args[0], "-test.run=^TestOlderReleaseLockHelper$")
	cmd.Env = append(os.Environ(),
		"XWING_OLDER_LOCK_HELPER=1",
		"XWING_OLDER_LOCK_PATH="+lock,
		"XWING_OLDER_LOCK_READY="+ready,
		"XWING_OLDER_LOCK_STOP="+stop,
	)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	deadline := time.Now().Add(time.Second)
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("older release helper did not acquire its ownerless lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(lock, old, old); err != nil {
		t.Fatal(err)
	}

	release, err := acquireLockWithTiming(name, time.Second, time.Millisecond, 5*time.Millisecond)
	if err == nil {
		release()
		t.Fatal("a stale ownerless lock was reclaimed without proving its legacy owner exited")
	}
	if !strings.Contains(err.Error(), "older xwing process may still hold it") {
		t.Fatalf("ownerless lock error = %q", err)
	}
	if _, statErr := os.Stat(lock); statErr != nil {
		t.Fatalf("ownerless lock was removed: %v", statErr)
	}
	if err := os.WriteFile(stop, []byte("stop"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("older release helper exit: %v", err)
	}
}

func TestOlderReleaseLockHelper(t *testing.T) {
	if os.Getenv("XWING_OLDER_LOCK_HELPER") != "1" {
		return
	}
	if err := os.MkdirAll(os.Getenv("XWING_OLDER_LOCK_PATH"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(os.Getenv("XWING_OLDER_LOCK_READY"), []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(os.Getenv("XWING_OLDER_LOCK_STOP")); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestUnknownProcessLivenessFailsClosed(t *testing.T) {
	if !processMayBeAlive(processUnknown) {
		t.Fatal("an inconclusive platform probe must keep the lock owner live")
	}
}

func TestWindowsExitCodeLiveness(t *testing.T) {
	if got := windowsExitCodeLiveness(259, nil); got != processLive {
		t.Fatalf("STILL_ACTIVE liveness = %v, want live", got)
	}
	if got := windowsExitCodeLiveness(0, nil); got != processDead {
		t.Fatalf("completed process liveness = %v, want dead", got)
	}
	if got := windowsExitCodeLiveness(0, os.ErrPermission); got != processUnknown {
		t.Fatalf("failed Windows exit-code query liveness = %v, want unknown", got)
	}
}
