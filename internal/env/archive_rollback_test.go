package env

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveRollsBackEarlierWorktreeMoves(t *testing.T) {
	for _, kind := range []string{"repository", "reference"} {
		for _, blocker := range []string{"locked", "missing"} {
			t.Run(kind+"/"+blocker, func(t *testing.T) {
				t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
				first, _ := setupRemoteRepo(t)
				second, _ := setupRemoteRepo(t)
				session := archiveFixture(t, first, "rollback")
				var err error
				if kind == "repository" {
					session, _, err = AddRepository(session.ID, second, "second", "main")
				} else {
					session, err = AddReference(session.ID, second, "")
				}
				if err != nil {
					t.Fatal(err)
				}
				blocked := sessionWorktrees(session)[1]
				firstPath := session.Repositories[0].Path
				writeFile(t, filepath.Join(firstPath, "README.md"), "modified\n")
				writeFile(t, filepath.Join(firstPath, "untracked.txt"), "untracked\n")
				recoverPath := filepath.Join(t.TempDir(), "missing-worktree")
				if blocker == "locked" {
					mustGit(t, blocked.Source, "worktree", "lock", blocked.Path)
				} else if err := os.Rename(blocked.Path, recoverPath); err != nil {
					t.Fatal(err)
				}
				if _, err := ArchiveSession(session.ID); err == nil {
					t.Fatal("expected blocked archive")
				}
				active, err := FindSession("id:" + session.ID)
				if err != nil || active.Repositories[0].Path != firstPath {
					t.Fatalf("active manifest: %+v %v", active, err)
				}
				for name, want := range map[string]string{"README.md": "modified\n", "untracked.txt": "untracked\n"} {
					data, err := os.ReadFile(filepath.Join(firstPath, name))
					if err != nil || string(data) != want {
						t.Fatalf("preserved %s: %q %v", name, data, err)
					}
				}
				if _, err := os.Stat(filepath.Join(SessionPath(session.ID), archiveSnapshotsDir)); !os.IsNotExist(err) {
					t.Fatalf("partial archive snapshots survived rollback: %v", err)
				}
				if blocker == "locked" {
					mustGit(t, blocked.Source, "worktree", "unlock", blocked.Path)
				} else if err := os.Rename(recoverPath, blocked.Path); err != nil {
					t.Fatal(err)
				}
				if _, err := ArchiveSession(session.ID); err != nil {
					t.Fatalf("retry: %v", err)
				}
				restored, err := RestoreSession(session.ID)
				if err != nil {
					t.Fatalf("restore after retry: %v", err)
				}
				for name, want := range map[string]string{"README.md": "modified\n", "untracked.txt": "untracked\n"} {
					data, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, name))
					if err != nil || string(data) != want {
						t.Fatalf("restored %s: %q %v", name, data, err)
					}
				}
			})
		}
	}
}

func TestArchiveRollsBackMetadataBeforeManifestCommit(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	session := archiveFixture(t, source, "metadata")
	root := SessionPath(session.ID)
	writeTree(t, filepath.Join(root, "standards.json"), "standards\n")
	writeTree(t, filepath.Join(root, "tmp", "payload"), "scratch\n")
	writeTree(t, filepath.Join(root, ".state", "check-home", "data"), "home\n")
	writeTree(t, filepath.Join(root, ".state", "c2.done"), "done\n")
	writeFile(t, filepath.Join(session.Repositories[0].Path, "untracked.txt"), "kept\n")
	if err := EnsureGeneratedState(session.ID); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(GeneratedStatePath(session.ID), "logs", "kept.log"), "log\n")
	exchange := filepath.Join(root, ".exchange")
	savedExchange := filepath.Join(t.TempDir(), "saved-exchange")
	if err := os.Rename(exchange, savedExchange); err != nil {
		t.Fatal(err)
	}
	writeFile(t, exchange, "blocker\n")
	if _, err := ArchiveSession(session.ID); err == nil || !strings.Contains(err.Error(), "session exchange path") {
		t.Fatalf("archive exchange error = %v", err)
	}
	for path, want := range map[string]string{filepath.Join(session.Repositories[0].Path, "untracked.txt"): "kept\n", filepath.Join(GeneratedStatePath(session.ID), "logs", "kept.log"): "log\n", exchange: "blocker\n", filepath.Join(root, "standards.json"): "standards\n", filepath.Join(root, "tmp", "payload"): "scratch\n", filepath.Join(root, ".state", "check-home", "data"): "home\n", filepath.Join(root, ".state", "c2.done"): "done\n"} {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("preserved %s: %q %v", path, data, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, archiveSnapshotsDir)); !os.IsNotExist(err) {
		t.Fatalf("partial archive snapshots survived rollback: %v", err)
	}
	if err := os.Remove(exchange); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(savedExchange, exchange); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchiveSession(session.ID); err != nil {
		t.Fatalf("retry: %v", err)
	}
}

