package env

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestMigrateStorageDryRunApplyAndIdempotency(t *testing.T) {
	fakeHome := t.TempDir()
	xwingHome := filepath.Join(fakeHome, ".xwing")
	t.Setenv("HOME", fakeHome)
	t.Setenv("XWING_HOME", xwingHome)
	source, _ := setupRemoteRepo(t)

	active := archiveFixture(t, source, "active-env")
	activeRoot := SessionPath(active.ID)

	if err := os.Remove(filepath.Join(activeRoot, EnvEvidenceLinkName)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(SessionEvidencePath(active.ID)); err != nil {
		t.Fatal(err)
	}
	flatEvidence := filepath.Join(EvidenceRoot(), active.ID)
	writeTree(t, filepath.Join(flatEvidence, "report.md"), "flat-evidence\n")
	if err := os.Symlink(flatEvidence, filepath.Join(activeRoot, EnvEvidenceLinkName)); err != nil {
		t.Fatal(err)
	}

	legacyScratchTarget := filepath.Join(ScratchRoot(), "envs", active.ID)
	writeTree(t, filepath.Join(legacyScratchTarget, "probe.txt"), "legacy-scratch\n")
	activeScratch := filepath.Join(activeRoot, EnvScratchDirName)
	if err := os.RemoveAll(activeScratch); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(legacyScratchTarget, activeScratch); err != nil {
		t.Fatal(err)
	}

	snapSession := archiveFixture(t, source, "legacy-snap")
	writeFile(t, filepath.Join(snapSession.Repositories[0].Path, "dirty.txt"), "snap-dirty\n")
	snapArchived, err := ArchiveSession(snapSession.ID)
	if err != nil {
		t.Fatal(err)
	}
	legacySnapDir := filepath.Join(legacyArchivesDir(), snapArchived.ID)
	if err := os.MkdirAll(legacyArchivesDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	snapOldRoot := SessionStoragePath(snapArchived)
	if err := os.Rename(snapOldRoot, legacySnapDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(sessionIDsRoot(), snapArchived.ID)); err != nil {
		t.Fatal(err)
	}
	snapArchived.Number = 5
	snapArchived.Path = legacySnapDir
	snapArchived.Repositories[0].Path = filepath.Join(legacySnapDir, filepath.Base(snapArchived.Repositories[0].Path))
	if snapArchived.Repositories[0].State != "" {
		snapArchived.Repositories[0].State = filepath.Join(legacySnapDir, ".state", filepath.Base(snapArchived.Repositories[0].State))
	}
	if err := writeSessionManifest(snapArchived, legacySnapDir); err != nil {
		t.Fatal(err)
	}

	fullSession := archiveFixture(t, source, "legacy-full")
	writeFile(t, filepath.Join(fullSession.Repositories[0].Path, "kept.txt"), "full-tree\n")
	fullArchived := archiveFullTreeForTest(t, fullSession.ID)
	legacyFullDir := filepath.Join(legacyArchivesDir(), fullArchived.ID)
	fullOldRoot := SessionStoragePath(fullArchived)
	if err := os.Rename(fullOldRoot, legacyFullDir); err != nil {
		t.Fatal(err)
	}
	fullArchived.Number = active.Number
	fullArchived.Path = legacyFullDir
	fullArchived.Repositories[0].Path = filepath.Join(legacyFullDir, filepath.Base(fullArchived.Repositories[0].Path))
	if fullArchived.Repositories[0].State != "" {
		fullArchived.Repositories[0].State = filepath.Join(legacyFullDir, ".state", filepath.Base(fullArchived.Repositories[0].State))
	}
	if _, err := git(source, "worktree", "repair", fullArchived.Repositories[0].Path); err != nil {
		t.Fatal(err)
	}
	if err := writeSessionManifest(fullArchived, legacyFullDir); err != nil {
		t.Fatal(err)
	}

	legacyProjectFile := filepath.Join(fakeHome, "evidence", "demo-proj", "run.log")
	writeTree(t, legacyProjectFile, "project-evidence\n")

	dryReport, err := MigrateStorage(true)
	if err != nil {
		t.Fatalf("MigrateStorage(dryRun=true): %v", err)
	}
	if !dryReport.DryRun || dryReport.Migrated != 0 || len(dryReport.Actions) < 5 {
		t.Fatalf("dry-run report = %+v", dryReport)
	}
	for _, mustStillExist := range []string{legacySnapDir, legacyFullDir, flatEvidence, legacyProjectFile, legacyScratchTarget} {
		if _, err := os.Lstat(mustStillExist); err != nil {
			t.Fatalf("dry-run mutated %s: %v", mustStillExist, err)
		}
	}

	report, err := MigrateStorage(false)
	if err != nil {
		t.Fatalf("MigrateStorage(dryRun=false): %v", err)
	}
	if report.DryRun || report.Migrated != len(report.Actions) || report.Migrated < 5 {
		t.Fatalf("apply report = %+v", report)
	}
	if len(report.Skipped) != 0 || len(report.Warnings) != 0 {
		t.Fatalf("unexpected skipped/warnings: %+v", report)
	}
	for _, shouldBeGone := range []string{legacyArchivesDir(), filepath.Join(fakeHome, "evidence"), filepath.Join(ScratchRoot(), "envs")} {
		if _, err := os.Lstat(shouldBeGone); !os.IsNotExist(err) {
			t.Fatalf("expected empty legacy dir %s to be removed: %v", shouldBeGone, err)
		}
	}

	if data, err := os.ReadFile(filepath.Join(ProjectEvidenceRoot(), "demo-proj", "run.log")); err != nil || string(data) != "project-evidence\n" {
		t.Fatalf("migrated project evidence = %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(SessionEvidencePath(active.ID), "report.md")); err != nil || string(data) != "flat-evidence\n" {
		t.Fatalf("migrated env evidence = %q, %v", data, err)
	}
	if data, err := os.ReadFile(filepath.Join(activeRoot, EnvEvidenceLinkName, "report.md")); err != nil || string(data) != "flat-evidence\n" {
		t.Fatalf("repointed .evidence link = %q, %v", data, err)
	}
	if info, err := os.Lstat(activeScratch); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected real .scratch dir, got info=%v err=%v", info, err)
	}
	if data, err := os.ReadFile(filepath.Join(activeScratch, "probe.txt")); err != nil || string(data) != "legacy-scratch\n" {
		t.Fatalf("migrated .scratch content = %q, %v", data, err)
	}

	archivedList, err := ListArchived()
	if err != nil || len(archivedList) != 2 {
		t.Fatalf("ListArchived after migrate = %+v, %v", archivedList, err)
	}
	restoredSnap, err := RestoreSession(snapArchived.ID)
	if err != nil {
		t.Fatalf("RestoreSession migrated snapshotted archive: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(restoredSnap.Repositories[0].Path, "dirty.txt")); err != nil || string(data) != "snap-dirty\n" {
		t.Fatalf("restored snap dirty file = %q, %v", data, err)
	}
	restoredFull, err := RestoreSession(fullArchived.ID)
	if err != nil {
		t.Fatalf("RestoreSession migrated full-tree archive: %v", err)
	}
	if restoredFull.Number == active.Number {
		t.Fatalf("migrated full archive kept colliding number %d", restoredFull.Number)
	}
	if data, err := os.ReadFile(filepath.Join(restoredFull.Repositories[0].Path, "kept.txt")); err != nil || string(data) != "full-tree\n" {
		t.Fatalf("restored full-tree file = %q, %v", data, err)
	}
	mustGit(t, restoredFull.Repositories[0].Path, "status", "--porcelain")

	seqRaw, err := os.ReadFile(filepath.Join(Home(), "environment-sequence"))
	if err != nil {
		t.Fatalf("read environment-sequence: %v", err)
	}
	seq, err := strconv.Atoi(strings.TrimSpace(string(seqRaw)))
	if err != nil || seq < restoredFull.Number {
		t.Fatalf("environment-sequence = %q, want >= %d", seqRaw, restoredFull.Number)
	}

	second, err := MigrateStorage(false)
	if err != nil {
		t.Fatalf("second MigrateStorage: %v", err)
	}
	if second.Migrated != 0 || len(second.Actions) != 0 {
		t.Fatalf("second migrate was not idempotent: %+v", second)
	}
}

func TestMigrateStorageSkipsHomeEvidenceForCustomXwingHome(t *testing.T) {
	fakeHome := t.TempDir()
	customXwing := filepath.Join(t.TempDir(), "custom-xwing")
	t.Setenv("HOME", fakeHome)
	t.Setenv("XWING_HOME", customXwing)

	untouched := filepath.Join(fakeHome, "evidence", "keep", "note.txt")
	writeTree(t, untouched, "stay\n")

	report, err := MigrateStorage(false)
	if err != nil {
		t.Fatalf("MigrateStorage: %v", err)
	}
	if report.Migrated != 0 {
		t.Fatalf("expected 0 migrations for custom XWING_HOME, got %+v", report)
	}
	if data, err := os.ReadFile(untouched); err != nil || string(data) != "stay\n" {
		t.Fatalf("custom XWING_HOME touched ~/evidence: %q %v", data, err)
	}
}

func TestMigrateStorageSafetyInvariantsAndRecovery(t *testing.T) {
	t.Run("evidence collision preserves symlink", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		source, _ := setupRemoteRepo(t)
		s := archiveFixture(t, source, "ev-collision")
		root := SessionPath(s.ID)
		flat := filepath.Join(EvidenceRoot(), s.ID)
		writeTree(t, filepath.Join(flat, "old.md"), "old\n")
		writeTree(t, filepath.Join(SessionEvidencePath(s.ID), "new.md"), "new\n")
		if err := os.Remove(filepath.Join(root, EnvEvidenceLinkName)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(flat, filepath.Join(root, EnvEvidenceLinkName)); err != nil {
			t.Fatal(err)
		}
		report, err := MigrateStorage(false)
		if err != nil {
			t.Fatal(err)
		}
		if report.Migrated != 0 || len(report.Skipped) < 2 {
			t.Fatalf("expected skipped evidence collision and link, got %+v", report)
		}
		if data, err := os.ReadFile(filepath.Join(root, EnvEvidenceLinkName, "old.md")); err != nil || string(data) != "old\n" {
			t.Fatalf("evidence link was repointed away from surviving flat dir: %q %v", data, err)
		}
	})

	t.Run("recovers absent scratch and temp scratch dir", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		source, _ := setupRemoteRepo(t)
		s := archiveFixture(t, source, "scratch-recover")
		root := SessionPath(s.ID)
		scratchPath := filepath.Join(root, EnvScratchDirName)
		if err := os.RemoveAll(scratchPath); err != nil {
			t.Fatal(err)
		}
		legacyScratch := filepath.Join(ScratchRoot(), "envs", s.ID)
		writeTree(t, filepath.Join(legacyScratch, "kept.txt"), "recovered\n")
		report, err := MigrateStorage(false)
		if err != nil {
			t.Fatal(err)
		}
		if report.Migrated != 1 {
			t.Fatalf("expected 1 migration, got %+v", report)
		}
		if data, err := os.ReadFile(filepath.Join(scratchPath, "kept.txt")); err != nil || string(data) != "recovered\n" {
			t.Fatalf("recovered scratch = %q, %v", data, err)
		}
	})

	t.Run("nextSessionNumber skips occupied numbered directory", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		if err := os.WriteFile(filepath.Join(Home(), "environment-sequence"), []byte("1\n"), 0o644); err != nil {
			if err := os.MkdirAll(Home(), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(Home(), "environment-sequence"), []byte("1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		occupied := filepath.Join(SessionsRoot(), "2")
		writeTree(t, filepath.Join(occupied, ".xwing"), "version: 2\nid: other-env\nnumber: 2\nstatus: archived\n")
		s, _, err := CreateSession("fresh-after-occupied", "", FreshnessOff, PublishedDeny)
		if err != nil {
			t.Fatal(err)
		}
		if s.Number != 3 {
			t.Fatalf("allocated number = %d, want 3 (skipping occupied 2)", s.Number)
		}
		if data, err := os.ReadFile(filepath.Join(occupied, ".xwing")); err != nil || !strings.Contains(string(data), "other-env") {
			t.Fatalf("occupied manifest was overwritten: %q %v", data, err)
		}
	})

	t.Run("refuses symlinked envs root", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		outside := t.TempDir()
		if err := os.MkdirAll(Home(), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, SessionsRoot()); err != nil {
			t.Fatal(err)
		}
		writeTree(t, filepath.Join(legacyArchivesDir(), "0123456789abcdef", ".xwing"), "version: 2\nid: 0123456789abcdef\nnumber: 1\nstatus: archived\n")
		if _, err := MigrateStorage(false); err == nil {
			t.Fatal("MigrateStorage accepted symlinked envs root")
		}
	})
}
