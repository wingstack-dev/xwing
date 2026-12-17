package env

import (
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTrimStorageReclaimsLargestFirstToEightyPercent(t *testing.T) {
	for _, mode := range []string{"apply", "dry-run", "under-budget"} {
		t.Run(mode, func(t *testing.T) {
			_, session, result := reclaimRepo(t)
			root := SessionExchangePath(session.ID)
			scratch := filepath.Join(root, "private-home")
			build := filepath.Join(result.Path, "web", "dist")
			small := filepath.Join(root, "small")
			orphan := filepath.Join(Home(), "candidates", "gone")
			keep := []string{
				filepath.Join(result.Path, "web", "node_modules", "lib.js"),
				filepath.Join(root, "artifacts", "keep"),
				filepath.Join(SessionPath(session.ID), "keep"),
				filepath.Join(Home(), "candidates", ".shared", "keep"),
			}
			for _, path := range keep {
				writeTree(t, path, strings.Repeat("k", 2000))
			}
			writeTree(t, filepath.Join(Home(), "toolstore", "outside-budget"), strings.Repeat("k", 50000))
			writeTree(t, filepath.Join(scratch, "cache"), strings.Repeat("s", 10000))
			writeTree(t, filepath.Join(build, "bundle.js"), strings.Repeat("b", 7000))
			writeTree(t, small, strings.Repeat("s", 1000))
			writeTree(t, filepath.Join(orphan, "tool"), strings.Repeat("o", 500))
			now := time.Now().Add(8 * 24 * time.Hour)
			baseline, err := TrimStorage(now, 1<<60, 0, 24*time.Hour, false)
			if err != nil {
				t.Fatal(err)
			}
			wantAfter := baseline.Before - allocated(t, filepath.Join(scratch, "cache"), filepath.Join(build, "bundle.js"))
			limit := (wantAfter*5 + 3) / 4
			if baseline.Before <= limit {
				t.Fatalf("fixture is under budget: %+v, limit %d", baseline, limit)
			}
			wantRemoved := 2
			if mode == "under-budget" {
				limit, wantAfter, wantRemoved = baseline.Before, baseline.Before, 0
			}
			trim, err := TrimStorage(now, limit, limit*4/5, 24*time.Hour, mode == "dry-run")
			if err != nil || trim.Before != baseline.Before || trim.After != wantAfter || trim.Removed != wantRemoved {
				t.Fatalf("trim = %+v, %v; want %d -> %d removing %d", trim, err, baseline.Before, wantAfter, wantRemoved)
			}
			if mode != "under-budget" && trim.Items != 4 {
				t.Fatalf("eligible items = %d, want scratch, build, small scratch and orphan", trim.Items)
			}
			wantDirs := []string{filepath.Join(Home(), "envs"), filepath.Join(Home(), "candidates"), filepath.Join(Home(), "scratch")}
			if !reflect.DeepEqual(trim.Dirs, wantDirs) {
				t.Fatalf("storage roots = %v", trim.Dirs)
			}
			for _, path := range []string{scratch, build} {
				_, err := os.Stat(path)
				if mode == "apply" {
					if !os.IsNotExist(err) {
						t.Errorf("%s survived: %v", path, err)
					}
				} else if err != nil {
					t.Errorf("%s removed: %v", path, err)
				}
			}
			for _, path := range append(keep, small, orphan) {
				if _, err := os.Stat(path); err != nil {
					t.Errorf("retained %s removed: %v", path, err)
				}
			}
			after, err := TrimStorage(now, 1<<60, 0, 24*time.Hour, false)
			actual := baseline.Before
			if mode == "apply" {
				actual = wantAfter
			}
			if err != nil || after.Before != actual {
				t.Fatalf("measured storage after trim = %+v, %v; want %d", after, err, actual)
			}
		})
	}
}

func TestTrimStorageStopsWhenOnlyRetainedStorageRemains(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	writeTree(t, filepath.Join(Home(), "envs", "keep"), strings.Repeat("k", 1000))
	want := allocated(t, filepath.Join(Home(), "envs", "keep"))
	trim, err := TrimStorage(time.Now(), 100, 80, 24*time.Hour, false)
	if err != nil || trim.Before != want || trim.After != want || trim.Removed != 0 || trim.Items != 0 {
		t.Fatalf("retained storage = %+v, %v", trim, err)
	}
}

func TestTrimStorageRemovesArchivedBuildOutput(t *testing.T) {
	_, session, _ := reclaimRepo(t)
	archived := archiveFullTreeForTest(t, session.ID)
	bundle := filepath.Join(archived.Repositories[0].Path, "web", ".next", "bundle.js")
	writeTree(t, bundle, strings.Repeat("b", 4096))
	size := allocated(t, bundle)
	now := time.Now().Add(48 * time.Hour)
	baseline, err := TrimStorage(now, 1<<60, 0, 24*time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	trim, err := TrimStorage(now, baseline.Before-1, baseline.Before-size, 24*time.Hour, false)
	if err != nil || trim.Before != baseline.Before || trim.After != baseline.Before-size || trim.Removed != 1 || trim.Items != 1 {
		t.Fatalf("archived storage trim = %+v, %v", trim, err)
	}
	if _, err := os.Stat(filepath.Join(archived.Repositories[0].Path, "web", ".next")); !os.IsNotExist(err) {
		t.Fatalf("archived build output survived: %v", err)
	}
	for _, path := range []string{filepath.Join(archived.Path, ".xwing"), filepath.Join(archived.Repositories[0].Path, "README.md")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("archive content removed: %v", err)
		}
	}
}

func TestTrimStorageKeepsFreshScratchInActiveEnvironment(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("recent", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	scratch := filepath.Join(SessionExchangePath(session.ID), "private-home")
	writeFile(t, scratch, strings.Repeat("s", 1000))
	trim, err := TrimStorage(time.Now(), 100, 80, 24*time.Hour, false)
	if err != nil || trim.Before <= 100 || trim.After != trim.Before || trim.Removed != 0 {
		t.Fatalf("recent environment trim = %+v, %v", trim, err)
	}
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("recent scratch removed: %v", err)
	}
}

func TestTrimStorageRemovesStaleStorageFromActiveEnvironment(t *testing.T) {
	_, session, result := reclaimRepo(t)
	now := time.Now().Add(48 * time.Hour)
	recent := []string{
		filepath.Join(SessionExchangePath(session.ID), "private-home"),
		filepath.Join(result.Path, "web", "dist"),
	}
	for _, path := range recent {
		file := filepath.Join(path, "output")
		writeTree(t, file, strings.Repeat("r", 1000))
		ageTree(t, path, now.Add(-48*time.Hour))
		if err := os.Chtimes(file, now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	stale := filepath.Join(SessionExchangePath(session.ID), "stale")
	writeFile(t, stale, strings.Repeat("s", 100))
	size := allocated(t, stale)
	trim, err := TrimStorage(now, 100, 80, 24*time.Hour, false)
	if err != nil || trim.Before <= 100 || trim.After != trim.Before-size || trim.Removed != 1 || trim.Items != 1 {
		t.Fatalf("active environment trim = %+v, %v; want only stale scratch removed", trim, err)
	}
	for _, path := range recent {
		if _, err := os.Stat(filepath.Join(path, "output")); err != nil {
			t.Errorf("recent output removed: %v", err)
		}
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatalf("stale scratch survived: %v", err)
	}
}

func TestTrimStorageMeasuresASymlinkedHome(t *testing.T) {
	target := t.TempDir()
	alias := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(target, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XWING_HOME", alias)
	writeTree(t, filepath.Join(Home(), "envs", "keep"), strings.Repeat("k", 1000))
	want := allocated(t, filepath.Join(Home(), "envs", "keep"))
	trim, err := TrimStorage(time.Now(), 100, 80, 24*time.Hour, false)
	if err != nil || trim.Before != want || trim.After != want || trim.Removed != 0 {
		t.Fatalf("storage through home symlink = %+v, %v", trim, err)
	}
}

// allocated sums the bytes the files' blocks occupy, which is what storage
// measurement counts.
func allocated(t *testing.T, paths ...string) int64 {
	t.Helper()
	var total int64
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		bytes, _, _ := fileUsage(info)
		total += bytes
	}
	return total
}

// writeTree writes a file, creating its parent directories.
func writeTree(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, body)
}

// ageTree backdates every file and directory under root, since a directory's
// own mtime counts toward its newest-file age.
func ageTree(t *testing.T, root string, at time.Time) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Chtimes(path, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTrimGoCacheRemovesLeastRecentlyUsedFirst(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	entries := []struct {
		path string
		age  time.Duration
	}{
		{"cd/cached-exe-d/tool", 96 * time.Hour},
		{"00/oldest-a", 72 * time.Hour},
		{"ab/older-d", 48 * time.Hour},
		{"00/newer-a", 2 * time.Hour},
		{"ff/newest-d", time.Minute},
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.path)
		writeTree(t, path, strings.Repeat("x", 100))
		if err := os.Chtimes(path, now.Add(-e.age), now.Add(-e.age)); err != nil {
			t.Fatal(err)
		}
	}
	outside := []string{"README", "trim.txt", "fuzz/corpus/seed", "zz/not-a-shard"}
	for _, name := range outside {
		path := filepath.Join(dir, name)
		writeTree(t, path, strings.Repeat("y", 1000))
		ancient := now.Add(-1000 * time.Hour)
		if err := os.Chtimes(path, ancient, ancient); err != nil {
			t.Fatal(err)
		}
	}

	ageTree(t, filepath.Join(dir, "cd", "cached-exe-d"), now.Add(-96*time.Hour))
	keepAfter := now.Add(-time.Hour)
	entry := allocated(t, filepath.Join(dir, "00/oldest-a"))
	dry, err := TrimGoCache(dir, 3*entry, 2*entry, keepAfter, true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Before != 5*entry || dry.After != 2*entry || dry.Removed != 3 || dry.Files != 5 {
		t.Fatalf("dry run = %+v, want five entries trimmed to two removing 3 of 5", dry)
	}
	if _, err := os.Stat(filepath.Join(dir, "00/oldest-a")); err != nil {
		t.Fatalf("dry run removed a file: %v", err)
	}

	trim, err := TrimGoCache(dir, 3*entry, 2*entry, keepAfter, false)
	if err != nil {
		t.Fatal(err)
	}
	if trim != dry {
		t.Fatalf("applied trim = %+v, want the dry run's %+v", trim, dry)
	}
	for _, gone := range []string{"cd/cached-exe-d", "00/oldest-a", "ab/older-d"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Errorf("%s survived the trim: %v", gone, err)
		}
	}
	for _, kept := range append([]string{"00/newer-a", "ff/newest-d"}, outside...) {
		if _, err := os.Stat(filepath.Join(dir, kept)); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}

	again, err := TrimGoCache(dir, 3*entry, 2*entry, keepAfter, false)
	if err != nil || again.Removed != 0 || again.Before != 2*entry {
		t.Fatalf("second trim = %+v, %v; want nothing removed", again, err)
	}

	inUse, err := TrimGoCache(dir, 0, 0, keepAfter, false)
	if err != nil || inUse.Removed != 1 || inUse.After != entry {
		t.Fatalf("trim to zero = %+v, %v; want only the entry older than keepAfter removed", inUse, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ff/newest-d")); err != nil {
		t.Fatalf("an entry a running build may hold was removed: %v", err)
	}
}

func TestTrimGoCacheLeavesACacheWithinItsLimit(t *testing.T) {
	dir := t.TempDir()
	writeTree(t, filepath.Join(dir, "01", "entry-a"), strings.Repeat("x", 100))
	entry := allocated(t, filepath.Join(dir, "01", "entry-a"))
	trim, err := TrimGoCache(dir, entry, 0, time.Now(), false)
	if err != nil || trim.Removed != 0 || trim.After != entry {
		t.Fatalf("trim = %+v, %v; want a cache at its limit left alone", trim, err)
	}
}

func TestJunkRemovesOnlyListedIgnoredDirectories(t *testing.T) {
	repo := setupRepo(t)
	writeTree(t, filepath.Join(repo, ".gitignore"),
		"/.tmp/\n/web/.tmp/\n.lintcache/\n.golangci-cache/\n.claude-scratch/\nbuild/\n.build-state/\n.lint-cache/\nnotes/\n/fresh/\n/pinned/.tmp/\n")
	writeTree(t, filepath.Join(repo, "tools", ".tmp", "keep.txt"), "authored\n")
	writeTree(t, filepath.Join(repo, "pinned", ".tmp", "keep.txt"), "force-added\n")
	mustGit(t, repo, "add", ".gitignore", "tools/.tmp/keep.txt")
	mustGit(t, repo, "add", "-f", "pinned/.tmp/keep.txt")
	mustGit(t, repo, "commit", "-m", "fixture")
	session, _, err := CreateSession("junk", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := AddRepository(session.ID, repo, "junk-work", "main")
	if err != nil {
		t.Fatal(err)
	}
	root := result.Path
	listed := []string{".tmp", ".lintcache", ".golangci-cache", ".claude-scratch", ".lint-cache", "web/.tmp"}
	unlisted := []string{"build/out.bin", "notes/todo.md", ".build-state/data", "tools/.tmp/keep.txt", "pinned/.tmp/keep.txt"}
	old := time.Now().Add(-48 * time.Hour)
	for _, dir := range listed {
		writeTree(t, filepath.Join(root, dir, "data"), "junk")
		ageTree(t, filepath.Join(root, dir), old)
	}
	for _, file := range unlisted[:3] {
		writeTree(t, filepath.Join(root, file), "keep")
		ageTree(t, filepath.Join(root, filepath.Dir(file)), old)
	}
	ageTree(t, filepath.Join(root, "tools"), old)
	ageTree(t, filepath.Join(root, "pinned"), old)
	fresh := filepath.Join(root, "fresh", ".lintcache")
	writeTree(t, filepath.Join(fresh, "data"), "in use")

	items, err := JunkItems(time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	resumed := filepath.Join(root, "web", ".tmp")
	writeTree(t, filepath.Join(resumed, "late"), "written after discovery")
	found := map[string]bool{}
	for _, item := range items {
		if item.Kind != ReclaimJunk {
			t.Fatalf("item kind = %q", item.Kind)
		}
		found[item.Path] = true
		removed, err := RemoveJunk(item, time.Now().Add(-time.Hour))
		if err != nil || removed == (item.Path == resumed) {
			t.Fatalf("remove %s = %v, %v", item.Path, removed, err)
		}
	}
	if _, err := os.Stat(filepath.Join(resumed, "late")); err != nil {
		t.Errorf("junk written after discovery was removed: %v", err)
	}
	for _, dir := range listed {
		path := filepath.Join(root, dir)
		if !found[path] {
			t.Errorf("listed junk %s was not reported; found %v", dir, found)
		}
		if path == resumed {
			continue
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("listed junk %s survived: %v", dir, err)
		}
	}
	if len(found) != len(listed) {
		t.Errorf("reported %d items, want exactly the %d listed: %v", len(found), len(listed), found)
	}
	for _, file := range append(unlisted, "fresh/.lintcache/data", "README.md") {
		if _, err := os.Stat(filepath.Join(root, file)); err != nil {
			t.Errorf("%s did not survive: %v", file, err)
		}
	}
}

func TestRemoveJunkSkipsFilesAndSymlinks(t *testing.T) {
	for _, kind := range []string{"file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			path := filepath.Join(Home(), ".tmp")
			if kind == "file" {
				writeFile(t, path, "keep")
			} else if err := os.Symlink(t.TempDir(), path); err != nil {
				t.Fatal(err)
			}
			removed, err := RemoveJunk(Reclaimable{Kind: ReclaimJunk, Path: path}, time.Now().Add(time.Hour))
			if err != nil || removed {
				t.Fatalf("remove %s = %v, %v; want skipped", kind, removed, err)
			}
			if _, err := os.Lstat(path); err != nil {
				t.Fatalf("skipped %s removed: %v", kind, err)
			}
		})
	}
}

func TestParseContainersKeepsOldAgentContainers(t *testing.T) {
	now := time.Date(2026, 9, 29, 12, 0, 0, 0, time.UTC)
	out := strings.Join([]string{
		"id1\tpg-integ\texited\t2026-09-27 10:00:00 -0600 MDT",
		"id2\tsw-pg-42\trunning\t2026-09-26 10:00:00 +0000 UTC",
		"id3\tpg-fresh\texited\t2026-09-29 11:00:00 +0000 UTC",
		"id4\tpostgres\texited\t2026-09-01 10:00:00 +0000 UTC",
		"garbage",
	}, "\n")
	got := parseContainers([]byte(out), now, 24*time.Hour, []string{"pg-", "sw-pg-"})
	if len(got) != 2 || got[0].Name != "pg-integ" || got[0].Running || got[1].Name != "sw-pg-42" || !got[1].Running {
		t.Fatalf("containers = %+v, want pg-integ (stopped) and sw-pg-42 (running)", got)
	}
}

func TestMeasureStorageBudgetSkipsSharedPnpmVirtualStore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory read permissions")
	}
	root := t.TempDir()
	store := filepath.Join(root, "pnpm-store")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(root, "env")
	modules := filepath.Join(tree, "node_modules")
	virtual := filepath.Join(modules, ".pnpm", "pkg")
	writeTree(t, filepath.Join(virtual, "index.js"), strings.Repeat("p", 8000))
	writeTree(t, filepath.Join(modules, ".modules.yaml"), `{"storeDir":"`+filepath.ToSlash(store)+`","virtualStoreDir":".pnpm"}`)
	kept := filepath.Join(tree, "src", "app.js")
	writeTree(t, kept, strings.Repeat("a", 2000))
	if err := os.Chmod(virtual, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(virtual, 0o755) })

	got, unreadable, err := measureStorageBudget(tree, hardlinks{})
	if err != nil {
		t.Fatal(err)
	}
	if len(unreadable) != 0 {
		t.Fatalf("unreadable = %+v, want shared pnpm virtual store skipped without walking", unreadable)
	}
	want := allocated(t, kept, filepath.Join(modules, ".modules.yaml"))
	if got != want {
		t.Fatalf("budget bytes = %d, want %d (only non-virtual-store files)", got, want)
	}
}

