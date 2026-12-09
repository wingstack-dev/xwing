package env

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupRemoteRepo(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "remote.git")
	repo := filepath.Join(root, "repo")
	mustGit(t, root, "init", "--bare", remote)
	mustGit(t, root, "clone", remote, repo)
	mustGit(t, repo, "checkout", "-b", "main")
	mustGit(t, repo, "config", "user.email", "t@example.com")
	mustGit(t, repo, "config", "user.name", "Tester")
	mustGit(t, repo, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(repo, "README.md"), "initial\n")
	mustGit(t, repo, "add", "README.md")
	mustGit(t, repo, "commit", "-m", "initial")
	mustGit(t, repo, "push", "-u", "origin", "main")
	mustGit(t, remote, "symbolic-ref", "HEAD", "refs/heads/main")
	mustGit(t, repo, "fetch", "origin")
	return repo, remote
}

func advanceRemote(t *testing.T, remote, filename string) string {
	t.Helper()
	clone := filepath.Join(t.TempDir(), "writer")
	mustGit(t, filepath.Dir(clone), "clone", remote, clone)
	mustGit(t, clone, "config", "user.email", "t@example.com")
	mustGit(t, clone, "config", "user.name", "Writer")
	mustGit(t, clone, "config", "commit.gpgsign", "false")
	writeFile(t, filepath.Join(clone, filename), "remote\n")
	mustGit(t, clone, "add", filename)
	mustGit(t, clone, "commit", "-m", "remote advance")
	mustGit(t, clone, "push", "origin", "main")
	return mustGit(t, clone, "rev-parse", "HEAD")
}

func TestSessionStartsEmptyAndContainsSeveralRepositories(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	first, _ := setupRemoteRepo(t)
	second, _ := setupRemoteRepo(t)

	session, created, err := CreateSession("research", "", FreshnessFetch, PublishedDeny)
	if err != nil || !created {
		t.Fatalf("CreateSession: created=%v err=%v", created, err)
	}
	if len(session.Repositories) != 0 {
		t.Fatalf("new session has repositories: %+v", session.Repositories)
	}
	if filepath.Base(SessionPath(session.ID)) != strconv.Itoa(session.Number) || session.ID == session.Name {
		t.Fatalf("identity should be independent of name: %+v", session)
	}
	if _, _, err := AddRepository(session.ID, first, "research-first", ""); err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepository(session.ID, second, "research-second", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Repositories) != 2 {
		t.Fatalf("repositories = %d, want 2", len(session.Repositories))
	}
	for _, repo := range []string{first, second, session.Repositories[0].Path, session.Repositories[1].Path} {
		matches, err := ListSessions(repo)
		if err != nil || len(matches) != 1 || matches[0].ID != session.ID {
			t.Fatalf("ListSessions(%s) = %+v, %v", repo, matches, err)
		}
	}
}

func TestEnsureExchangeRootRefusesSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, ".exchange")); err != nil {
		t.Fatal(err)
	}
	if err := ensureExchangeRoot(root); err == nil || !strings.Contains(err.Error(), "real directory") {
		t.Fatalf("ensureExchangeRoot with symlink = %v", err)
	}
}

