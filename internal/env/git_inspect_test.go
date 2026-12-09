package env

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParsePorcelainStatus(t *testing.T) {
	t.Run("branch with upstream and ahead-behind", func(t *testing.T) {
		raw := strings.Join([]string{
			"# branch.oid 0123456789abcdef0123456789abcdef01234567",
			"# branch.head feat/perf",
			"# branch.upstream origin/feat/perf",
			"# branch.ab +3 -2",
			"1 .M N... 100644 100644 100644 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb file.go",
		}, "\n")
		st := parsePorcelainStatus(raw)
		if st.headOID != "0123456789abcdef0123456789abcdef01234567" || st.branch != "feat/perf" || st.detached {
			t.Fatalf("unexpected head/branch: %+v", st)
		}
		if st.upstream != "origin/feat/perf" || !st.hasAB || st.ahead != 3 || st.behind != 2 || !st.dirty {
			t.Fatalf("unexpected upstream/ab/dirty: %+v", st)
		}
	})

	t.Run("clean detached head", func(t *testing.T) {
		raw := strings.Join([]string{
			"# branch.oid fedcba9876543210fedcba9876543210fedcba98",
			"# branch.head (detached)",
		}, "\n")
		st := parsePorcelainStatus(raw)
		if !st.detached || st.branch != "" || st.dirty || st.hasAB {
			t.Fatalf("unexpected detached status: %+v", st)
		}
	})

	t.Run("initial unborn branch with untracked file", func(t *testing.T) {
		raw := strings.Join([]string{
			"# branch.oid (initial)",
			"# branch.head main",
			"? scratch.txt",
		}, "\n")
		st := parsePorcelainStatus(raw)
		if st.headOID != "" || st.branch != "main" || !st.dirty {
			t.Fatalf("unexpected initial status: %+v", st)
		}
	})
}

func TestDirectGitReadersMatchGitOnLoosePackedAndDetachedRefs(t *testing.T) {
	source := setupRepo(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	mustGit(t, filepath.Dir(remote), "init", "--bare", remote)
	mustGit(t, source, "remote", "add", "origin", remote)
	mustGit(t, source, "push", "-u", "origin", "main")

	res, err := Create(source, "feat/direct", "")
	if err != nil {
		t.Fatal(err)
	}
	wantHead := mustGit(t, res.Path, "rev-parse", "HEAD")
	if got, ok := readHeadOID(res.Path); !ok || got != wantHead {
		t.Fatalf("readHeadOID loose = (%q, %v), want %q", got, ok, wantHead)
	}
	if got := shortHead(res.Path); got != wantHead[:7] {
		t.Fatalf("shortHead = %q, want %q", got, wantHead[:7])
	}
	if got, ok := readRefOID(res.Path, "origin/main"); !ok || got != wantHead {
		t.Fatalf("readRefOID origin/main = (%q, %v), want %q", got, ok, wantHead)
	}
	if pub, ok := readBranchPublished(res.Path, "feat/direct"); !ok || pub {
		t.Fatalf("readBranchPublished unpublished = (%v, %v), want (false, true)", pub, ok)
	}

	mustGit(t, res.Path, "push", "origin", "feat/direct")
	if pub, ok := readBranchPublished(res.Path, "feat/direct"); !ok || !pub {
		t.Fatalf("readBranchPublished loose remote = (%v, %v), want (true, true)", pub, ok)
	}

	mustGit(t, source, "pack-refs", "--all", "--prune")
	if got, ok := readHeadOID(res.Path); !ok || got != wantHead {
		t.Fatalf("readHeadOID packed = (%q, %v), want %q", got, ok, wantHead)
	}
	if got, ok := readRefOID(res.Path, "origin/main"); !ok || got != wantHead {
		t.Fatalf("readRefOID packed origin/main = (%q, %v), want %q", got, ok, wantHead)
	}
	if pub, ok := readBranchPublished(res.Path, "feat/direct"); !ok || !pub {
		t.Fatalf("readBranchPublished packed remote = (%v, %v), want (true, true)", pub, ok)
	}

	mustGit(t, res.Path, "checkout", "--detach", "HEAD")
	if got, ok := readHeadOID(res.Path); !ok || got != wantHead {
		t.Fatalf("readHeadOID detached = (%q, %v), want %q", got, ok, wantHead)
	}
	if got := shortHead(filepath.Join(t.TempDir(), "missing")); got != "" {
		t.Fatalf("shortHead missing = %q, want empty", got)
	}

	malformed := t.TempDir()
	writeFile(t, filepath.Join(malformed, ".git"), "gitdir:\n")
	if _, ok := GitDir(malformed); ok {
		t.Fatal("GitDir accepted empty gitdir pointer")
	}
	orphaned := t.TempDir()
	writeFile(t, filepath.Join(orphaned, ".git"), "gitdir: "+filepath.Join(t.TempDir(), "gone")+"\n")
	if _, ok := GitDir(orphaned); ok {
		t.Fatal("GitDir accepted nonexistent gitdir pointer")
	}
}

func TestInspectRepositoryPrunedUpstreamIsNotPublished(t *testing.T) {
	source := setupRepo(t)
	remote := filepath.Join(t.TempDir(), "origin.git")
	mustGit(t, filepath.Dir(remote), "init", "--bare", remote)
	mustGit(t, source, "remote", "add", "origin", remote)
	mustGit(t, source, "push", "-u", "origin", "main")

	res, err := Create(source, "feat/pruned", "")
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, res.Path, "push", "-u", "origin", "feat/pruned")
	mustGit(t, res.Path, "push", "origin", "--delete", "feat/pruned")
	mustGit(t, source, "fetch", "--prune", "origin")

	repo := inspectRepository(RepositoryState{Name: res.Repo, Source: source, Path: res.Path, Branch: res.Branch, Base: "main", RemoteBase: "origin/main"})
	if repo.Published {
		t.Fatal("deleted/pruned upstream was still classified as Published=true")
	}
}

