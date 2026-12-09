package env

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSessionDiscoveryRefreshesWritableIndex(t *testing.T) {
	home := filepath.Join(t.TempDir(), "xwing-home")
	t.Setenv("XWING_HOME", home)
	first := initDiscoveryRepo(t, "first")
	second := initDiscoveryRepo(t, "second")
	session := saveDiscoverySession(t, "0000000000000001", 1, first)

	matches, err := ListSessions(first)
	if err != nil || len(matches) != 1 || matches[0].ID != session.ID {
		t.Fatalf("first discovery = %+v, %v", matches, err)
	}
	indexInfo, err := os.Stat(sessionDiscoveryIndexPath())
	if err != nil {
		t.Fatalf("writable discovery did not create index: %v", err)
	}
	if indexInfo.Mode().Perm() != 0o600 {
		t.Fatalf("index mode = %o, want 600", indexInfo.Mode().Perm())
	}

	session.Repositories = append(session.Repositories, discoveryRepository(second))
	session.UpdatedAt = time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano)
	if err := saveSession(session); err != nil {
		t.Fatal(err)
	}
	matches, err = ListSessions(second)
	if err != nil || len(matches) != 1 || len(matches[0].Repositories) != 2 {
		t.Fatalf("discovery after manifest change = %+v, %v", matches, err)
	}
}

func TestSessionDiscoveryUsesValidIndexWithoutRefresh(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo := initDiscoveryRepo(t, "repo")
	session := saveDiscoverySession(t, "0000000000000002", 2, repo)
	if _, err := ListSessions(repo); err != nil {
		t.Fatal(err)
	}

	sessions, err := discoverSessions(
		func() error { return errors.New("valid index tried to migrate") },
		func() (func(), error) { return nil, errors.New("valid index tried to lock") },
	)
	if err != nil || len(sessions) != 1 || sessions[0].ID != session.ID {
		t.Fatalf("cached discovery = %+v, %v", sessions, err)
	}
}

func TestExplicitMigrationDoesNotTrustModernDiscoveryCache(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	modern := initDiscoveryRepo(t, "modern")
	saveDiscoverySession(t, "0000000000000009", 9, modern)
	if _, err := ListSessions(modern); err != nil {
		t.Fatal(err)
	}
	if _, valid := readValidSessionDiscoveryIndex(); !valid {
		t.Fatal("modern discovery did not create a valid cache")
	}

	legacySource := initDiscoveryRepo(t, "legacy-source")
	mustGit(t, legacySource, "config", "user.email", "t@example.com")
	mustGit(t, legacySource, "config", "user.name", "Tester")
	mustGit(t, legacySource, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(legacySource, "README.md"), "legacy\n")
	mustGit(t, legacySource, "add", "README.md")
	mustGit(t, legacySource, "commit", "-m", "initial")
	const branch = "legacy-after-cache"
	legacyPath := SlotPath(filepath.Base(legacySource), branch)
	if err := os.MkdirAll(filepath.Dir(legacyPath), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, legacySource, "worktree", "add", "-b", branch, legacyPath, "main")

	if _, err := MigrateStorage(false); err != nil {
		t.Fatal(err)
	}
	sessions, err := ListSessions("")
	if err != nil {
		t.Fatal(err)
	}
	for _, session := range sessions {
		if session.Name == branch && len(session.Repositories) == 1 && samePath(session.Repositories[0].Path, legacyPath) {
			return
		}
	}
	t.Fatalf("explicit migration omitted new legacy worktree %s: %+v", legacyPath, sessions)
}

func TestSessionDiscoveryFallsBackWhenRefreshIsReadOnly(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo := initDiscoveryRepo(t, "repo")
	session := saveDiscoverySession(t, "0000000000000003", 3, repo)
	denied := &os.PathError{Op: "mkdir", Path: filepath.Join(Home(), "locks", "sessions.index"), Err: syscall.EPERM}

	sessions, err := discoverSessions(
		func() error { return denied },
		func() (func(), error) { t.Fatal("read-only migration must fall back before locking"); return nil, nil },
	)
	if err != nil || len(sessions) != 1 || sessions[0].ID != session.ID {
		t.Fatalf("read-only discovery = %+v, %v", sessions, err)
	}
	if _, err := os.Stat(sessionDiscoveryIndexPath()); !os.IsNotExist(err) {
		t.Fatalf("read-only fallback unexpectedly wrote index: %v", err)
	}
}

