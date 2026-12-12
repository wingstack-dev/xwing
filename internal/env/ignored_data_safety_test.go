package env

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// ignoredDataFixture commits ignore rules and tracked files to a pushed
// repository and returns an environment whose worktree holds the given
// untracked or ignored files.
func ignoredDataFixture(t *testing.T, name, ignore string, tracked, files map[string]string) Session {
	t.Helper()
	s := remoteArchiveFixture(t, name)
	worktree := s.Repositories[0].Path
	writeFile(t, filepath.Join(worktree, ".gitignore"), ignore)
	mustGit(t, worktree, "add", ".gitignore")
	for path, body := range tracked {
		writeTree(t, filepath.Join(worktree, path), body)
		mustGit(t, worktree, "add", "-f", path)
	}
	mustGit(t, worktree, "commit", "-m", "ignore generated data")
	mustGit(t, worktree, "push", "origin", "HEAD:refs/heads/"+s.Repositories[0].Branch)
	for path, body := range files {
		writeTree(t, filepath.Join(worktree, path), body)
	}
	return s
}

func snapshotTarEntries(t *testing.T, archiveRoot string, repo RepositoryState) map[string]bool {
	t.Helper()
	entries := map[string]bool{}
	if repo.ArchiveSnapshotDir == "" {
		return entries
	}
	file, err := os.Open(filepath.Join(archiveRoot, archiveSnapshotsDir, repo.ArchiveSnapshotDir, "untracked.tar.gz"))
	if os.IsNotExist(err) {
		return entries
	}
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return entries
		}
		if err != nil {
			t.Fatal(err)
		}
		entries[strings.TrimSuffix(hdr.Name, "/")] = true
	}
}

func TestSnapshotArchiveKeepsItsSnapshotWhenWorktreeRemovalFailsPartway(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root removes read-only directories")
	}
	files := map[string]string{"data/zz/locked/held.txt": "held\n"}
	for i := range 30 {
		files[filepath.Join("data", "only-copy-"+string(rune('a'+i%26))+strings.Repeat("x", i/26)+".txt")] = "only copy\n"
	}
	s := ignoredDataFixture(t, "partial-removal", "*.log\n", nil, files)
	worktree := s.Repositories[0].Path
	locked := filepath.Join(worktree, "data", "zz", "locked")
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	if _, err := ArchiveSession(s.ID); err == nil {
		t.Fatal("archive reported success while the worktree could not be removed")
	}
	archived, err := InspectDeleteSession("id:" + s.ID)
	if err != nil {
		t.Fatal(err)
	}
	repo := archived.Repositories[0]
	kept := snapshotTarEntries(t, SessionStoragePath(archived), repo)
	for path, body := range files {
		got, err := os.ReadFile(filepath.Join(worktree, path))
		if err == nil && string(got) == body {
			continue
		}
		if !repo.ArchiveSnapshot || !kept[path] {
			t.Fatalf("%s is gone from the worktree (%v) and from the archive (snapshot %v, entries %d)", path, err, repo.ArchiveSnapshot, len(kept))
		}
	}
	if repo.ArchiveSnapshot {
		if ref := mustGit(t, repo.Source, "for-each-ref", "--format=%(refname)", repo.ArchiveRef); strings.TrimSpace(ref) != repo.ArchiveRef {
			t.Fatalf("kept snapshot lost its archive ref %s", repo.ArchiveRef)
		}
	}
}

// nestedRepository commits a file in a new repository at dir that no remote
// holds, the way a tool's checkout or a hand-made clone would sit there.
func nestedRepository(t *testing.T, dir string) {
	t.Helper()
	writeTree(t, filepath.Join(dir, "work.txt"), "local only\n")
	mustGit(t, dir, "init", "-q")
	mustGit(t, dir, "add", "work.txt")
	mustGit(t, dir, "commit", "-q", "-m", "local only")
}