func TestArchiveRestorePreservesSessionExchangeBytes(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	session, created, err := CreateSession("durable-handoff", "", FreshnessFetch, PublishedDeny)
	if err != nil || !created {
		t.Fatalf("CreateSession: created=%v err=%v", created, err)
	}

	fixtures := map[string][]byte{
		filepath.Join("envelopes", "handoff.json"): []byte("{\"version\":\"xwing.handoff/v1\"}\n"),
		filepath.Join("receipts", "handoff.json"):  []byte("{\"version\":\"xwing.handoff-receipt/v1\"}\n"),
		filepath.Join("artifacts", "evidence.bin"): {0x00, 0x01, 0x7f, 0x80, 0xfe, 0xff},
	}
	exchange := SessionExchangePath(session.ID)
	for relative, want := range fixtures {
		path := filepath.Join(exchange, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, want, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	archived, err := ArchiveSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if archived.Status != "archived" || archived.Path != SessionPath(session.ID) {
		t.Fatalf("archived status=%q path=%q", archived.Status, archived.Path)
	}
	assertExchangeFixtures(t, filepath.Join(archived.Path, ".exchange"), fixtures)

	restored, err := RestoreSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Status != "ready" {
		t.Fatalf("restored status = %q", restored.Status)
	}
	assertExchangeFixtures(t, SessionExchangePath(session.ID), fixtures)
}

func TestArchiveRestoreCarriesRootEntries(t *testing.T) {
	s := remoteArchiveFixture(t, "root-data")
	activeRoot := SessionPath(s.ID)
	files := map[string]string{"standards.json": "standards\n", "tmp/payload": "scratch\n", ".state/check-home/data": "home\n", ".state/c2.done": "done\n"}
	for name, body := range files {
		writeTree(t, filepath.Join(activeRoot, name), body)
	}
	due := time.Now().Add(archiveWindow(t) + time.Hour)
	if l := AssessLifecycle(s, due); !l.Eligible() {
		t.Fatalf("root entries blocked archiving: %+v", l)
	}
	archived, err := AutoArchiveSession(s.ID, due)
	if err != nil {
		t.Fatal(err)
	}
	if archived.Path != activeRoot {
		t.Fatalf("in-place archived path = %q, want %q", archived.Path, activeRoot)
	}
	for name, want := range files {
		if data, err := os.ReadFile(filepath.Join(activeRoot, name)); err != nil || string(data) != want {
			t.Fatalf("archived %s: %q %v", name, data, err)
		}
	}
	if l := AssessLifecycle(archived, due.Add(AutoDeleteAfter)); l.Eligible() {
		t.Fatalf("root data allowed permanent deletion: %+v", l)
	}
	if _, err := RestoreSession(s.ID); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		if data, err := os.ReadFile(filepath.Join(activeRoot, name)); err != nil || string(data) != want {
			t.Fatalf("restored %s: %q %v", name, data, err)
		}
	}
}

func TestArchiveGuardsUndeclaredWorktrees(t *testing.T) {
	for _, name := range []string{"worktrees/stray", "worktrees/stray/data"} {
		t.Run(name, func(t *testing.T) {
			s := remoteArchiveFixture(t, "undeclared")
			path := filepath.Join(SessionPath(s.ID), name)
			writeTree(t, path, "keep\n")
			if l := AssessLifecycle(s, time.Now().Add(archiveWindow(t)+time.Hour)); l.Eligible() {
				t.Fatalf("undeclared container entry allowed archiving: %+v", l)
			}
			if _, err := ArchiveSession(s.ID); err == nil {
				t.Fatal("undeclared container entry archived")
			}
			if data, err := os.ReadFile(path); err != nil || string(data) != "keep\n" {
				t.Fatalf("undeclared data lost: %q %v", data, err)
			}
			if _, err := os.Stat(s.Repositories[0].Path); err != nil {
				t.Fatalf("worktree moved before preflight: %v", err)
			}
		})
	}
}

func TestArchiveRestoreCarriesRootSymlinkWithoutDeletingItsTarget(t *testing.T) {
	s := remoteArchiveFixture(t, "root-symlink")
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "notes"), "private\n")
	root := SessionPath(s.ID)
	if err := os.Symlink(outside, filepath.Join(root, ".next")); err != nil {
		t.Fatal(err)
	}
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if report, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil || report.Deleted {
		t.Fatalf("root symlink deletion = %v", err)
	}
	if _, err := os.Stat(archived.Path); err != nil {
		t.Fatalf("archive removed before root ownership check: %v", err)
	}
	if _, err := RestoreSession(s.ID); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(root, ".next")); err != nil || target != outside {
		t.Fatalf("restored symlink = %q %v", target, err)
	}
	if data, err := os.ReadFile(filepath.Join(outside, "notes")); err != nil || string(data) != "private\n" {
		t.Fatalf("symlink target lost: %q %v", data, err)
	}
}

func TestArchiveGuardsRootWorktreeNameCollision(t *testing.T) {
	s := remoteArchiveFixture(t, "root-collision")
	root := SessionPath(s.ID)
	repo := &s.Repositories[0]
	name := filepath.Base(repo.Path)
	nested := filepath.Join(root, "worktrees", name)
	if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
		t.Fatal(err)
	}
	mustGit(t, repo.Source, "worktree", "move", repo.Path, nested)
	repo.Path = nested
	if err := writeSessionManifest(s, root); err != nil {
		t.Fatal(err)
	}
	conflict := filepath.Join(root, name, "data")
	writeTree(t, conflict, "keep\n")
	if l := AssessLifecycle(s, time.Now().Add(archiveWindow(t)+time.Hour)); l.Eligible() {
		t.Fatalf("root name collision allowed archiving: %+v", l)
	}
	if _, err := ArchiveSession(s.ID); err == nil || !strings.Contains(err.Error(), "conflicts with archived worktree") {
		t.Fatalf("archive collision = %v", err)
	}
	if data, err := os.ReadFile(conflict); err != nil || string(data) != "keep\n" {
		t.Fatalf("root data lost: %q %v", data, err)
	}
	if _, err := os.Stat(nested); err != nil {
		t.Fatalf("worktree moved before collision check: %v", err)
	}
}

