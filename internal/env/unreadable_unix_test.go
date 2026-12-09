//go:build unix

package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestStoragePassesReportEntriesTheyCannotReadAndKeepGoing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks require an unprivileged user")
	}
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("readable", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(SessionsRoot(), "853b4e74b575e64a")
	if err := os.MkdirAll(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	if archived, err := ListArchived(); err != nil || len(archived) != 0 {
		t.Fatalf("an environment directory without a manifest is not an archive: %v %v", archived, err)
	}
	malformed := filepath.Join(SessionsRoot(), "deadbeefdeadbeef")
	writeTree(t, filepath.Join(malformed, ".xwing"), "{{{ not yaml")

	old := time.Now().Add(-48 * time.Hour)
	blocked := filepath.Join(Home(), "candidates", "gone-blocked")
	locked := filepath.Join(blocked, "locked")
	writeTree(t, filepath.Join(locked, "tool"), "unseen")
	readable := filepath.Join(Home(), "candidates", "gone-readable")
	writeTree(t, filepath.Join(readable, "private"), "measured by lstat")
	if err := os.Chmod(filepath.Join(readable, "private"), 0); err != nil {
		t.Fatal(err)
	}
	ageTree(t, blocked, old)
	ageTree(t, readable, old)
	broken := filepath.Join(readable, "broken")
	if err := os.Symlink(filepath.Join(readable, "missing"), broken); err != nil {
		t.Fatal(err)
	}
	stamp := []unix.Timeval{unix.NsecToTimeval(old.UnixNano()), unix.NsecToTimeval(old.UnixNano())}
	if err := unix.Lutimes(broken, stamp); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(readable, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })

	requireUnreadable := func(t *testing.T, got []Unreadable, path, reason string) Unreadable {
		t.Helper()
		for _, entry := range got {
			if entry.Path == path {
				if !strings.Contains(entry.Reason, reason) {
					t.Fatalf("%s reason = %q, want %q", path, entry.Reason, reason)
				}
				return entry
			}
		}
		t.Fatalf("%s not reported as unreadable in %+v", path, got)
		return Unreadable{}
	}

	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil {
		t.Fatalf("reclaim stopped at an unreadable entry: %v", err)
	}
	requireUnreadable(t, report.Unreadable, malformed, "manifest:")
	if len(report.Items) != 0 {
		t.Fatalf("reclaimable = %+v, want none while unreadable manifests hide environment IDs", report.Items)
	}

	lifecycle, err := DueLifecycles(LifecycleOptions{Now: time.Now()})
	if err != nil {
		t.Fatalf("gc stopped at an unreadable environment: %v", err)
	}
	requireUnreadable(t, lifecycle.Unreadable, malformed, "manifest:")

	if _, err := InspectDeleteSession("id:" + session.ID); err == nil {
		t.Fatal("delete lookup succeeded while an unreadable manifest could hold the same ID")
	}

	idle, idleUnreadable, err := IdleEnvironments(time.Now(), 0)
	if err != nil || len(idle) != 1 {
		t.Fatalf("idle environments = %v, %v", idle, err)
	}
	requireUnreadable(t, idleUnreadable, malformed, "manifest:")

	if err := os.RemoveAll(empty); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(malformed); err != nil {
		t.Fatal(err)
	}
	report, err = ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil {
		t.Fatalf("reclaim stopped at an unreadable candidate: %v", err)
	}
	entry := requireUnreadable(t, report.Unreadable, locked, "permission denied; you own it")
	if entry.Fix != "chmod -R u+rwX '"+locked+"'" {
		t.Fatalf("fix = %q", entry.Fix)
	}
	var paths []string
	for _, item := range report.Items {
		paths = append(paths, item.Path)
	}
	if strings.Join(paths, "\n") != readable {
		t.Fatalf("reclaimable = %v, want only the fully readable candidate %s", paths, readable)
	}
	if found, err := InspectDeleteSession("id:" + session.ID); err != nil || found.ID != session.ID {
		t.Fatalf("delete lookup after clearing unreadable envs: %v %v", found, err)
	}

	trim, err := TrimStorage(time.Now(), 1<<60, 1<<60, time.Hour, true)
	if err != nil {
		t.Fatalf("storage total stopped at an unreadable entry: %v", err)
	}
	requireUnreadable(t, trim.Unreadable, locked, "permission denied")
	if trim.Measured || trim.Before == 0 || trim.Removed != 0 {
		t.Fatalf("a partial total must be a nonzero lower bound marked unmeasured and act on nothing: %+v", trim)
	}

	trim, err = TrimStorage(time.Now(), 0, 0, time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	if trim.Measured || trim.Removed != 1 {
		t.Fatalf("a lower bound over the limit still reclaims the readable candidate only: %+v", trim)
	}
	if _, err := os.Lstat(locked); err != nil {
		t.Fatal(err)
	}
}

func TestStoragePassesKeepWhatAnUnreadableManifestMayOwn(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks require an unprivileged user")
	}
	t.Setenv("XWING_HOME", t.TempDir())
	named, _, err := CreateSession("named", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(Home(), "worktrees"), 0o755); err != nil {
		t.Fatal(err)
	}
	malformed := filepath.Join(SessionsRoot(), "999")
	writeTree(t, filepath.Join(malformed, ".xwing"), "{{{ not yaml")
	old := time.Now().Add(-48 * time.Hour)
	orphan := filepath.Join(Home(), "candidates", "gone")
	writeTree(t, filepath.Join(orphan, "tool"), "binary")
	ageTree(t, orphan, old)

	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil {
		t.Fatalf("a malformed manifest stopped the pass: %v", err)
	}
	if len(report.Items) != 0 {
		t.Fatalf("reclaimable = %+v; while an env manifest hides its ID no candidate is provably orphaned", report.Items)
	}
	var reported []string
	for _, entry := range report.Unreadable {
		reported = append(reported, entry.Path)
	}
	if !strings.Contains(strings.Join(reported, "\n"), malformed) {
		t.Fatalf("%s missing from unreadable %v", malformed, reported)
	}

	if _, err := InspectDeleteSession("named"); err == nil {
		t.Fatal("a name lookup succeeded while another manifest could make it ambiguous")
	}
	if _, err := InspectDeleteSession("id:" + named.ID); err == nil {
		t.Fatal("an exact id lookup succeeded while an unreadable manifest could hold the same ID")
	}
	if err := os.RemoveAll(malformed); err != nil {
		t.Fatal(err)
	}
	if found, err := InspectDeleteSession("id:" + named.ID); err != nil || found.ID != named.ID {
		t.Fatalf("an exact id lookup failed after clearing unreadable manifest: %v %v", found, err)
	}
	report, err = ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil || len(report.Items) != 1 || report.Items[0].Path != orphan {
		t.Fatalf("reclaimable = %+v, %v; want only %s", report.Items, err, orphan)
	}

	item := report.Items[0]
	late := filepath.Join(orphan, "late")
	if err := os.Mkdir(late, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(late, 0o700) })
	if err := Reclaim(item); err == nil || !strings.Contains(err.Error(), "cannot read "+late) {
		t.Fatalf("removal went ahead on a tree that became unreadable: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(orphan, "tool")); err != nil {
		t.Fatal(err)
	}
}

