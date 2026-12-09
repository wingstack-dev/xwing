package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// signalLockWaits reports each lock an acquisition had to wait for.
func signalLockWaits(t *testing.T) <-chan string {
	t.Helper()
	waits := make(chan string, 8)
	lockWaitForTest = func(name string) {
		select {
		case waits <- name:
		default:
		}
	}
	t.Cleanup(func() { lockWaitForTest = nil })
	return waits
}

func TestHoldBlocksRemovalOfUnrecordedWorktreeInsideEnvironment(t *testing.T) {
	s := remoteArchiveFixture(t, "stray")
	source := s.Repositories[0].Source
	stray := filepath.Join(SessionPath(s.ID), "stray")
	mustGit(t, source, "worktree", "add", "-b", "stray-branch", stray, "main")
	outside := filepath.Join(t.TempDir(), "outside")
	mustGit(t, source, "worktree", "add", "-b", "outside-branch", outside, "main")
	if _, _, err := RegisterHold("id:"+s.ID, "weavewing", "thread:1", "Stray work", ""); err != nil {
		t.Fatal(err)
	}

	if _, err := Remove(stray, true, false); err == nil || !strings.Contains(err.Error(), "held by weavewing") {
		t.Fatalf("forced removal of a held environment's stray worktree = %v", err)
	}
	if _, err := os.Stat(stray); err != nil {
		t.Fatalf("stray worktree removed: %v", err)
	}
	if _, err := Remove(outside, true, false); err != nil {
		t.Fatalf("a hold blocked a worktree outside every environment: %v", err)
	}
}

// TestRemoveChecksHoldsUnderTheEnvironmentLock registers a hold while removal
// waits for the environment lock, which is where registration also writes.
func TestRemoveChecksHoldsUnderTheEnvironmentLock(t *testing.T) {
	s := remoteArchiveFixture(t, "racing")
	path := s.Repositories[0].Path
	waits := signalLockWaits(t)
	release, err := acquireSessionLock(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := Remove(path, true, false)
		done <- err
	}()
	select {
	case <-waits:
	case err := <-done:
		release()
		t.Fatalf("removal finished without the environment lock: %v", err)
	}
	_, statErr := os.Stat(path)
	writeErr := writeHolds(s.ID, []Hold{{SessionID: s.ID, Owner: "weavewing", Key: "thread:1", Label: "Racing"}})
	release()
	err = <-done
	if statErr != nil {
		t.Fatalf("worktree removed before the environment lock was held: %v", statErr)
	}
	if writeErr != nil {
		t.Fatal(writeErr)
	}
	if err == nil || !strings.Contains(err.Error(), "held by weavewing") {
		t.Fatalf("removal ignored a hold registered while it waited: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("held worktree removed: %v", err)
	}
}

// TestHoldRegistrationWaitsForRetirement covers both outcomes: a hold placed
// first refuses retirement, and one requested during retirement sees its result.
func TestHoldRegistrationWaitsForRetirement(t *testing.T) {
	s := remoteArchiveFixture(t, "retiring")
	waits := signalLockWaits(t)
	register := func(key string) <-chan error {
		result := make(chan error, 1)
		go func() {
			_, _, err := RegisterHold("id:"+s.ID, "weavewing", key, "Late thread", "")
			result <- err
		}()
		select {
		case <-waits:
		case err := <-result:
			t.Fatalf("registration finished during retirement: %v", err)
		}
		return result
	}

	r, err := BeginRetirement(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	registered := register("thread:1")
	archived, err := r.Archive()
	r.Release()
	if err != nil || archived.Status != "archived" {
		t.Fatalf("archive = %+v %v", archived, err)
	}
	if err := <-registered; err != nil {
		t.Fatalf("registration after archive: %v", err)
	}
	if _, err := BeginRetirement(s.ID); err == nil || !strings.Contains(err.Error(), "Late thread") {
		t.Fatalf("retirement ignored an existing hold: %v", err)
	}
	if _, _, err := ReleaseHold("id:"+s.ID, "weavewing", "thread:1"); err != nil {
		t.Fatal(err)
	}

	mustGit(t, archived.Repositories[0].Source, "push", "origin", archived.Repositories[0].Branch+":refs/heads/"+archived.Repositories[0].Branch)
	r, err = BeginRetirement(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	registered = register("thread:2")
	report, err := r.Delete(s.ID, false)
	r.Release()
	if err != nil || !report.Deleted {
		t.Fatalf("delete = %+v %v", report, err)
	}
	if err := <-registered; err == nil {
		t.Fatal("registration succeeded on a deleted environment")
	}
	if _, err := os.Stat(filepath.Join(HoldsRoot(), s.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("deleted environment gained a hold file: %v", err)
	}
}