func TestArchiveGuardsLegacyStateNameCollision(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	root := filepath.Join(Home(), "sessions", "legacy-state")
	worktree := filepath.Join(root, "repo")
	state := filepath.Join(root, "state", "slot")
	mustGit(t, source, "worktree", "add", "-b", "legacy-state", worktree, "main")
	if err := os.MkdirAll(state, 0o755); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Format(time.RFC3339)
	s := Session{
		Version: 1, ID: "legacy-state", Name: "legacy-state", Status: "ready", Path: root,
		CreatedAt: now, UpdatedAt: now, LastEnteredAt: now,
		Repositories: []RepositoryState{{Name: "repo", Source: source, Path: worktree, State: state, Branch: "legacy-state", Base: "main"}},
	}
	if err := writeSessionManifest(s, root); err != nil {
		t.Fatal(err)
	}
	conflict := filepath.Join(root, ".state", "slot", "data")
	writeTree(t, conflict, "keep\n")
	if _, err := ArchiveSession(s.ID); err == nil || !strings.Contains(err.Error(), "conflicts with archived repository state") {
		t.Fatalf("archive state collision = %v", err)
	}
	if data, err := os.ReadFile(conflict); err != nil || string(data) != "keep\n" {
		t.Fatalf("state extra lost: %q %v", data, err)
	}
	for _, path := range []string{state, worktree} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("%s moved before collision check: %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Join(SessionPath(s.ID), archiveSnapshotsDir)); !os.IsNotExist(err) {
		t.Fatalf("archive snapshots created before collision check: %v", err)
	}
}

func TestRestoreRollsBackOnOccupiedWorktreePath(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	s := remoteArchiveFixture(t, "restore-worktree")
	root := SessionPath(s.ID)
	files := map[string]string{"standards.json": "standards\n", "tmp/payload": "scratch\n", ".exchange/payload": "exchange\n", ".state/check-home/data": "home\n", ".state/c2.done": "done\n"}
	state, err := filepath.Rel(root, s.Repositories[0].State)
	if err != nil {
		t.Fatal(err)
	}
	files[filepath.Join(state, "payload")] = "repository state\n"
	files[filepath.Join(generatedStateDir, "payload")] = "generated state\n"
	for name, body := range files {
		writeTree(t, filepath.Join(root, name), body)
	}
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !archived.Repositories[0].ArchiveSnapshot {
		t.Fatal("expected snapshotted archive")
	}
	manifest, err := os.ReadFile(filepath.Join(root, ".xwing"))
	if err != nil {
		t.Fatal(err)
	}
	blocker := filepath.Join(s.Repositories[0].Path, "local.txt")
	writeTree(t, blocker, "local\n")
	if _, err := RestoreSession(s.ID); err == nil {
		t.Fatal("occupied restore accepted")
	}
	if data, err := os.ReadFile(filepath.Join(root, ".xwing")); err != nil || string(data) != string(manifest) {
		t.Fatalf("archive manifest changed: %q %v", data, err)
	}
	for name, want := range files {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Fatalf("rollback lost %s: %q %v", name, data, err)
		}
	}
	if data, err := os.ReadFile(blocker); err != nil || string(data) != "local\n" {
		t.Fatalf("occupied root data changed: %q %v", data, err)
	}
	if err := os.RemoveAll(s.Repositories[0].Path); err != nil {
		t.Fatal(err)
	}
	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatalf("restore retry: %v", err)
	}
	for name, want := range files {
		if data, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(data) != want {
			t.Fatalf("restored %s: %q %v", name, data, err)
		}
	}
	if restored.Repositories[0].Path != s.Repositories[0].Path {
		t.Fatalf("restored worktree path = %s, want %s", restored.Repositories[0].Path, s.Repositories[0].Path)
	}
	mustGit(t, restored.Repositories[0].Path, "status", "--porcelain")
}

func assertExchangeFixtures(t *testing.T, root string, fixtures map[string][]byte) {
	t.Helper()
	info, err := os.Lstat(root)
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Fatalf("exchange mode = %v, want private directory", info.Mode())
	}
	for relative, want := range fixtures {
		path := filepath.Join(root, relative)
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Fatalf("%s bytes = %v, want %v", relative, got, want)
		}
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %v, want private regular file", relative, info.Mode())
		}
	}
}