func TestBuildOutputReclaimKeepsTrackedFilesAndRechecksBeforeRemoving(t *testing.T) {
	s := ignoredDataFixture(t, "build", "dist/\n", map[string]string{"dist/keep.txt": "tracked\n"}, map[string]string{"dist/app.js": "built\n"})
	worktree := s.Repositories[0].Path
	writeFile(t, filepath.Join(worktree, "dist", "keep.txt"), "edited, not committed\n")
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range report.Items {
		if item.Path == filepath.Join(worktree, "dist") {
			t.Fatalf("reclaim offers %s, which holds a tracked file", item.Path)
		}
	}

	fresh := ignoredDataFixture(t, "build-later", "out/\n", nil, map[string]string{"out/app.js": "built\n"})
	out := filepath.Join(fresh.Repositories[0].Path, "out")
	report, err = ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	var item *Reclaimable
	for i := range report.Items {
		if report.Items[i].Path == out {
			item = &report.Items[i]
		}
	}
	if item == nil {
		t.Fatalf("items %+v miss %s", report.Items, out)
	}
	writeFile(t, filepath.Join(out, "notes.md"), "now tracked\n")
	mustGit(t, fresh.Repositories[0].Path, "add", "-f", "out/notes.md")
	if err := Reclaim(*item); err == nil {
		t.Fatal("reclaim removed build output that now holds a tracked file")
	}
	if _, err := os.Stat(filepath.Join(out, "notes.md")); err != nil {
		t.Fatalf("tracked file lost: %v", err)
	}
}

func TestBuildOutputAndJunkHoldingARepositoryStayGuarded(t *testing.T) {
	shapes := map[string]func(t *testing.T, worktree, dir string){
		"git repository": func(t *testing.T, _, dir string) { nestedRepository(t, dir) },
		"bare clone": func(t *testing.T, worktree, dir string) {
			mustGit(t, worktree, "clone", "-q", "--bare", worktree, dir)
		},
		"mercurial repository": func(t *testing.T, _, dir string) {
			writeTree(t, filepath.Join(dir, ".hg", "store", "data"), "history\n")
		},
	}
	for name, make := range shapes {
		t.Run(name, func(t *testing.T) {
			s := ignoredDataFixture(t, "repo-output", "dist/\n.tmp/\n", nil, nil)
			worktree := s.Repositories[0].Path
			dist, junk := filepath.Join(worktree, "dist"), filepath.Join(worktree, ".tmp")
			make(t, worktree, filepath.Join(dist, "tool"))
			make(t, worktree, filepath.Join(junk, "tool"))
			past := time.Now().Add(-2 * time.Hour)
			for _, dir := range []string{dist, junk} {
				_ = filepath.Walk(dir, func(path string, _ os.FileInfo, _ error) error {
					return os.Chtimes(path, past, past)
				})
			}
			report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range report.Items {
				if item.Path == dist {
					t.Fatalf("reclaim offers %s, which holds a repository", dist)
				}
			}
			items, err := JunkItems(time.Now(), time.Hour)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range items {
				if item.Path == junk {
					t.Fatalf("junk removal offers %s, which holds a repository", junk)
				}
			}
			// A stale plan made before the repository appeared is refused too.
			for _, item := range []Reclaimable{
				{SessionID: s.ID, Kind: ReclaimBuildOutput, Path: dist, repo: s.Repositories[0]},
				{SessionID: s.ID, Kind: ReclaimJunk, Path: junk, repo: s.Repositories[0]},
			} {
				if err := Reclaim(item); err == nil {
					t.Fatalf("reclaim removed %s holding a repository", item.Path)
				}
			}
		})
	}
}

func reclaimItemAt(t *testing.T, path string) Reclaimable {
	t.Helper()
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Dependencies: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range report.Items {
		if item.Path == path {
			return item
		}
	}
	t.Fatalf("items %+v skipped %+v miss %s", report.Items, report.Skipped, path)
	return Reclaimable{}
}