func TestGCBlocksDeletingAnArchiveItCannotReadInFull(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission checks require an unprivileged user")
	}
	t.Setenv("XWING_HOME", t.TempDir())
	s, _, err := CreateSession("archived", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	archiveRoot := SessionStoragePath(archived)
	locked := filepath.Join(archiveRoot, ".exchange", "container-data")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(AutoDeleteAfter + time.Hour)
	report, err := DueLifecycles(LifecycleOptions{Now: later})
	if err != nil || len(report.Candidates) != 1 || !report.Candidates[0].Eligible() {
		t.Fatalf("a readable due archive should be eligible: %+v %v", report, err)
	}
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	report, err = DueLifecycles(LifecycleOptions{Now: later})
	if err != nil || len(report.Candidates) != 1 || report.Candidates[0].Eligible() ||
		len(report.Candidates[0].Unreadable) != 1 || report.Candidates[0].Unreadable[0].Path != locked {
		t.Fatalf("gc must block deleting an archive with an unreadable part: %+v %v", report, err)
	}
	retirement, err := BeginRetirement(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, err = retirement.AutoDelete(later, nil)
	retirement.Release()
	if err == nil {
		t.Fatal("the locked deletion recheck let an unreadable archive through")
	}
	if _, err := os.Lstat(filepath.Join(archiveRoot, ".xwing")); err != nil {
		t.Fatalf("archive removed: %v", err)
	}
}

func TestStoragePassesTreatALostManifestAsAnUnknownOwner(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	lost, _, err := CreateSession("lost", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	kept, _, err := CreateSession("kept", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	candidate := filepath.Join(Home(), "candidates", lost.ID)
	writeTree(t, filepath.Join(candidate, "config"), "private state")
	ageTree(t, candidate, time.Now().Add(-48*time.Hour))
	if err := os.Remove(filepath.Join(SessionPath(lost.ID), ".xwing")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(sessionIDsRoot(), lost.ID)); err != nil {
		t.Fatalf("fixture needs the identity link: %v", err)
	}
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil || len(report.Items) != 0 {
		t.Fatalf("a candidate whose environment lost its manifest was reclaimable: %+v %v", report.Items, err)
	}
	dangling := "0ddba11c0ddba11c"
	if err := os.Symlink(filepath.Join(SessionsRoot(), "4040"), filepath.Join(sessionIDsRoot(), dangling)); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(Home(), "candidates", dangling)
	writeTree(t, filepath.Join(gone, "tool"), "binary")
	ageTree(t, gone, time.Now().Add(-48*time.Hour))
	report, err = ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil || len(report.Items) != 1 || report.Items[0].Path != gone {
		t.Fatalf("a candidate whose index link names no root must be the only orphan: %+v %v", report.Items, err)
	}
	if err := os.MkdirAll(filepath.Join(SessionsRoot(), dangling), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Reclaim(report.Items[0]); err == nil || !strings.Contains(err.Error(), "belongs to environment") {
		t.Fatalf("an orphan whose environment reappeared after the scan was removed: %v", err)
	}
	if err := os.Remove(filepath.Join(SessionsRoot(), dangling)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	legacy := "feedfacefeedface"
	if err := os.MkdirAll(filepath.Join(Home(), "sessions", legacy), 0o700); err != nil {
		t.Fatal(err)
	}
	legacyCandidate := filepath.Join(Home(), "candidates", legacy)
	writeTree(t, filepath.Join(legacyCandidate, "config"), "private state")
	ageTree(t, legacyCandidate, time.Now().Add(-48*time.Hour))
	if report, err = ReclaimableItems(ReclaimOptions{Now: time.Now()}); err != nil || len(report.Items) != 0 {
		t.Fatalf("a legacy environment's candidate was reclaimable after its manifest was lost: %+v %v", report.Items, err)
	}
	if os.Geteuid() != 0 {
		if err := os.Chmod(sessionIDsRoot(), 0); err != nil {
			t.Fatal(err)
		}
		report, err = ReclaimableItems(ReclaimOptions{Now: time.Now()})
		_ = os.Chmod(sessionIDsRoot(), 0o755)
		if err != nil || len(report.Items) != 0 || len(report.Unreadable) == 0 || report.Unreadable[0].Path != sessionIDsRoot() {
			t.Fatalf("an unreadable identity index must suspend orphan cleanup and be reported: %+v %v", report, err)
		}
	}

	_ = kept
	idless := filepath.Join(SessionsRoot(), "998")
	writeTree(t, filepath.Join(idless, ".xwing"), "version: 2\nstatus: ready\n")
	_, _, unreadable, err := ScanEnvironments()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range unreadable {
		if entry.Path == idless && strings.Contains(entry.Reason, "no environment id") {
			return
		}
	}
	t.Fatalf("a manifest without an id was accepted: %+v", unreadable)
}