func TestCreateSessionReuseSerializesWithRepositoryAddition(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("shared", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}

	fetchHeld := make(chan struct{})
	releaseFetch := make(chan struct{})
	fetchDone := make(chan error, 1)
	go func() {
		fetchDone <- withFetchLock(repo, func() error {
			close(fetchHeld)
			<-releaseFetch
			return nil
		})
	}()
	<-fetchHeld

	addDone := make(chan error, 1)
	go func() {
		_, _, addErr := AddRepository(session.ID, repo, "shared-work", "")
		addDone <- addErr
	}()
	lockPath := filepath.Join(Home(), "locks", "session-"+session.ID)
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, statErr := os.Stat(lockPath); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			close(releaseFetch)
			t.Fatal("repository addition never acquired the session lock")
		}
		time.Sleep(10 * time.Millisecond)
	}

	type reuseResult struct {
		session Session
		err     error
	}
	reuseDone := make(chan reuseResult, 1)
	go func() {
		reused, _, reuseErr := CreateSession("shared", "", FreshnessRebase, PublishedAllow)
		reuseDone <- reuseResult{session: reused, err: reuseErr}
	}()

	var early *reuseResult
	select {
	case result := <-reuseDone:
		early = &result
	case <-time.After(150 * time.Millisecond):
	}
	close(releaseFetch)
	if err := <-fetchDone; err != nil {
		t.Fatalf("release held fetch lock: %v", err)
	}
	if err := <-addDone; err != nil {
		t.Fatalf("AddRepository: %v", err)
	}
	var reused reuseResult
	if early != nil {
		reused = *early
	} else {
		reused = <-reuseDone
	}
	if reused.err != nil {
		t.Fatalf("CreateSession reuse: %v", reused.err)
	}
	if early != nil {
		t.Fatal("CreateSession reuse bypassed the held per-session manifest lock")
	}

	final, err := FindSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(final.Repositories) != 1 || !samePath(final.Repositories[0].Source, repo) {
		t.Fatalf("repository membership was lost: %+v", final.Repositories)
	}
	if final.Freshness != FreshnessRebase || final.Published != PublishedAllow {
		t.Fatalf("reuse policy was lost: freshness=%q published=%q", final.Freshness, final.Published)
	}
}

func TestRemoveByIDRejectsSameRepoAndBranchAmbiguity(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	first, _ := setupRemoteRepo(t)
	second, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("shared", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, firstResult, err := AddRepository(session.ID, first, "shared-work", "")
	if err != nil {
		t.Fatal(err)
	}
	_, secondResult, err := AddRepository(session.ID, second, "shared-work", "")
	if err != nil {
		t.Fatal(err)
	}

	id := firstResult.Repo + "/" + firstResult.Branch
	_, err = Remove(id, false, false)
	if err == nil || !strings.Contains(err.Error(), "ambiguous") || !strings.Contains(err.Error(), firstResult.Path) || !strings.Contains(err.Error(), secondResult.Path) {
		t.Fatalf("Remove(%q) error = %v, want ambiguity naming both exact paths", id, err)
	}
	for _, path := range []string{firstResult.Path, secondResult.Path} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("ambiguous remove changed %s: %v", path, err)
		}
	}

	removed, err := Remove(secondResult.Path, false, false)
	if err != nil {
		t.Fatalf("Remove(exact path): %v", err)
	}
	if removed.Path != secondResult.Path {
		t.Fatalf("removed %q, want %q", removed.Path, secondResult.Path)
	}
	if _, err := os.Stat(firstResult.Path); err != nil {
		t.Fatalf("exact path removal changed sibling %s: %v", firstResult.Path, err)
	}
	if _, err := os.Stat(secondResult.Path); !os.IsNotExist(err) {
		t.Fatalf("exact path removal left target %s", secondResult.Path)
	}
}