func TestInPlaceArchiveRollbackCleansPartialSnapshotsAndRefs(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	original := archiveFixture(t, source, "rollback-in-place")
	root := SessionPath(original.ID)
	head := mustGit(t, original.Repositories[0].Path, "rev-parse", "HEAD")
	ref := "refs/xwing/archives/" + original.ID + "/repo-demo"
	mustGit(t, source, "update-ref", ref, head)
	writeTree(t, filepath.Join(root, archiveSnapshotsDir, archiveSnapshotsMarker), "xwing-snapshots-v1\n")
	writeTree(t, filepath.Join(root, archiveSnapshotsDir, "repo-demo", "manifest.json"), "{}\n")

	err := rollbackInPlaceArchive(root, []pinnedArchiveRef{{source: source, ref: ref}}, nil, true, errors.New("manifest write failed"))
	if err == nil || !strings.Contains(err.Error(), "manifest write failed") {
		t.Fatalf("rollbackInPlaceArchive err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, archiveSnapshotsDir)); !os.IsNotExist(err) {
		t.Fatalf("partial .snapshots survived rollback: %v", err)
	}
	if _, err := git(source, "show-ref", "--verify", "--quiet", ref); err == nil {
		t.Fatalf("pinned archive ref %s survived rollback", ref)
	}
	active, err := FindSession("id:" + original.ID)
	if err != nil || active.Status == "archived" {
		t.Fatalf("active session after rollback = %+v, %v", active, err)
	}
}

func TestRemoveSessionLockedRefusesArchivedSnapshots(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "race-remove")
	writeFile(t, filepath.Join(s.Repositories[0].Path, "draft.txt"), "unsaved\n")
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := removeSessionLocked(archived, false, true); err == nil || !strings.Contains(err.Error(), "archived") {
		t.Fatalf("removeSessionLocked on archived session = %v, want archived refusal", err)
	}
	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, "draft.txt")); err != nil || string(data) != "unsaved\n" {
		t.Fatalf("snapshot lost after refused remove: %q %v", data, err)
	}
}

func TestInterruptedInPlaceArchiveRecoversRetainedCheckoutOnRestore(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "interrupted-archive")
	wtPath := s.Repositories[0].Path
	writeFile(t, filepath.Join(wtPath, "work.txt"), "before-crash\n")
	root := SessionPath(s.ID)

	var createdRefs []pinnedArchiveRef
	updated, _, _, err := captureWorktreeSnapshot(s.ID, root, archiveSnapshotKey(wtPath, false), s.Repositories[0], false, nil, &createdRefs)
	if err != nil {
		t.Fatal(err)
	}
	s.Repositories[0] = updated
	s.Status = "archived"
	s.HasOwnedSnapshots = true
	s.ArchivedAt = s.UpdatedAt
	if err := writeSessionManifest(s, root); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(wtPath, "work.txt"), "newer-edit-after-crash\n")

	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatalf("restore interrupted archive: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, "work.txt")); err != nil || string(data) != "newer-edit-after-crash\n" {
		t.Fatalf("retained checkout edits lost: %q %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(root, archiveSnapshotsDir)); !os.IsNotExist(err) {
		t.Fatalf("snapshots dir remained after recovery restore: %v", err)
	}
}

func TestInPlaceRestoreRefusesEscapingRepoPath(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "escape-restore")
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	root := SessionStoragePath(archived)
	escapeParent := filepath.Join(root, "escape-parent")
	if err := os.Symlink(outside, escapeParent); err != nil {
		t.Fatal(err)
	}
	archived.Repositories[0].Path = filepath.Join(escapeParent, "checkout")
	if err := writeSessionManifest(archived, root); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreSession(archived.ID); err == nil {
		t.Fatal("RestoreSession allowed restoring through symlinked parent")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("RestoreSession created entries outside archive root: %v", entries)
	}
}

func TestInPlaceArchiveSurvivesMissingByID(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "missing-byid")
	root := SessionPath(s.ID)
	scratchPath := filepath.Join(root, EnvScratchDirName)
	writeTree(t, filepath.Join(scratchPath, "probe.txt"), "env-scratch\n")

	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatalf("ArchiveSession: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(scratchPath, "probe.txt")); err != nil || string(data) != "env-scratch\n" {
		t.Fatalf("scratch payload lost: %q %v", data, err)
	}

	if err := os.Remove(filepath.Join(sessionIDsRoot(), s.ID)); err != nil {
		t.Fatal(err)
	}
	list, err := ListArchived()
	if err != nil || len(list) != 1 {
		t.Fatalf("ListArchived without by-id link: %+v %v", list, err)
	}
	if got := SessionStoragePath(list[0]); got != root {
		t.Fatalf("SessionStoragePath without by-id = %q, want %q", got, root)
	}
	if _, err := RestoreSession(archived.ID); err != nil {
		t.Fatalf("RestoreSession without by-id link: %v", err)
	}
}