func TestStatusSessionParallelMultiRepoPreservesOrderAndState(t *testing.T) {
	home := filepath.Join(t.TempDir(), "xwing-home")
	t.Setenv("XWING_HOME", home)
	s, _, err := CreateSession("multi-status", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	var sources []string
	for i := range 3 {
		repo := filepath.Join(t.TempDir(), fmt.Sprintf("repo-%d", i))
		if err := os.MkdirAll(repo, 0o755); err != nil {
			t.Fatal(err)
		}
		mustGit(t, repo, "init", "-b", "main")
		mustGit(t, repo, "config", "user.email", "t@example.com")
		mustGit(t, repo, "config", "user.name", "Tester")
		mustGit(t, repo, "config", "commit.gpgsign", "false")
		writeFile(t, filepath.Join(repo, "README.md"), "init\n")
		mustGit(t, repo, "add", "README.md")
		mustGit(t, repo, "commit", "-m", "init")
		sources = append(sources, repo)
		if _, _, err := AddRepository(s.ID, repo, "feat-multi", ""); err != nil {
			t.Fatal(err)
		}
	}

	loaded, err := InspectSession("id:" + s.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(loaded.Repositories[0].Path, "ahead.txt"), "ahead\n")
	mustGit(t, loaded.Repositories[0].Path, "add", "ahead.txt")
	mustGit(t, loaded.Repositories[0].Path, "commit", "-m", "ahead")
	writeFile(t, filepath.Join(loaded.Repositories[1].Path, "dirty.txt"), "dirty\n")
	writeFile(t, filepath.Join(sources[2], "base.txt"), "base\n")
	mustGit(t, sources[2], "add", "base.txt")
	mustGit(t, sources[2], "commit", "-m", "base advance")

	status, err := StatusSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(status.Repositories) != 3 {
		t.Fatalf("repos = %d, want 3", len(status.Repositories))
	}
	if status.Repositories[0].Name != "repo-0" || status.Repositories[0].Ahead != 1 || status.Repositories[0].Behind != 0 || status.Repositories[0].Dirty {
		t.Fatalf("repo-0 = %+v", status.Repositories[0])
	}
	if status.Repositories[1].Name != "repo-1" || status.Repositories[1].Ahead != 0 || status.Repositories[1].Behind != 0 || !status.Repositories[1].Dirty {
		t.Fatalf("repo-1 = %+v", status.Repositories[1])
	}
	if status.Repositories[2].Name != "repo-2" || status.Repositories[2].Ahead != 0 || status.Repositories[2].Behind != 1 || status.Repositories[2].Dirty {
		t.Fatalf("repo-2 = %+v", status.Repositories[2])
	}
}

func TestReadPathsDoNotMigrateLegacyWorktrees(t *testing.T) {
	repo := setupRepo(t)
	legacyPath := SlotPath(filepath.Base(repo), "legacy-unmigrated")
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "worktree", "add", "-b", "legacy-unmigrated", legacyPath, "main")

	if sessions, err := ListSessions(""); err != nil || len(sessions) != 0 {
		t.Fatalf("ListSessions(\"\") migrated legacy worktree: %+v, %v", sessions, err)
	}
	if sessions, err := ListSessions(repo); err != nil || len(sessions) != 0 {
		t.Fatalf("ListSessions(repo) migrated legacy worktree: %+v, %v", sessions, err)
	}
	if entries, err := List(); err != nil || len(entries) != 0 {
		t.Fatalf("List() migrated legacy worktree: %+v, %v", entries, err)
	}
	if _, err := LookupSession("legacy-unmigrated"); err == nil {
		t.Fatal("LookupSession unexpectedly migrated legacy worktree")
	}
	if _, err := os.Stat(SessionsRoot()); !os.IsNotExist(err) {
		t.Fatalf("read paths created envs root: %v", err)
	}
}