func TestRemovePreservesSourcesWhenCandidateOwnershipCannotBeRead(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, _ := setupRemoteRepo(t)
	target, _, err := CreateSession("target", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	target, result, err := AddRepository(target.ID, repo, "target-work", "")
	if err != nil {
		t.Fatal(err)
	}
	broken, _, err := CreateSession("broken", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath(broken.ID), []byte("{not-json\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	removed, err := Remove(result.Path, false, false)
	if err == nil || !strings.Contains(err.Error(), "cannot determine environment ownership") {
		t.Fatalf("Remove error = %v, want visible ownership error", err)
	}
	if removed.Path != "" {
		t.Fatalf("refused removal returned a removed entry: %+v", removed)
	}
	if _, statErr := os.Stat(result.Path); statErr != nil {
		t.Fatalf("ownership failure changed the physical worktree: %v", statErr)
	}
	retained, loadErr := loadSession(target.ID)
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	if len(retained.Repositories) != 1 || !samePath(retained.Repositories[0].Path, result.Path) {
		t.Fatalf("target manifest unexpectedly lost membership: %+v", retained.Repositories)
	}
}

func TestResolveRepoCanonicalizesLinkedWorktreeToPrimaryCheckout(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo := setupRepo(t)
	linked := filepath.Join(t.TempDir(), "ticket-worktree")
	mustGit(t, repo, "worktree", "add", "-b", "ticket-work", linked, "main")
	resolved, name, err := ResolveRepo(linked)
	if err != nil {
		t.Fatal(err)
	}
	if !samePath(resolved, repo) || name != filepath.Base(repo) {
		t.Fatalf("ResolveRepo(%s) = %s, %s; want %s, %s", linked, resolved, name, repo, filepath.Base(repo))
	}
}

func TestTicketIsMetadataNotSessionIdentity(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	session, _, err := CreateSession("payment-refresh", "WORK-42", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if session.ID == session.Ticket || filepath.Base(SessionPath(session.ID)) == session.Ticket {
		t.Fatalf("ticket leaked into immutable identity: %+v", session)
	}
	byTicket, err := FindSession("WORK-42")
	if err != nil || byTicket.ID != session.ID {
		t.Fatalf("find by ticket = %+v, %v", byTicket, err)
	}
}

func TestCreateSessionKeepsNameAndTicketReferencesUnique(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	first, created, err := CreateSession("alpha", "BW-DUPE", FreshnessFetch, PublishedDeny)
	if err != nil || !created {
		t.Fatalf("create first: created=%v err=%v", created, err)
	}
	reused, created, err := CreateSession("alpha", "BW-DUPE", FreshnessFetch, PublishedDeny)
	if err != nil || created || reused.ID != first.ID {
		t.Fatalf("idempotent reuse = %+v created=%v err=%v", reused, created, err)
	}

	for _, tc := range []struct {
		name   string
		ticket string
		want   string
	}{
		{name: "beta", ticket: "BW-DUPE", want: "ticket"},
		{name: "BW-DUPE", want: "session name"},
		{name: "gamma", ticket: "alpha", want: "ticket"},
	} {
		if _, _, err := CreateSession(tc.name, tc.ticket, FreshnessFetch, PublishedDeny); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("CreateSession(%q, %q) error = %v, want %q", tc.name, tc.ticket, err, tc.want)
		}
	}
	for _, ref := range []string{"alpha", "BW-DUPE"} {
		found, err := FindSession(ref)
		if err != nil || found.ID != first.ID {
			t.Fatalf("FindSession(%q) = %+v, %v", ref, found, err)
		}
	}
}

func TestCreateSessionKeepsIDReferencesUnique(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	now := time.Now().UTC().Format(time.RFC3339)
	existing := Session{
		Version: sessionSchemaVersion, ID: "abcdef0123456789", Name: "owner", Ticket: "OWNER-1",
		CreatedAt: now, UpdatedAt: now, Freshness: FreshnessFetch, Published: PublishedDeny,
		Repositories: []RepositoryState{},
	}
	if err := saveSession(existing); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name   string
		ticket string
	}{
		{name: "abc"},
		{name: existing.ID},
		{name: "worker", ticket: "abcdef"},
		{name: "worker", ticket: existing.ID},
	} {
		if _, _, err := CreateSession(tc.name, tc.ticket, FreshnessFetch, PublishedDeny); err == nil || !strings.Contains(err.Error(), "session ID or prefix") {
			t.Fatalf("CreateSession(%q, %q) error = %v, want ID namespace collision", tc.name, tc.ticket, err)
		}
	}
	for _, ref := range []string{existing.ID, "abcdef", "owner", "OWNER-1"} {
		found, err := FindSession(ref)
		if err != nil || found.ID != existing.ID {
			t.Fatalf("FindSession(%q) = %+v, %v", ref, found, err)
		}
	}
}

func TestCreateSessionRetriesIDsClaimedByPublicReferences(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	now := time.Now().UTC().Format(time.RFC3339)
	existing := Session{
		Version: sessionSchemaVersion, ID: "fedcba9876543210", Name: "abc", Ticket: "def",
		CreatedAt: now, UpdatedAt: now, Freshness: FreshnessFetch, Published: PublishedDeny,
		Repositories: []RepositoryState{},
	}
	if err := saveSession(existing); err != nil {
		t.Fatal(err)
	}

	claimedByExistingName := "abc0000000000000"
	claimedByExistingTicket := "def0000000000000"
	unclaimed := "1234567890abcdef"
	candidates := []string{claimedByExistingName, claimedByExistingTicket, existing.ID, unclaimed}
	oldGenerator := generateSessionID
	generateSessionID = func() (string, error) {
		candidate := candidates[0]
		candidates = candidates[1:]
		return candidate, nil
	}
	t.Cleanup(func() { generateSessionID = oldGenerator })

	created, wasCreated, err := CreateSession("worker", "ghi", FreshnessFetch, PublishedDeny)
	if err != nil || !wasCreated {
		t.Fatalf("CreateSession = %+v, created=%v, err=%v", created, wasCreated, err)
	}
	if created.ID != unclaimed || len(candidates) != 0 {
		t.Fatalf("generated ID = %q, remaining candidates = %v", created.ID, candidates)
	}
	for _, ref := range []string{"abc", "def"} {
		found, err := FindSession(ref)
		if err != nil || found.ID != existing.ID {
			t.Fatalf("FindSession(%q) = %+v, %v", ref, found, err)
		}
	}
	for _, ref := range []string{"worker", "ghi", "1234"} {
		found, err := FindSession(ref)
		if err != nil || found.ID != created.ID {
			t.Fatalf("FindSession(%q) = %+v, %v", ref, found, err)
		}
	}
}

func TestFindSessionFailsClosedOnPersistedNamespaceCollision(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	now := time.Now().UTC().Format(time.RFC3339)
	for _, session := range []Session{
		{Version: sessionSchemaVersion, ID: "abcdef0123456789", Name: "owner", CreatedAt: now, UpdatedAt: now, Freshness: FreshnessFetch, Published: PublishedDeny},
		{Version: sessionSchemaVersion, ID: "1234567890abcdef", Name: "abcdef0123456789", CreatedAt: now, UpdatedAt: now, Freshness: FreshnessFetch, Published: PublishedDeny},
	} {
		if err := saveSession(session); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := FindSession("abcdef0123456789"); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("FindSession collision error = %v, want ambiguous", err)
	}
}

func TestImmutableSessionReferenceBypassesMutableNamespace(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	session, _, err := CreateSession("research", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	found, err := FindSession("id:" + session.ID)
	if err != nil || found.ID != session.ID {
		t.Fatalf("immutable lookup = %+v, %v", found, err)
	}
	link := filepath.Join(sessionIDsRoot(), session.ID)
	if target, err := os.Readlink(link); err != nil || !strings.Contains(target, filepath.Join("envs", strconv.Itoa(session.Number))) {
		t.Fatalf("id lookup link = %q, %v", target, err)
	}
}

func TestNewBranchUsesFreshRemoteDefaultTip(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, remote := setupRemoteRepo(t)
	remoteHead := advanceRemote(t, remote, "fresh.txt")
	session, _, err := CreateSession("fresh", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := AddRepository(session.ID, repo, "fresh-work", "main")
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, result.Path, "rev-parse", "HEAD"); got != remoteHead {
		t.Fatalf("branch head = %s, want freshly fetched %s", got, remoteHead)
	}
	if _, err := os.Stat(filepath.Join(result.Path, "fresh.txt")); err != nil {
		t.Fatalf("fresh remote file missing: %v", err)
	}
}

func commitLocal(t *testing.T, repo, filename string) string {
	t.Helper()
	writeFile(t, filepath.Join(repo, filename), "local\n")
	mustGit(t, repo, "add", filename)
	mustGit(t, repo, "commit", "-m", "local advance")
	return mustGit(t, repo, "rev-parse", "HEAD")
}

func TestNewBranchKeepsUnpushedLocalDefaultCommits(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, _ := setupRemoteRepo(t)
	localHead := commitLocal(t, repo, "unpushed.txt")
	session, _, err := CreateSession("ahead", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepository(session.ID, repo, "ahead-work", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, result.Path, "rev-parse", "HEAD"); got != localHead {
		t.Fatalf("branch head = %s, want local default tip %s", got, localHead)
	}
	if !strings.Contains(result.RefreshReason, "1 commit(s) not on origin/main") {
		t.Fatalf("refresh reason = %q, want the unpushed count", result.RefreshReason)
	}
	if got := session.Repositories[0]; got.RemoteBase != "origin/main" || got.Ahead != 1 || got.Behind != 0 {
		t.Fatalf("repository state = %+v, want origin/main base with one commit ahead", got)
	}
}

func TestNewBranchRefusesDivergedDefaultBranch(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, remote := setupRemoteRepo(t)
	localHead := commitLocal(t, repo, "unpushed.txt")
	remoteHead := advanceRemote(t, remote, "fresh.txt")
	session, _, err := CreateSession("diverged", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = AddRepository(session.ID, repo, "diverged-work", "")
	if err == nil || !strings.Contains(err.Error(), "have diverged") ||
		!strings.Contains(err.Error(), "--base origin/main") || !strings.Contains(err.Error(), "--base refs/heads/main") {
		t.Fatalf("diverged add error = %v, want a refusal naming both explicit bases", err)
	}
	if branchExists(repo, "diverged-work") {
		t.Fatal("refused add left its branch behind")
	}
	for name, tc := range map[string]struct{ base, want string }{
		"remote": {"origin/main", remoteHead},
		"local":  {"refs/heads/main", localHead},
	} {
		explicit, _, err := CreateSession("diverged-"+name, "", FreshnessFetch, PublishedDeny)
		if err != nil {
			t.Fatal(err)
		}
		_, result, err := AddRepository(explicit.ID, repo, "diverged-"+name, tc.base)
		if err != nil {
			t.Fatalf("explicit base %s: %v", tc.base, err)
		}
		if got := mustGit(t, result.Path, "rev-parse", "HEAD"); got != tc.want {
			t.Fatalf("explicit base %s head = %s, want %s", tc.base, got, tc.want)
		}
	}
}

func TestRefreshRebasesCleanAndSkipsDirtyWorktree(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, remote := setupRemoteRepo(t)
	session, _, err := CreateSession("rebase", "", FreshnessRebase, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := AddRepository(session.ID, repo, "rebase-work", "")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(result.Path, "feature.txt"), "feature\n")
	mustGit(t, result.Path, "add", "feature.txt")
	mustGit(t, result.Path, "commit", "-m", "feature")
	advanceRemote(t, remote, "clean-base.txt")

	session, err = RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.Repositories[0]; got.RefreshResult != "rebased" || got.Behind != 0 || got.Ahead != 1 {
		t.Fatalf("clean refresh = %+v", got)
	}
	writeFile(t, filepath.Join(result.Path, "dirty.txt"), "dirty\n")
	advanceRemote(t, remote, "dirty-base.txt")
	session, err = RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.Repositories[0]; got.RefreshResult != "skipped" || !got.Dirty || got.Behind == 0 {
		t.Fatalf("dirty refresh = %+v", got)
	}
	if _, err := os.Stat(filepath.Join(result.Path, "dirty.txt")); err != nil {
		t.Fatalf("dirty file was rewritten: %v", err)
	}
}

func TestStashRebaseRestoresDirtyWorktree(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, remote := setupRemoteRepo(t)
	session, _, err := CreateSession("checkpoint", "", FreshnessStashRebase, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := AddRepository(session.ID, repo, "checkpoint-work", "")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(result.Path, "dirty.txt"), "keep me\n")
	advanceRemote(t, remote, "remote.txt")
	session, err = RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.Repositories[0]; got.RefreshResult != "rebased" || !got.Dirty || got.Behind != 0 {
		t.Fatalf("checkpoint refresh = %+v", got)
	}
	data, err := os.ReadFile(filepath.Join(result.Path, "dirty.txt"))
	if err != nil || string(data) != "keep me\n" {
		t.Fatalf("dirty work was not restored: %q, %v", data, err)
	}
}

func TestPublishedBranchRequiresExplicitRewritePolicy(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, remote := setupRemoteRepo(t)
	session, _, err := CreateSession("published", "", FreshnessRebase, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := AddRepository(session.ID, repo, "published-work", "")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(result.Path, "feature.txt"), "feature\n")
	mustGit(t, result.Path, "add", "feature.txt")
	mustGit(t, result.Path, "commit", "-m", "feature")
	mustGit(t, result.Path, "push", "-u", "origin", "published-work")
	advanceRemote(t, remote, "published-base.txt")
	session, err = RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.Repositories[0]; got.RefreshResult != "skipped" || !got.Published || got.Behind == 0 {
		t.Fatalf("published deny = %+v", got)
	}
	if _, err := SetPolicy(session.ID, "", PublishedAllow); err != nil {
		t.Fatal(err)
	}
	session, err = RefreshSession(session.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := session.Repositories[0]; got.RefreshResult != "rebased" || got.Behind != 0 {
		t.Fatalf("published allow = %+v", got)
	}
}

func TestOfflineCreationUsesLastKnownBaseAndReportsStale(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, _ := setupRemoteRepo(t)
	mustGit(t, repo, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "missing.git"))
	session, _, err := CreateSession("offline", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := AddRepository(session.ID, repo, "offline-work", "")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Stale || result.RefreshResult != "offline-created" || result.BaseRevision == "" {
		t.Fatalf("offline result = %+v", result)
	}
	if _, err := os.Stat(result.Path); err != nil {
		t.Fatalf("offline worktree unusable: %v", err)
	}
}

func TestConcurrentAddsSerializeFetch(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	repo, _ := setupRemoteRepo(t)
	first, _, _ := CreateSession("race-a", "", FreshnessFetch, PublishedDeny)
	second, _, _ := CreateSession("race-b", "", FreshnessFetch, PublishedDeny)
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, item := range []struct{ id, branch string }{{first.ID, "race-a"}, {second.ID, "race-b"}} {
		wg.Add(1)
		go func(id, branch string) {
			defer wg.Done()
			_, _, err := AddRepository(id, repo, branch, "")
			errs <- err
		}(item.id, item.branch)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent add: %v", err)
		}
	}
}

func TestConcurrentAddsToOneSessionPreserveEveryMembership(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	first, _ := setupRemoteRepo(t)
	second, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("shared", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i, repo := range []string{first, second} {
		wg.Add(1)
		go func(repo, branch string) {
			defer wg.Done()
			_, _, err := AddRepository(session.ID, repo, branch, "")
			errs <- err
		}(repo, []string{"shared-a", "shared-b"}[i])
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	session, err = FindSession(session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Repositories) != 2 {
		t.Fatalf("concurrent membership count = %d, want 2", len(session.Repositories))
	}
}

func TestLegacyEnvironmentsMigrateInPlaceAndGroupByBranch(t *testing.T) {
	home := filepath.Join(t.TempDir(), "xwing-home")
	t.Setenv("XWING_HOME", home)
	first := setupRepo(t)
	t.Setenv("XWING_HOME", home)
	second := setupRepo(t)
	t.Setenv("XWING_HOME", home)
	branch := "shared-work"
	paths := []string{SlotPath(filepath.Base(first), branch), SlotPath(filepath.Base(second), branch)}
	for i, repo := range []string{first, second} {
		if err := os.MkdirAll(filepath.Dir(paths[i]), 0o755); err != nil {
			t.Fatal(err)
		}
		mustGit(t, repo, "worktree", "add", "-b", branch, paths[i], "main")
		state := StatePath(filepath.Base(repo), branch)
		if err := os.MkdirAll(state, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(state, "warm-cache"), "preserved\n")
	}

	if _, err := MigrateStorage(false); err != nil {
		t.Fatal(err)
	}
	sessions, err := ListSessions("")
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 1 || len(sessions[0].Repositories) != 2 {
		t.Fatalf("migrated sessions = %+v", sessions)
	}
	for _, repo := range sessions[0].Repositories {
		if !repo.Legacy || !contains(paths, repo.Path) {
			t.Fatalf("legacy membership moved: %+v", repo)
		}
		if _, err := os.Stat(filepath.Join(repo.State, "warm-cache")); err != nil {
			t.Fatalf("warm cache was not preserved: %v", err)
		}
	}
}

func TestLegacyMigrationRejectsBranchClaimedBySessionID(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	now := time.Now().UTC().Format(time.RFC3339)
	if err := saveSession(Session{
		Version: sessionSchemaVersion, ID: "abcdef0123456789", Name: "owner",
		CreatedAt: now, UpdatedAt: now, Freshness: FreshnessFetch, Published: PublishedDeny,
	}); err != nil {
		t.Fatal(err)
	}
	legacy := SlotPath("repo", "abc")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(legacy, ".git"), "gitdir: nowhere\n")

	if _, err := MigrateStorage(false); err == nil || !strings.Contains(err.Error(), "session ID or prefix") {
		t.Fatalf("legacy migration error = %v, want ID namespace collision", err)
	}
}

func TestLastEnteredDefaultsToCreation(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	s, _, err := CreateSession("never-entered", "", FreshnessOff, PublishedDeny)
	if err != nil || s.LastEnteredAt != s.CreatedAt {
		t.Fatalf("a new environment should start as used when created: %+v %v", s, err)
	}
	forgetLastEntered := func(manifest string) {
		t.Helper()
		data, err := os.ReadFile(manifest)
		if err != nil {
			t.Fatal(err)
		}
		var kept []string
		for _, line := range strings.Split(string(data), "\n") {
			if !strings.HasPrefix(line, "last_entered_at:") {
				kept = append(kept, line)
			}
		}
		if err := os.WriteFile(manifest, []byte(strings.Join(kept, "\n")), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	forgetLastEntered(filepath.Join(SessionPath(s.ID), ".xwing"))
	loaded, err := FindSession(s.ID)
	if err != nil || loaded.LastEnteredAt != s.CreatedAt {
		t.Fatalf("an older manifest without a last use should report its creation: %+v %v", loaded, err)
	}
	archivedSession, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	forgetLastEntered(filepath.Join(SessionStoragePath(archivedSession), ".xwing"))
	archived, err := ListArchived()
	if err != nil || len(archived) != 1 || archived[0].LastEnteredAt != s.CreatedAt {
		t.Fatalf("an archived manifest without a last use should report its creation: %+v %v", archived, err)
	}
}