func TestReclaimRechecksRebuildabilityBeforeRemoving(t *testing.T) {
	cases := map[string]func(t *testing.T, worktree string){
		"tracked lockfile removed": func(t *testing.T, worktree string) {
			mustGit(t, worktree, "rm", "-q", "pnpm-lock.yaml")
		},
		"install command removed": func(t *testing.T, worktree string) {
			writeFile(t, filepath.Join(worktree, ".xwing-env.yaml"), "project: demo\n")
			mustGit(t, worktree, "add", ".xwing-env.yaml")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			_, worktree := appInstallRepo(t, appInstallManifest, true)
			modules := filepath.Join(worktree.Path, "node_modules")
			item := reclaimItemAt(t, modules)
			change(t, worktree.Path)
			if err := Reclaim(item); err == nil {
				t.Fatal("reclaim removed an install nothing can rebuild any more")
			}
			if _, err := os.Stat(filepath.Join(modules, ".pnpm", "pkg", "index.js")); err != nil {
				t.Fatalf("install lost: %v", err)
			}
		})
	}
}

func TestInstallsHoldingAnyRepositoryShapeStayGuarded(t *testing.T) {
	shapes := map[string]func(t *testing.T, worktree, dir string){
		"bare clone": func(t *testing.T, worktree, dir string) {
			mustGit(t, worktree, "clone", "-q", "--bare", worktree, dir)
		},
		"mercurial repository": func(t *testing.T, _, dir string) {
			writeTree(t, filepath.Join(dir, ".hg", "store", "data"), "history\n")
		},
		"jujutsu repository": func(t *testing.T, _, dir string) {
			writeTree(t, filepath.Join(dir, ".jj", "repo", "store"), "history\n")
		},
	}
	for name, make := range shapes {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			_, worktree := appInstallRepo(t, appInstallManifest, true)
			modules := filepath.Join(worktree.Path, "node_modules")
			item := reclaimItemAt(t, modules)
			make(t, worktree.Path, filepath.Join(modules, "tool"))
			if err := Reclaim(item); err == nil {
				t.Fatal("reclaim removed an install holding a repository")
			}
			if err := archiveDisposableFiles(worktree); err == nil {
				t.Fatal("deletion would discard an install holding a repository")
			}
		})
	}
}

func TestWorkspaceMembershipNeedsAPnpmLockfile(t *testing.T) {
	s := ignoredDataFixture(t, "npm-root", "node_modules/\n", map[string]string{
		".xwing-env.yaml":        appInstallManifest,
		"setup.sh":               "npm ci\n",
		"package.json":           "{}\n",
		"package-lock.json":      "{}\n",
		"pnpm-workspace.yaml":    "packages: [apps/*]\n",
		"apps/site/package.json": "{}\n",
	}, map[string]string{"apps/site/node_modules/my-lib/index.js": "mine\n"})
	if err := archiveDisposableFiles(s.Repositories[0]); err == nil {
		t.Fatal("deletion would discard a workspace install no pnpm lockfile rebuilds")
	}
}

