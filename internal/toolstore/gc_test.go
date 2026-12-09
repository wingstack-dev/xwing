package toolstore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGCNeverCollectsTheCurrentRevisionOrAPinnedOne(t *testing.T) {
	useStore(t)
	fakeRev(t, "pinme", "old", "old")
	fakeRev(t, "pinme", "new", "new")
	if err := Promote("pinme", "old"); err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	if _, err := Pin(worktree, filepath.Join(t.TempDir(), "state")); err != nil {
		t.Fatal(err)
	}
	if err := Promote("pinme", "new"); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	for i := 0; i < 3; i++ {
		res, err := GC(0, now.Add(time.Duration(i)*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Deleted) != 0 {
			t.Fatalf("sweep %d deleted %v; current and pinned revisions are never collectable", i, res.Deleted)
		}
	}
	for _, rev := range []string{"old", "new"} {
		if _, err := Resolve("pinme", rev); err != nil {
			t.Errorf("%s was removed: %v", rev, err)
		}
	}
}

// Collection takes two passes with a grace period between them, because the
// dangerous window is between deciding a revision is unused and deleting it.
func TestGCDeletesAnUnreferencedRevisionOnlyOnASecondSweepPastTheGrace(t *testing.T) {
	useStore(t)
	fakeRev(t, "pinme", "old", "old")
	fakeRev(t, "pinme", "new", "new")
	if err := Promote("pinme", "new"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()

	first, err := GC(time.Hour, start)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Deleted) != 0 {
		t.Fatalf("first sweep deleted %v; it may only mark", first.Deleted)
	}
	if len(first.Marked) != 1 || !strings.HasPrefix(first.Marked[0], "pinme@old") {
		t.Fatalf("first sweep marked %v, want pinme@old", first.Marked)
	}

	tooSoon, err := GC(time.Hour, start.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(tooSoon.Deleted) != 0 {
		t.Fatalf("deleted before the grace elapsed: %v", tooSoon.Deleted)
	}

	after, err := GC(time.Hour, start.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Deleted) != 1 || !strings.HasPrefix(after.Deleted[0], "pinme@old") {
		t.Fatalf("third sweep deleted %v, want pinme@old", after.Deleted)
	}
	if after.Freed <= 0 {
		t.Errorf("Freed = %d, want the reclaimed bytes", after.Freed)
	}
	if _, err := Resolve("pinme", "old"); err == nil {
		t.Error("pinme@old should be gone")
	}
	if _, err := Resolve("pinme", "new"); err != nil {
		t.Errorf("the current revision was collected: %v", err)
	}
}

// The race the two-phase design closes: an environment created between the marking
// sweep and the deleting sweep must save the revision it pinned.
func TestGCSparesARevisionPinnedBetweenTheMarkAndTheSweep(t *testing.T) {
	useStore(t)
	fakeRev(t, "pinme", "old", "old")
	fakeRev(t, "pinme", "new", "new")
	if err := Promote("pinme", "new"); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := GC(time.Hour, start); err != nil {
		t.Fatal(err)
	}

	// safety: between the sweeps, an environment takes a pin on the marked revision.
	worktree := t.TempDir()
	m := Manifest{
		Version:  1,
		Worktree: worktree,
		Bin:      filepath.Join(t.TempDir(), "state", BinDirName),
		Tools:    map[string]string{"pinme": "old"},
	}
	if err := Apply(m); err != nil {
		t.Fatal(err)
	}

	res, err := GC(time.Hour, start.Add(2*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Deleted) != 0 {
		t.Fatalf("deleted %v; a revision pinned since the mark must survive", res.Deleted)
	}
	if _, err := Resolve("pinme", "old"); err != nil {
		t.Errorf("the newly pinned revision was collected: %v", err)
	}
}

// A store whose references only accumulate leaks disk forever.
func TestGCDropsReferencesWhoseWorktreeIsGoneAndThenReclaims(t *testing.T) {
	useStore(t)
	fakeRev(t, "pinme", "old", "old")
	fakeRev(t, "pinme", "new", "new")
	if err := Promote("pinme", "old"); err != nil {
		t.Fatal(err)
	}
	worktree := filepath.Join(t.TempDir(), "gone")
	if err := os.MkdirAll(worktree, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Pin(worktree, filepath.Join(t.TempDir(), "state")); err != nil {
		t.Fatal(err)
	}
	if err := Promote("pinme", "new"); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	held, err := GC(time.Hour, start)
	if err != nil {
		t.Fatal(err)
	}
	if len(held.Marked) != 0 {
		t.Fatalf("marked %v while the worktree still exists", held.Marked)
	}

	if err := os.RemoveAll(worktree); err != nil {
		t.Fatal(err)
	}
	swept, err := GC(time.Hour, start.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(swept.StaleRefs) != 1 || !strings.Contains(swept.StaleRefs[0], worktree) {
		t.Fatalf("StaleRefs = %v, want the removed worktree", swept.StaleRefs)
	}
	if len(swept.Marked) != 1 {
		t.Fatalf("Marked = %v, want the now-unreferenced revision", swept.Marked)
	}

	final, err := GC(time.Hour, start.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Deleted) != 1 || !strings.HasPrefix(final.Deleted[0], "pinme@old") {
		t.Fatalf("Deleted = %v, want pinme@old", final.Deleted)
	}
}
