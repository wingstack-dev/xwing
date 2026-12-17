package env

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func archiveFullTreeForTest(t *testing.T, id string) Session {
	t.Helper()
	s, release, err := lockLoadedSession("id:" + id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	archived, err := archiveSessionModeLocked(s, false)
	if err != nil {
		t.Fatal(err)
	}
	return archived
}

func TestTreelessSnapshotArchiveAndRestoreRoundTrip(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	writeFile(t, filepath.Join(source, ".env"), "SECRET=1\n")
	writeFile(t, filepath.Join(source, ".gitignore"), ".env\nnode_modules/\ndist/\n")
	writeFile(t, filepath.Join(source, "package.json"), "{}\n")
	writeFile(t, filepath.Join(source, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	writeFile(t, filepath.Join(source, ".xwing-env.yaml"), "project: demo\ncommands:\n  install:\n    argv: [true]\n")
	mustGit(t, source, "add", ".gitignore", "package.json", "pnpm-lock.yaml", ".xwing-env.yaml")
	mustGit(t, source, "commit", "-m", "ignore env, node_modules, and dist")
	mustGit(t, source, "push", "origin", "HEAD")

	s := archiveFixture(t, source, "snapshot-dirty")
	wt := s.Repositories[0].Path
	writeFile(t, filepath.Join(wt, "README.md"), "staged line\n")
	mustGit(t, wt, "add", "README.md")
	writeFile(t, filepath.Join(wt, "README.md"), "staged line\nunstaged line\n")
	binPayload := []byte{0x00, 0x01, 0x02, 0xff, 0xfe, 0x10}
	if err := os.WriteFile(filepath.Join(wt, "blob.bin"), binPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	writeTree(t, filepath.Join(wt, "sub", "untracked.txt"), "hello untracked\n")
	_ = os.Remove(filepath.Join(wt, ".env"))
	if err := os.Symlink(filepath.Join(source, ".env"), filepath.Join(wt, ".env")); err != nil {
		t.Fatal(err)
	}
	writeTree(t, filepath.Join(wt, "node_modules", "pkg", "index.js"), "module.exports = 1;\n")
	writeTree(t, filepath.Join(wt, "dist", "bundle.js"), "bundle\n")

	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	repo := archived.Repositories[0]
	if !repo.ArchiveSnapshot || !repo.ArchiveDirty {
		t.Fatalf("archived repo = %+v, want ArchiveSnapshot=true ArchiveDirty=true", repo)
	}
	if _, err := os.Stat(repo.Path); !os.IsNotExist(err) {
		t.Fatalf("treeless snapshot left checked-out directory at %s: %v", repo.Path, err)
	}
	if l := AssessLifecycle(archived, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() || l.Blocked != BlockedDirty {
		t.Fatalf("dirty snapshot lifecycle = %+v, want BlockedDirty", l)
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil {
		t.Fatal("DeleteSession removed dirty snapshot without --discard-work")
	}

	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	rwt := restored.Repositories[0].Path
	if restored.Repositories[0].ArchiveSnapshot || restored.Repositories[0].ArchiveDirty {
		t.Fatalf("restored repo kept snapshot flags: %+v", restored.Repositories[0])
	}
	stagedDiff := mustGit(t, rwt, "diff", "--cached")
	if !strings.Contains(stagedDiff, "+staged line") || strings.Contains(stagedDiff, "unstaged line") {
		t.Fatalf("restored staged diff = %q", stagedDiff)
	}
	unstagedDiff := mustGit(t, rwt, "diff")
	if !strings.Contains(unstagedDiff, "+unstaged line") {
		t.Fatalf("restored unstaged diff = %q", unstagedDiff)
	}
	gotBin, err := os.ReadFile(filepath.Join(rwt, "blob.bin"))
	if err != nil || !bytes.Equal(gotBin, binPayload) {
		t.Fatalf("restored binary = %x %v", gotBin, err)
	}
	gotUntracked, err := os.ReadFile(filepath.Join(rwt, "sub", "untracked.txt"))
	if err != nil || string(gotUntracked) != "hello untracked\n" {
		t.Fatalf("restored untracked = %q %v", gotUntracked, err)
	}
	linkTarget, err := os.Readlink(filepath.Join(rwt, ".env"))
	if err != nil || linkTarget != filepath.Join(source, ".env") {
		t.Fatalf("restored .env symlink = %q %v", linkTarget, err)
	}
	if _, err := os.Stat(filepath.Join(rwt, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("disposable node_modules should not be restored: %v", err)
	}
}

func TestTreelessSnapshotDetachedHeadPinsAndCleansRef(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "snapshot-detached")
	wt := s.Repositories[0].Path
	mustGit(t, wt, "checkout", "--detach")
	writeFile(t, filepath.Join(wt, "detached.txt"), "detached commit\n")
	mustGit(t, wt, "add", "detached.txt")
	mustGit(t, wt, "commit", "-m", "detached work")
	wantHead := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD"))

	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	ref := archived.Repositories[0].ArchiveRef
	if !archived.Repositories[0].ArchiveSnapshot || ref == "" {
		t.Fatalf("detached snapshot = %+v, want pinned ArchiveRef", archived.Repositories[0])
	}
	gotRef := strings.TrimSpace(mustGit(t, source, "rev-parse", ref))
	if gotRef != wantHead {
		t.Fatalf("pinned ref = %s, want %s", gotRef, wantHead)
	}
	if l := AssessLifecycle(archived, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() || l.Blocked != BlockedUnpushed {
		t.Fatalf("unpushed detached snapshot = %+v, want BlockedUnpushed", l)
	}

	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if gotHead := strings.TrimSpace(mustGit(t, restored.Repositories[0].Path, "rev-parse", "HEAD")); gotHead != wantHead {
		t.Fatalf("restored HEAD = %s, want %s", gotHead, wantHead)
	}
	if _, err := git(source, "show-ref", "--verify", "--quiet", ref); err == nil {
		t.Fatalf("pinned ref %s was not cleaned up on restore", ref)
	}
}

func TestTreelessSnapshotKeepsIgnoredWorkAndDropsCaches(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	writeFile(t, filepath.Join(source, ".gitignore"), "local.secret\n.repos/\n/apps/web/node_modules/\n.vite/\n.turbo/\n.expo/\n.astro/\n.parcel-cache/\n")
	mustGit(t, source, "add", ".gitignore")
	writeTree(t, filepath.Join(source, "apps", "web", "dist", "fixture.txt"), "tracked fixture\n")
	mustGit(t, source, "add", "apps/web/dist/fixture.txt")
	mustGit(t, source, "commit", "-m", "add workspace fixture")
	mustGit(t, source, "push", "origin", "HEAD")

	for _, mode := range []string{"manual", "automatic"} {
		t.Run(mode, func(t *testing.T) {
			s := archiveFixture(t, source, mode)
			worktree := s.Repositories[0].Path
			retainedIgnored := map[string]string{
				"apps/web/local.secret": "do not drop\n",
				".repos/upstream/file":  "nested repository data\n",
			}
			for path, data := range retainedIgnored {
				writeTree(t, filepath.Join(worktree, path), data)
			}
			mustGit(t, filepath.Join(worktree, ".repos/upstream"), "init", "-q")
			caches := []string{"apps/web/node_modules", "apps/web/.vite", ".turbo", ".expo", ".astro", ".parcel-cache", ".repos/cache/node_modules"}
			for _, path := range caches {
				writeTree(t, filepath.Join(worktree, path, "data"), "cache\n")
			}
			writeTree(t, filepath.Join(worktree, "apps/web/node_modules/.vite/data"), "workspace cache\n")
			mustGit(t, filepath.Join(worktree, "apps/web/node_modules"), "init", "-q")
			var archived Session
			var err error
			if mode == "automatic" {
				archived, err = AutoArchiveSession(s.ID, time.Now().Add(archiveWindow(t)+time.Hour))
			} else {
				archived, err = ArchiveSession(s.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			repo := archived.Repositories[0]
			if !repo.ArchiveSnapshot {
				t.Fatal("worktree with retained ignored data should archive as a snapshot")
			}
			if _, err := os.Lstat(repo.Path); !os.IsNotExist(err) {
				t.Fatalf("snapshot left a checked-out worktree: %v", err)
			}
			if l := AssessLifecycle(archived, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() || l.Blocked != BlockedDirty {
				t.Fatalf("ignored data must block automatic deletion: %+v", l)
			}

			restored, err := RestoreSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			root := restored.Repositories[0].Path
			for path, want := range retainedIgnored {
				if got, err := os.ReadFile(filepath.Join(root, path)); err != nil || string(got) != want {
					t.Errorf("%s = %q, %v; want %q", path, got, err, want)
				}
			}
			for _, path := range caches {
				if _, err := os.Lstat(filepath.Join(root, path)); !os.IsNotExist(err) {
					t.Errorf("archive retained %s: %v", path, err)
				}
			}
			if _, err := os.Stat(filepath.Join(root, ".repos/upstream/.git/HEAD")); err != nil {
				t.Fatalf("restored nested repository: %v", err)
			}
			if got, err := os.ReadFile(filepath.Join(root, "apps/web/dist/fixture.txt")); err != nil || string(got) != "tracked fixture\n" {
				t.Fatalf("tracked file = %q, %v; want tracked fixture", got, err)
			}
		})
	}
	t.Run("mixed install", testTreelessSnapshotKeepsTrackedAndUnignoredInstallFiles)
}

func testTreelessSnapshotKeepsTrackedAndUnignoredInstallFiles(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	tracked, untracked := "packages/demo/node_modules/tracked.js", "packages/demo/node_modules/notes.txt"
	writeTree(t, filepath.Join(source, ".gitignore"), "packages/demo/node_modules/*\n!packages/demo/node_modules/notes.txt\n")
	writeTree(t, filepath.Join(source, tracked), "original\n")
	mustGit(t, source, "add", ".gitignore")
	mustGit(t, source, "add", "-f", tracked)
	mustGit(t, source, "commit", "-m", "track install fixture")
	s := archiveFixture(t, source, "mixed-install")
	root := s.Repositories[0].Path
	writeFile(t, filepath.Join(root, tracked), "modified\n")
	writeFile(t, filepath.Join(root, untracked), "untracked\n")
	writeFile(t, filepath.Join(root, "packages/demo/node_modules/ignored.js"), "generated\n")
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !archived.Repositories[0].ArchiveSnapshot {
		t.Fatal("worktree with a mixed install should archive as a snapshot")
	}
	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{tracked: "modified\n", untracked: "untracked\n", "packages/demo/node_modules/ignored.js": "generated\n"} {
		if got, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, path)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", path, got, err, want)
		}
	}
}

func TestTreelessSnapshotPreservesIgnoredFilesInCacheNamedSourceDirs(t *testing.T) {
	for _, tc := range []struct{ dir, name, ignore string }{
		{"build", "local.secret", "local.secret\n"},
		{"apps/web/dist", "local.secret", "local.secret\n"},
		{"packages/demo/node_modules", "local.secret", "local.secret\n"},
		{"apps/web/.vite", "local.secret", "local.secret\n"},
		{"build", ".env", ".*\n!.gitignore\n"},
	} {
		t.Run(tc.dir+"/"+tc.name, func(t *testing.T) {
			secret := filepath.Join(tc.dir, tc.name)
			s := ignoredDataFixture(t, "local-secret", tc.ignore,
				map[string]string{filepath.Join(tc.dir, "tracked.txt"): "source\n"},
				map[string]string{secret: "keep\n"})
			archived, err := ArchiveSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !archived.Repositories[0].ArchiveSnapshot {
				t.Fatal("expected snapshot")
			}
			if l := AssessLifecycle(archived, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() || l.Blocked != BlockedDirty {
				t.Fatalf("ignored file must block automatic deletion: %+v", l)
			}
			restored, err := RestoreSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, secret))
			if err != nil || string(got) != "keep\n" {
				t.Fatalf("restored ignored file = %q, %v", got, err)
			}
		})
	}
}

func TestTreelessSnapshotRestoresIgnoredSymlinks(t *testing.T) {
	external := t.TempDir()
	for name, target := range map[string]string{
		"relative.link": "README.md",
		"external.link": external,
		"dangling.link": "missing",
		"node_modules":  external,
	} {
		t.Run(name, func(t *testing.T) {
			s := ignoredDataFixture(t, "ignored-link", "*.link\nnode_modules\n", nil, nil)
			if err := os.Symlink(target, filepath.Join(s.Repositories[0].Path, name)); err != nil {
				t.Fatal(err)
			}
			archived, err := ArchiveSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !archived.Repositories[0].ArchiveSnapshot {
				t.Fatal("expected snapshot")
			}
			restored, err := RestoreSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.Readlink(filepath.Join(restored.Repositories[0].Path, name))
			if err != nil || got != target {
				t.Fatalf("restored link target = %q, %v; want %q", got, err, target)
			}
		})
	}
}

func TestTreelessSnapshotRestoresRepositoriesInsideIgnoredCaches(t *testing.T) {
	for _, cache := range []string{"dist", ".vite", "gen"} {
		t.Run(cache, func(t *testing.T) {
			s := ignoredDataFixture(t, "nested-cache", cache+"/\n", map[string]string{
				".xwing-env.yaml": "project: demo\ngenerated: [gen]\n",
			}, nil)
			file := filepath.Join(cache, "tool", ".hg", "store", "data")
			writeTree(t, filepath.Join(s.Repositories[0].Path, file), "history\n")

			archived, err := ArchiveSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !archived.Repositories[0].ArchiveSnapshot {
				t.Fatal("expected snapshot")
			}
			if l := AssessLifecycle(archived, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() || l.Blocked != BlockedDirty {
				t.Fatalf("nested repository must block automatic deletion: %+v", l)
			}
			restored, err := RestoreSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, file))
			if err != nil || string(data) != "history\n" {
				t.Fatalf("restored repository data = %q, %v", data, err)
			}
		})
	}
}

func TestTreelessSnapshotReviewSafetyRegressions(t *testing.T) {
	t.Run("same-basename repositories keep separate snapshots", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		parentA := filepath.Join(t.TempDir(), "a")
		parentB := filepath.Join(t.TempDir(), "b")
		if err := os.MkdirAll(parentA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(parentB, 0o755); err != nil {
			t.Fatal(err)
		}
		repoA := initNamedRemoteRepo(t, filepath.Join(parentA, "shared"))
		repoB := initNamedRemoteRepo(t, filepath.Join(parentB, "shared"))

		s, _, err := CreateSession("same-name", "", FreshnessOff, PublishedDeny)
		if err != nil {
			t.Fatal(err)
		}
		s, _, err = AddRepository(s.ID, repoA, "branch-a", "main")
		if err != nil {
			t.Fatal(err)
		}
		s, _, err = AddRepository(s.ID, repoB, "branch-b", "main")
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(s.Repositories[0].Path, "only.txt"), "from-a\n")
		writeFile(t, filepath.Join(s.Repositories[1].Path, "only.txt"), "from-b\n")

		archived, err := ArchiveSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if archived.Repositories[0].ArchiveSnapshotDir == archived.Repositories[1].ArchiveSnapshotDir {
			t.Fatalf("snapshot keys collided: %+v", archived.Repositories)
		}
		restored, err := RestoreSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		gotA, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, "only.txt"))
		if err != nil || string(gotA) != "from-a\n" {
			t.Fatalf("repo A content = %q %v", gotA, err)
		}
		gotB, err := os.ReadFile(filepath.Join(restored.Repositories[1].Path, "only.txt"))
		if err != nil || string(gotB) != "from-b\n" {
			t.Fatalf("repo B content = %q %v", gotB, err)
		}
	})

	t.Run("untracked nested git repo falls back to full-tree archive", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		source, _ := setupRemoteRepo(t)
		s := archiveFixture(t, source, "nested-untracked")
		nested := filepath.Join(s.Repositories[0].Path, "embedded")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		mustGit(t, nested, "init")
		writeFile(t, filepath.Join(nested, "keep.txt"), "embedded-work\n")

		archived, err := ArchiveSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if archived.Repositories[0].ArchiveSnapshot {
			t.Fatal("worktree with untracked nested git repo should fall back to full-tree archive")
		}
		got, err := os.ReadFile(filepath.Join(archived.Repositories[0].Path, "embedded", "keep.txt"))
		if err != nil || string(got) != "embedded-work\n" {
			t.Fatalf("embedded repo lost: %q %v", got, err)
		}
	})

	t.Run("branch advanced while archived restores at pinned archived commit", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		source, _ := setupRemoteRepo(t)
		s := archiveFixture(t, source, "moved-branch")
		wt := s.Repositories[0].Path
		branch := s.Repositories[0].Branch
		archivedHead := strings.TrimSpace(mustGit(t, wt, "rev-parse", "HEAD"))
		writeFile(t, filepath.Join(wt, "README.md"), "wip change\n")

		if _, err := ArchiveSession(s.ID); err != nil {
			t.Fatal(err)
		}
		mustGit(t, source, "checkout", branch)
		writeFile(t, filepath.Join(source, "README.md"), "diverged on source\n")
		mustGit(t, source, "add", "README.md")
		mustGit(t, source, "commit", "-m", "advance branch while archived")
		mustGit(t, source, "checkout", "main")

		restored, err := RestoreSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if gotHead := strings.TrimSpace(mustGit(t, restored.Repositories[0].Path, "rev-parse", "HEAD")); gotHead != archivedHead {
			t.Fatalf("restored HEAD = %s, want pinned %s", gotHead, archivedHead)
		}
		got, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, "README.md"))
		if err != nil || string(got) != "wip change\n" {
			t.Fatalf("restored README.md = %q %v", got, err)
		}
	})

	t.Run("detached reference with local commit blocks auto-delete", func(t *testing.T) {
		s, _, _ := referenceFixture(t)
		refPath := s.References[0].Path
		writeFile(t, filepath.Join(refPath, "ref-only.txt"), "local ref commit\n")
		mustGit(t, refPath, "add", "ref-only.txt")
		mustGit(t, refPath, "commit", "-m", "detached ref commit")

		archived, err := ArchiveSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if !archived.References[0].ArchiveSnapshot {
			t.Fatal("clean reference should archive as treeless snapshot")
		}
		if l := AssessLifecycle(archived, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() {
			t.Fatalf("reference with unmerged local commit was eligible for auto-delete: %+v", l)
		}
		if _, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil {
			t.Fatal("DeleteSession removed archived reference with unmerged local commit")
		}
	})

	t.Run("legacy archive user .snapshots directory is preserved", func(t *testing.T) {
		s := remoteArchiveFixture(t, "user-snapshots")
		archived := archiveFullTreeForTest(t, s.ID)
		userSnap := filepath.Join(archived.Path, ".snapshots", "important.txt")
		writeTree(t, userSnap, "user data\n")

		if report, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil || report.Deleted {
			t.Fatalf("user .snapshots directory was deleted: %+v %v", report, err)
		}
		if got, err := os.ReadFile(userSnap); err != nil || string(got) != "user data\n" {
			t.Fatalf("user .snapshots file lost: %q %v", got, err)
		}
	})

	t.Run("corrupt snapshot payload fails restore without partial active worktree", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		source, _ := setupRemoteRepo(t)
		s := archiveFixture(t, source, "corrupt-snap")
		writeFile(t, filepath.Join(s.Repositories[0].Path, "README.md"), "modified\n")

		archived, err := ArchiveSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		patch := filepath.Join(archived.Path, archiveSnapshotsDir, archived.Repositories[0].ArchiveSnapshotDir, "unstaged.patch")
		writeFile(t, patch, "corrupted\n")

		if _, err := RestoreSession(s.ID); err == nil || !strings.Contains(err.Error(), "checksum") {
			t.Fatalf("corrupt snapshot restore = %v, want checksum error", err)
		}
		if _, err := os.Stat(filepath.Join(SessionPath(s.ID), filepath.Base(archived.Repositories[0].Path))); !os.IsNotExist(err) {
			t.Fatalf("failed restore left active worktree behind: %v", err)
		}
	})

	t.Run("diff.noprefix and color.ui config do not break snapshot restore", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		source, _ := setupRemoteRepo(t)
		mustGit(t, source, "config", "diff.noprefix", "true")
		mustGit(t, source, "config", "color.ui", "always")
		s := archiveFixture(t, source, "git-config")
		wt := s.Repositories[0].Path
		writeFile(t, filepath.Join(wt, "README.md"), "configured staged\n")
		mustGit(t, wt, "add", "README.md")
		writeFile(t, filepath.Join(wt, "README.md"), "configured staged\nconfigured unstaged\n")

		if _, err := ArchiveSession(s.ID); err != nil {
			t.Fatal(err)
		}
		restored, err := RestoreSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, "README.md"))
		if err != nil || string(got) != "configured staged\nconfigured unstaged\n" {
			t.Fatalf("restored file = %q %v", got, err)
		}
	})

	t.Run("in-progress merge falls back to full-tree archive", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		source, _ := setupRemoteRepo(t)
		s := archiveFixture(t, source, "merge-in-progress")
		gitDir := strings.TrimSpace(mustGit(t, s.Repositories[0].Path, "rev-parse", "--path-format=absolute", "--git-dir"))
		head := strings.TrimSpace(mustGit(t, s.Repositories[0].Path, "rev-parse", "HEAD"))
		writeFile(t, filepath.Join(gitDir, "MERGE_HEAD"), head+"\n")

		archived, err := ArchiveSession(s.ID)
		if err != nil {
			t.Fatal(err)
		}
		if archived.Repositories[0].ArchiveSnapshot {
			t.Fatal("worktree with MERGE_HEAD should fall back to full-tree archive")
		}
	})

	t.Run("manual delete blocks when branch was rewritten while archived", func(t *testing.T) {
		t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
		source, _ := setupRemoteRepo(t)
		s := archiveFixture(t, source, "rewritten-branch")
		wt := s.Repositories[0].Path
		branch := s.Repositories[0].Branch
		writeFile(t, filepath.Join(wt, "keep.txt"), "local commit\n")
		mustGit(t, wt, "add", "keep.txt")
		mustGit(t, wt, "commit", "-m", "archived local commit")

		if _, err := ArchiveSession(s.ID); err != nil {
			t.Fatal(err)
		}
		mustGit(t, source, "branch", "-D", branch)

		if report, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil || report.Deleted {
			t.Fatalf("manual delete dropped archived commit after branch deletion: %+v %v", report, err)
		}
	})

	t.Run("worktree named .snapshots or case alias disables snapshotting", func(t *testing.T) {
		for _, name := range []string{".snapshots", ".SNAPSHOTS"} {
			t.Run(name, func(t *testing.T) {
				t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
				dotSnapRepo := initNamedRemoteRepo(t, filepath.Join(t.TempDir(), name))
				otherRepo := initNamedRemoteRepo(t, filepath.Join(t.TempDir(), "app"))
				s, _, err := CreateSession("dot-snapshots-worktree", "", FreshnessOff, PublishedDeny)
				if err != nil {
					t.Fatal(err)
				}
				s, _, err = AddRepository(s.ID, dotSnapRepo, "dot-snap-branch", "main")
				if err != nil {
					t.Fatal(err)
				}
				s, _, err = AddRepository(s.ID, otherRepo, "app-branch", "main")
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(s.Repositories[0].Path, "custom.txt"), "user file\n")
				writeFile(t, filepath.Join(s.Repositories[1].Path, "dirty.txt"), "dirty\n")

				archived, err := ArchiveSession(s.ID)
				if err != nil {
					t.Fatal(err)
				}
				if archived.HasOwnedSnapshots {
					t.Fatal("HasOwnedSnapshots should be false when a worktree reserves .snapshots")
				}
				for _, repo := range archived.Repositories {
					if repo.ArchiveSnapshot {
						t.Fatalf("repo %s should fall back to full-tree archive when another worktree is named %s", repo.Name, name)
					}
				}
				marker := filepath.Join(SessionStoragePath(archived), archiveSnapshotsDir, archiveSnapshotsMarker)
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("unexpected snapshot marker written into %s worktree: %v", name, err)
				}
			})
		}
	})
}

func initNamedRemoteRepo(t *testing.T, dir string) string {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "remote.git")
	mustGit(t, "", "init", "--bare", remote)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "init", "-b", "main")
	mustGit(t, dir, "config", "user.email", "test@example.com")
	mustGit(t, dir, "config", "user.name", "Test")
	writeFile(t, filepath.Join(dir, "README.md"), "base\n")
	mustGit(t, dir, "add", "README.md")
	mustGit(t, dir, "commit", "-m", "init")
	mustGit(t, dir, "remote", "add", "origin", remote)
	mustGit(t, dir, "push", "-u", "origin", "main")
	return dir
}