func BenchmarkStatusSessionMultiRepo(b *testing.B) {
	home := filepath.Join(b.TempDir(), "xwing-home")
	b.Setenv("XWING_HOME", home)
	s, _, err := CreateSession("bench-multi", "", FreshnessOff, PublishedDeny)
	if err != nil {
		b.Fatal(err)
	}
	for i := range 3 {
		repo := filepath.Join(b.TempDir(), fmt.Sprintf("bench-repo-%d", i))
		if err := os.MkdirAll(repo, 0o755); err != nil {
			b.Fatal(err)
		}
		if _, err := git(repo, "init", "-b", "main"); err != nil {
			b.Fatal(err)
		}
		_, _ = git(repo, "config", "user.email", "t@example.com")
		_, _ = git(repo, "config", "user.name", "Tester")
		_, _ = git(repo, "config", "commit.gpgsign", "false")
		if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("bench\n"), 0o644); err != nil {
			b.Fatal(err)
		}
		if _, err := git(repo, "add", "README.md"); err != nil {
			b.Fatal(err)
		}
		if _, err := git(repo, "commit", "-m", "init"); err != nil {
			b.Fatal(err)
		}
		if _, _, err := AddRepository(s.ID, repo, "bench-branch", ""); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for range b.N {
		if _, err := StatusSession("id:" + s.ID); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkListAndInspectAllSessions(b *testing.B) {
	home := filepath.Join(b.TempDir(), "xwing-home")
	b.Setenv("XWING_HOME", home)
	repo := filepath.Join(b.TempDir(), "bench-repo")
	if err := os.MkdirAll(repo, 0o755); err != nil {
		b.Fatal(err)
	}
	if _, err := git(repo, "init", "-b", "main"); err != nil {
		b.Fatal(err)
	}
	_, _ = git(repo, "config", "user.email", "t@example.com")
	_, _ = git(repo, "config", "user.name", "Tester")
	_, _ = git(repo, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("bench\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	_, _ = git(repo, "add", "README.md")
	_, _ = git(repo, "commit", "-m", "init")
	for i := range 10 {
		s, _, err := CreateSession(fmt.Sprintf("bench-env-%02d", i), "", FreshnessOff, PublishedDeny)
		if err != nil {
			b.Fatal(err)
		}
		if _, _, err := AddRepository(s.ID, repo, fmt.Sprintf("bench-branch-%02d", i), ""); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("List", func(b *testing.B) {
		for range b.N {
			entries, err := List()
			if err != nil || len(entries) != 10 {
				b.Fatalf("List = %d, %v", len(entries), err)
			}
		}
	})
	b.Run("InspectAllSessions", func(b *testing.B) {
		for range b.N {
			active, _, err := InspectAllSessions()
			if err != nil || len(active) != 10 {
				b.Fatalf("InspectAllSessions = %d, %v", len(active), err)
			}
		}
	})
	b.Run("LastActivity", func(b *testing.B) {
		sessions, _ := InspectSessions()
		target := sessions[0]
		b.ResetTimer()
		for range b.N {
			_ = LastActivity(target)
		}
	})
}