func TestDeletionKeepsDisposableDataHoldingARepository(t *testing.T) {
	cases := map[string]struct {
		ignore  string
		tracked map[string]string
		nested  string
	}{
		"built-in output name": {ignore: "dist/\n", nested: "dist/tool"},
		"declared generated directory": {
			ignore:  "gen/\n",
			tracked: map[string]string{".xwing-env.yaml": "project: demo\ngenerated: [gen]\n"},
			nested:  "gen/tool",
		},
	}
	for name, tc := range cases {
		for shape, make := range map[string]func(t *testing.T, worktree, dir string){
			"git": func(t *testing.T, _, dir string) { nestedRepository(t, dir) },
			"bare": func(t *testing.T, worktree, dir string) {
				mustGit(t, worktree, "clone", "-q", "--bare", worktree, dir)
			},
		} {
			t.Run(name+"/"+shape, func(t *testing.T) {
				s := ignoredDataFixture(t, "nested", tc.ignore, tc.tracked, nil)
				worktree := s.Repositories[0].Path
				make(t, worktree, filepath.Join(worktree, tc.nested))
				if err := archiveDisposableFiles(s.Repositories[0]); err == nil {
					t.Fatal("deletion would discard a repository inside disposable data")
				}
				s = archiveFullTreeForTest(t, s.ID)
				if l := AssessLifecycle(s, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() {
					t.Fatalf("lifecycle = %+v, want deletion blocked", l)
				}
				if _, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil {
					t.Fatal("deletion discarded a nested repository")
				}
			})
		}
	}
}

func TestBatchedIgnoreCheckStillFindsUnrecognizedDataAmongOutputs(t *testing.T) {
	files := map[string]string{"pkg049/secret/key": "secret\n", "notes dir/secret/key": "secret\n"}
	for i := range 100 {
		files[filepath.Join("pkg"+string(rune('0'+i/10))+string(rune('0'+i%10)), "dist", "x")] = "x\n"
	}
	for _, unrecognized := range []string{"pkg049/secret", "notes dir/secret"} {
		t.Run(unrecognized, func(t *testing.T) {
			only := map[string]string{}
			for path, body := range files {
				if !strings.Contains(path, "secret") || strings.HasPrefix(path, unrecognized+"/") {
					only[path] = body
				}
			}
			s := ignoredDataFixture(t, "batched", "dist/\nsecret/\n", nil, only)
			err := archiveDisposableFiles(s.Repositories[0])
			if err == nil || !strings.Contains(err.Error(), unrecognized) {
				t.Fatalf("deletion check = %v, want %s reported", err, unrecognized)
			}
		})
	}
}

func TestReclaimKeepsOutputInsideANestedRepositoryAboveIt(t *testing.T) {
	s := ignoredDataFixture(t, "vendored", "vendor/\n", nil, map[string]string{"vendor/dist/app.js": "committed\n"})
	worktree := s.Repositories[0].Path
	vendor := filepath.Join(worktree, "vendor")
	mustGit(t, vendor, "init", "-q")
	mustGit(t, vendor, "add", "dist/app.js")
	mustGit(t, vendor, "commit", "-q", "-m", "vendored build")
	writeFile(t, filepath.Join(vendor, "dist", "app.js"), "uncommitted edit\n")
	dist, junk := filepath.Join(vendor, "dist"), filepath.Join(vendor, ".tmp")
	writeTree(t, filepath.Join(junk, "notes.md"), "draft\n")
	mustGit(t, vendor, "add", "-f", ".tmp/notes.md")
	past := time.Now().Add(-2 * time.Hour)
	for _, dir := range []string{dist, junk} {
		_ = filepath.Walk(dir, func(path string, _ os.FileInfo, _ error) error { return os.Chtimes(path, past, past) })
	}

	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range report.Items {
		if pathInside(item.Path, vendor) || item.Path == vendor {
			t.Fatalf("reclaim offers %s inside a nested repository", item.Path)
		}
	}
	items, err := JunkItems(time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if pathInside(item.Path, vendor) {
			t.Fatalf("junk removal offers %s inside a nested repository", item.Path)
		}
	}
	for _, item := range []Reclaimable{
		{SessionID: s.ID, Kind: ReclaimBuildOutput, Path: dist, repo: s.Repositories[0]},
		{SessionID: s.ID, Kind: ReclaimJunk, Path: junk, repo: s.Repositories[0]},
	} {
		if err := Reclaim(item); err == nil {
			t.Fatalf("reclaim removed %s inside a nested repository", item.Path)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dist, "app.js")); err != nil || string(got) != "uncommitted edit\n" {
		t.Fatalf("tracked work lost: %q %v", got, err)
	}
}
