package toolstore

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeRev puts a runnable stand-in for a tool revision in the store without
// compiling anything; these tests are about bookkeeping, not Go builds.
func fakeRev(t *testing.T, tool, rev, marker string) {
	t.Helper()
	dir := RevDir(tool, rev)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "#!/bin/sh\necho " + marker + "\n"
	if err := os.WriteFile(filepath.Join(dir, tool), []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestResolveRefusesAMissingRevisionInsteadOfNamingAnother(t *testing.T) {
	useStore(t)
	fakeRev(t, "pinme", "aaaa", "current")
	if err := Promote("pinme", "aaaa"); err != nil {
		t.Fatal(err)
	}

	_, err := Resolve("pinme", "bbbb")
	if err == nil {
		t.Fatal("expected a refusal: a missing revision must never resolve to another one")
	}
	if !errors.Is(err, ErrRevisionMissing) {
		t.Errorf("error should be ErrRevisionMissing, got: %v", err)
	}
	if strings.Contains(err.Error(), "aaaa") {
		t.Errorf("error must not point at the current revision as a substitute: %v", err)
	}
}

// The shim is what an environment actually execs, so the refusal has to hold there
// and not only in the Go API. Exit 78 (EX_CONFIG) marks a broken pin apart.
func TestTheShimRefusesWhenThePinnedRevisionIsMissing(t *testing.T) {
	useStore(t)
	fakeRev(t, "pinme", "aaaa", "pinned")
	if err := Promote("pinme", "aaaa"); err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	state := filepath.Join(t.TempDir(), "state")
	m, err := Pin(worktree, state)
	if err != nil {
		t.Fatal(err)
	}
	shim := filepath.Join(m.Bin, "pinme")
	if got := output(t, shim); got != "pinned" {
		t.Fatalf("shim ran %q before the revision was removed, want %q", got, "pinned")
	}

	// safety: a newer revision exists and is current: the tempting thing to fall back to.
	fakeRev(t, "pinme", "cccc", "current")
	if err := Promote("pinme", "cccc"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(RevDir("pinme", "aaaa")); err != nil {
		t.Fatal(err)
	}

	out, err := exec.Command(shim).CombinedOutput()
	if err == nil {
		t.Fatalf("shim succeeded with its revision gone, printing %q", out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 78 {
		t.Errorf("shim exit code = %v, want 78", err)
	}
	text := string(out)
	if strings.Contains(text, "current") {
		t.Errorf("shim fell back to the current revision: %q", text)
	}
	for _, want := range []string{"missing from the tool store", "refusing", "xwing tool install"} {
		if !strings.Contains(text, want) {
			t.Errorf("shim message missing %q, got: %q", want, text)
		}
	}
}

func TestVerifyNamesEveryToolWhosePinnedRevisionIsGone(t *testing.T) {
	useStore(t)
	for _, tool := range []string{"alpha", "beta"} {
		fakeRev(t, tool, "aaaa", tool)
		if err := Promote(tool, "aaaa"); err != nil {
			t.Fatal(err)
		}
	}
	worktree := t.TempDir()
	m, err := Pin(worktree, filepath.Join(t.TempDir(), "state"))
	if err != nil {
		t.Fatal(err)
	}
	if missing := Verify(m); len(missing) != 0 {
		t.Fatalf("intact pin reported missing %v", missing)
	}

	if err := os.RemoveAll(RevDir("beta", "aaaa")); err != nil {
		t.Fatal(err)
	}
	missing := Verify(m)
	if len(missing) != 1 || !strings.HasPrefix(missing[0], "beta@") {
		t.Errorf("Verify = %v, want just beta", missing)
	}
}

func TestPinRegistersTheWorktreeAgainstEveryRevisionItHolds(t *testing.T) {
	useStore(t)
	fakeRev(t, "pinme", "aaaa", "pinned")
	if err := Promote("pinme", "aaaa"); err != nil {
		t.Fatal(err)
	}
	worktree := t.TempDir()
	if _, err := Pin(worktree, filepath.Join(t.TempDir(), "state")); err != nil {
		t.Fatal(err)
	}

	refs, err := Refs("pinme", "aaaa")
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0] != worktree {
		t.Fatalf("refs = %v, want [%s]", refs, worktree)
	}

	// safety: re-pinning the same worktree must not accumulate references, or the collector
	// would see a revision as held long after the worktree is gone.
	if _, err := Pin(worktree, filepath.Join(t.TempDir(), "state2")); err != nil {
		t.Fatal(err)
	}
	refs, err = Refs("pinme", "aaaa")
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 {
		t.Errorf("re-pinning added a reference: %v", refs)
	}
}

func TestUnpinDropsOnlyTheNamedWorktreesReferences(t *testing.T) {
	useStore(t)
	fakeRev(t, "pinme", "aaaa", "pinned")
	if err := Promote("pinme", "aaaa"); err != nil {
		t.Fatal(err)
	}
	keep, drop := t.TempDir(), t.TempDir()
	for _, wt := range []string{keep, drop} {
		if _, err := Pin(wt, filepath.Join(t.TempDir(), "state")); err != nil {
			t.Fatal(err)
		}
	}
	n, err := Unpin(drop)
	if err != nil || n != 1 {
		t.Fatalf("Unpin = %d, %v; want 1, nil", n, err)
	}
	refs, err := Refs("pinme", "aaaa")
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 1 || refs[0] != keep {
		t.Errorf("refs = %v, want [%s]", refs, keep)
	}
}

// A manifest is data, so an environment materialized from someone else's goes
// through the same resolution and fails the same way.
func TestApplyRefusesAManifestNamingARevisionTheStoreLacks(t *testing.T) {
	useStore(t)
	state := filepath.Join(t.TempDir(), "state")
	m := Manifest{
		Version:  1,
		Worktree: t.TempDir(),
		Bin:      filepath.Join(state, BinDirName),
		Tools:    map[string]string{"pinme": "aaaa"},
	}
	err := Apply(m)
	if err == nil {
		t.Fatal("expected a refusal: the store cannot satisfy the manifest")
	}
	if !errors.Is(err, ErrRevisionMissing) {
		t.Errorf("error should be ErrRevisionMissing, got: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(m.Bin, "pinme")); statErr == nil {
		t.Error("a refused Apply must not leave a shim behind")
	}
}