func TestSessionDiscoveryFallsBackWhenIndexLockIsReadOnly(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo := initDiscoveryRepo(t, "repo")
	session := saveDiscoverySession(t, "0000000000000008", 8, repo)
	denied := &os.PathError{Op: "mkdir", Path: filepath.Join(Home(), "locks", "sessions.index"), Err: syscall.EPERM}

	sessions, err := discoverSessions(
		func() error { return nil },
		func() (func(), error) { return nil, denied },
	)
	if err != nil || len(sessions) != 1 || sessions[0].ID != session.ID {
		t.Fatalf("read-only lock discovery = %+v, %v", sessions, err)
	}
	if _, err := os.Stat(sessionDiscoveryIndexPath()); !os.IsNotExist(err) {
		t.Fatalf("read-only lock fallback unexpectedly wrote index: %v", err)
	}
}

func TestSessionDiscoveryFindsCurrentAndMultiRepositorySessions(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	first := initDiscoveryRepo(t, "first")
	second := initDiscoveryRepo(t, "second")
	shared := saveDiscoverySession(t, "0000000000000004", 4, first, second)
	other := saveDiscoverySession(t, "0000000000000005", 5, second)

	t.Chdir(first)
	matches, err := ListSessions(".")
	if err != nil || len(matches) != 1 || matches[0].ID != shared.ID {
		t.Fatalf("current-repository discovery = %+v, %v", matches, err)
	}
	matches, err = ListSessions(second)
	if err != nil || len(matches) != 2 || matches[0].ID != shared.ID || matches[1].ID != other.ID {
		t.Fatalf("multi-repository discovery = %+v, %v", matches, err)
	}
}

func TestSessionDiscoveryDropsStaleIndexEntry(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo := initDiscoveryRepo(t, "repo")
	session := saveDiscoverySession(t, "0000000000000006", 6, repo)
	if matches, err := ListSessions(repo); err != nil || len(matches) != 1 {
		t.Fatalf("seed discovery = %+v, %v", matches, err)
	}
	if err := os.RemoveAll(SessionPath(session.ID)); err != nil {
		t.Fatal(err)
	}

	matches, err := ListSessions(repo)
	if err != nil || len(matches) != 0 {
		t.Fatalf("stale index discovery = %+v, %v", matches, err)
	}
}

func TestSessionDiscoveryReportsCorruptMetadata(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo := initDiscoveryRepo(t, "repo")
	session := saveDiscoverySession(t, "0000000000000007", 7, repo)
	if _, err := ListSessions(repo); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(session.ID), []byte("repositories: [\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	matches, err := ListSessions(repo)
	if err == nil || len(matches) != 0 || !strings.Contains(err.Error(), "read session") {
		t.Fatalf("corrupt discovery = %+v, %v", matches, err)
	}
}

func initDiscoveryRepo(t *testing.T, name string) string {
	t.Helper()
	repo := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo, "init", "-b", "main")
	return repo
}

func saveDiscoverySession(t *testing.T, id string, number int, repos ...string) Session {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	session := Session{
		Version: sessionSchemaVersion, ID: id, Number: number, Name: "session-" + id,
		CreatedAt: now, UpdatedAt: now, Freshness: FreshnessOff, Published: PublishedDeny,
	}
	for _, repo := range repos {
		session.Repositories = append(session.Repositories, discoveryRepository(repo))
	}
	if err := saveSession(session); err != nil {
		t.Fatal(err)
	}
	return session
}

func discoveryRepository(source string) RepositoryState {
	return RepositoryState{Name: filepath.Base(source), Source: source, Path: source, State: "ready", Branch: "main", Base: "main"}
}
