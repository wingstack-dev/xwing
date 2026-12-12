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