func TestTrimStorageArchivesOldestIdleEnvironmentsUnderPressure(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	writeFile(t, filepath.Join(source, "payload.bin"), strings.Repeat("p", 32768))
	mustGit(t, source, "add", "payload.bin")
	mustGit(t, source, "commit", "-m", "payload")
	mustGit(t, source, "push", "origin", "main")

	oldest := archiveFixture(t, source, "oldest-idle")
	held := archiveFixture(t, source, "held-idle")
	fresh := archiveFixture(t, source, "fresh-active")
	if _, _, err := RegisterHold("id:"+held.ID, "user", "pin", "keep", ""); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(72 * time.Hour)
	ageTree(t, SessionPath(oldest.ID), now.Add(-48*time.Hour))
	ageTree(t, SessionPath(held.ID), now.Add(-48*time.Hour))
	if err := os.WriteFile(filepath.Join(fresh.Repositories[0].Path, "touched.txt"), []byte("active\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(filepath.Join(fresh.Repositories[0].Path, "touched.txt"), now.Add(-time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	baseline, err := TrimStorage(now, 1<<60, 0, 24*time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	dry, err := TrimStorage(now, 100, 80, 24*time.Hour, true)
	if err != nil {
		t.Fatal(err)
	}
	if dry.Archived != 1 || len(dry.ArchivedIDs) != 1 || dry.ArchivedIDs[0] != oldest.ID {
		t.Fatalf("dry-run pressure trim = %+v, want only %s archived", dry, oldest.ID)
	}
	if _, err := FindSession("id:" + oldest.ID); err != nil {
		t.Fatalf("dry-run archived %s: %v", oldest.ID, err)
	}
	if _, err := os.Stat(filepath.Join(Home(), "candidates", oldest.ID)); !os.IsNotExist(err) {
		t.Fatalf("dry-run created candidate state: %v", err)
	}

	applied, err := TrimStorage(now, 100, 80, 24*time.Hour, false)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Archived != 1 || len(applied.ArchivedIDs) != 1 || applied.ArchivedIDs[0] != oldest.ID || applied.After >= baseline.Before {
		t.Fatalf("applied pressure trim = %+v (baseline %d), want %s archived and size reduced", applied, baseline.Before, oldest.ID)
	}
	if _, err := FindSession("id:" + oldest.ID); err == nil {
		t.Fatalf("oldest idle environment %s stayed active", oldest.ID)
	}
	for _, kept := range []Session{held, fresh} {
		if _, err := FindSession("id:" + kept.ID); err != nil {
			t.Fatalf("protected environment %s was archived: %v", kept.Name, err)
		}
	}
}
