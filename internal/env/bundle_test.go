package env

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func initBundleRepoWithOrigin(t *testing.T) (source, origin string) {
	t.Helper()
	t.Setenv("XWING_HOME", t.TempDir())
	root := t.TempDir()
	origin = filepath.Join(root, "origin.git")
	mustGit(t, root, "init", "--bare", "--initial-branch=main", origin)
	source = filepath.Join(root, "app")
	mustGit(t, root, "clone", origin, source)
	mustGit(t, source, "config", "user.email", "test@example.com")
	mustGit(t, source, "config", "user.name", "Test")
	writeFile(t, filepath.Join(source, "README.md"), "base\n")
	mustGit(t, source, "add", "README.md")
	mustGit(t, source, "commit", "-m", "initial commit")
	mustGit(t, source, "push", "-u", "origin", "main")
	mustGit(t, source, "remote", "set-head", "origin", "main")
	return source, origin
}

func makeMemberLane(t *testing.T, source, name string, commits [][3]string) (Session, string) {
	t.Helper()
	s, _, err := CreateSession(name, "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatalf("CreateSession(%s): %v", name, err)
	}
	s, res, err := AddRepository(s.ID, source, name, "main")
	if err != nil {
		t.Fatalf("AddRepository(%s): %v", name, err)
	}
	for _, c := range commits {
		writeFile(t, filepath.Join(res.Path, c[0]), c[1])
		mustGit(t, res.Path, "add", c[0])
		mustGit(t, res.Path, "commit", "-m", c[2])
	}
	s, err = LookupSession(s.ID)
	if err != nil {
		t.Fatalf("LookupSession(%s): %v", name, err)
	}
	return s, res.Path
}

func findEventByType(events []Event, eventType string) (Event, bool) {
	for _, e := range events {
		if e.Type == eventType {
			return e, true
		}
	}
	return Event{}, false
}

func TestCreateBundleStacksMembersInOrderAndRecordsProvenanceAndEvents(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)

	laneA, laneAPath := makeMemberLane(t, source, "lane-a", [][3]string{
		{"a.txt", "a1\n", "lane a commit 1"},
		{"a.txt", "a1\na2\n", "lane a commit 2"},
	})
	laneB, laneBPath := makeMemberLane(t, source, "lane-b", [][3]string{
		{"b.txt", "b1\n", "lane b commit 1"},
	})

	// safety: advance origin/main after lanes branched to prove bundle create starts at origin/main.
	writeFile(t, filepath.Join(source, "main-only.txt"), "from origin\n")
	mustGit(t, source, "add", "main-only.txt")
	mustGit(t, source, "commit", "-m", "advance origin main")
	mustGit(t, source, "push", "origin", "main")
	originMainRev := mustGit(t, source, "rev-parse", "origin/main")

	res, err := CreateBundle(BundleCreateOptions{
		Name: "batch-1",
		Repo: source,
		From: []string{laneA.Name, laneB.ID},
	})
	if err != nil {
		t.Fatalf("CreateBundle: %v", err)
	}
	if res.Action != "created" || res.Base != "origin/main" || res.BaseRevision != originMainRev {
		t.Fatalf("unexpected bundle result metadata: %+v", res)
	}
	if res.TotalCommits != 3 || len(res.Members) != 2 {
		t.Fatalf("members=%d total_commits=%d, want 2 and 3", len(res.Members), res.TotalCommits)
	}
	if res.Members[0].SessionID != laneA.ID || len(res.Members[0].Commits) != 2 || len(res.Members[0].CherryPickCommits) != 2 {
		t.Fatalf("member 0 = %+v", res.Members[0])
	}
	if res.Members[1].SessionID != laneB.ID || len(res.Members[1].Commits) != 1 || len(res.Members[1].CherryPickCommits) != 1 {
		t.Fatalf("member 1 = %+v", res.Members[1])
	}

	subjects := splitNonEmptyLines(mustGit(t, res.Worktree, "log", "--reverse", "--format=%s", originMainRev+"..HEAD"))
	wantSubjects := []string{"lane a commit 1", "lane a commit 2", "lane b commit 1"}
	if strings.Join(subjects, "|") != strings.Join(wantSubjects, "|") {
		t.Fatalf("commit subjects = %v, want %v", subjects, wantSubjects)
	}
	for _, rel := range []string{"main-only.txt", "a.txt", "b.txt"} {
		if _, err := os.Stat(filepath.Join(res.Worktree, rel)); err != nil {
			t.Fatalf("missing expected bundled file %s: %v", rel, err)
		}
	}

	persisted, err := LookupSession(res.SessionID)
	if err != nil {
		t.Fatalf("LookupSession(bundle): %v", err)
	}
	if persisted.Bundle == nil || persisted.Bundle.HeadRevision != res.HeadRevision || len(persisted.Bundle.Members) != 2 {
		t.Fatalf("persisted bundle = %+v", persisted.Bundle)
	}
	if persisted.Bundle.Members[0].HeadRevision != mustGit(t, laneAPath, "rev-parse", "HEAD") {
		t.Fatalf("recorded laneA head = %s, want %s", persisted.Bundle.Members[0].HeadRevision, mustGit(t, laneAPath, "rev-parse", "HEAD"))
	}
	if persisted.Bundle.Members[1].HeadRevision != mustGit(t, laneBPath, "rev-parse", "HEAD") {
		t.Fatalf("recorded laneB head = %s, want %s", persisted.Bundle.Members[1].HeadRevision, mustGit(t, laneBPath, "rev-parse", "HEAD"))
	}

	bundleEvents, err := ReadEvents(res.SessionID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	ev, ok := findEventByType(bundleEvents, "bundle.created")
	if !ok || ev.Details["member_count"] != "2" || ev.Details["commit_count"] != "3" {
		t.Fatalf("bundle.created on bundle = %+v (ok=%v)", ev, ok)
	}
	for _, member := range []Session{laneA, laneB} {
		memberEvents, err := ReadEvents(member.ID, time.Time{}, 0)
		if err != nil {
			t.Fatal(err)
		}
		mev, ok := findEventByType(memberEvents, "bundle.created")
		if !ok || mev.Details["bundle_session_id"] != res.SessionID || mev.Details["commits"] == "" {
			t.Fatalf("bundle.created on member %s = %+v (ok=%v)", member.Name, mev, ok)
		}
	}
}

func TestCreateBundleRollsBackCompletelyOnConflict(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)

	laneA, _ := makeMemberLane(t, source, "lane-a", [][3]string{
		{"shared.txt", "line from A\n", "change shared in A"},
	})
	laneB, _ := makeMemberLane(t, source, "lane-b", [][3]string{
		{"shared.txt", "line from B\n", "change shared in B"},
	})

	_, err := CreateBundle(BundleCreateOptions{
		Name: "conflict-batch",
		Repo: source,
		From: []string{laneA.Name, laneB.Name},
	})
	if err == nil {
		t.Fatal("expected cherry-pick conflict error")
	}
	var conflictErr *BundleConflictError
	if !errors.As(err, &conflictErr) {
		t.Fatalf("expected *BundleConflictError, got %T: %v", err, err)
	}
	if !conflictErr.RolledBack || conflictErr.Member.SessionID != laneB.ID || conflictErr.Subject != "change shared in B" {
		t.Fatalf("unexpected conflict error: %+v", conflictErr)
	}
	if branchExists(source, "conflict-batch") {
		t.Fatal("rolled-back bundle branch still exists")
	}
	if _, findErr := LookupSession("conflict-batch"); findErr == nil {
		t.Fatal("rolled-back bundle session still exists")
	}
	for _, member := range []Session{laneA, laneB} {
		events, readErr := ReadEvents(member.ID, time.Time{}, 0)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if _, ok := findEventByType(events, "bundle.created"); ok {
			t.Fatalf("member %s received bundle.created despite rollback", member.Name)
		}
	}
}

func TestCreateBundleValidationRejectsInvalidInputs(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)

	cleanLane, _ := makeMemberLane(t, source, "clean-lane", [][3]string{
		{"clean.txt", "ok\n", "clean commit"},
	})
	dirtyLane, dirtyPath := makeMemberLane(t, source, "dirty-lane", [][3]string{
		{"dirty.txt", "committed\n", "dirty base"},
	})
	writeFile(t, filepath.Join(dirtyPath, "untracked.txt"), "wip\n")

	emptyLane, _ := makeMemberLane(t, source, "empty-lane", nil)

	if _, err := CreateBundle(BundleCreateOptions{Name: "b-dirty", Repo: source, From: []string{dirtyLane.Name}}); err == nil || !strings.Contains(err.Error(), "uncommitted changes") {
		t.Fatalf("dirty lane err = %v", err)
	}
	if _, err := CreateBundle(BundleCreateOptions{Name: "b-empty", Repo: source, From: []string{emptyLane.Name}}); err == nil || !strings.Contains(err.Error(), "no commits ahead") {
		t.Fatalf("empty lane err = %v", err)
	}
	if _, err := CreateBundle(BundleCreateOptions{Name: "b-dup", Repo: source, From: []string{cleanLane.Name, cleanLane.ID}}); err == nil || !strings.Contains(err.Error(), "more than once") {
		t.Fatalf("duplicate lane err = %v", err)
	}
	if _, err := CreateBundle(BundleCreateOptions{Name: cleanLane.Name, Repo: source, From: []string{cleanLane.Name}}); err == nil {
		t.Fatal("expected error reusing existing session/branch name")
	}
	if _, err := LookupSession(cleanLane.ID); err != nil {
		t.Fatalf("existing session was damaged by rejected create: %v", err)
	}

	// safety: create a lane with a merge commit ahead of base and confirm it is rejected.
	mergeLane, mergePath := makeMemberLane(t, source, "merge-lane", [][3]string{
		{"m1.txt", "1\n", "m1"},
	})
	mustGit(t, mergePath, "checkout", "-b", "side-for-merge", "HEAD~1")
	writeFile(t, filepath.Join(mergePath, "m2.txt"), "2\n")
	mustGit(t, mergePath, "add", "m2.txt")
	mustGit(t, mergePath, "commit", "-m", "m2")
	mustGit(t, mergePath, "checkout", "merge-lane")
	mustGit(t, mergePath, "merge", "--no-ff", "side-for-merge", "-m", "merge side")
	if _, err := CreateBundle(BundleCreateOptions{Name: "b-merge", Repo: source, From: []string{mergeLane.Name}}); err == nil || !strings.Contains(err.Error(), "merge commit") {
		t.Fatalf("merge commit lane err = %v", err)
	}
}

func TestAddBundleMembersAppendsHandlesAdvancedBaseAndRollsBackOnConflict(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)

	laneA, _ := makeMemberLane(t, source, "lane-a", [][3]string{
		{"a.txt", "a\n", "commit a"},
	})
	bundle, err := CreateBundle(BundleCreateOptions{
		Name: "batch-add",
		Repo: source,
		From: []string{laneA.Name},
	})
	if err != nil {
		t.Fatalf("CreateBundle: %v", err)
	}

	// safety: advance main after bundle creation, then branch lane-b from newer main;
	// adding lane-b must pick only lane-b's commit, not the unrelated main commit.
	writeFile(t, filepath.Join(source, "later-main.txt"), "later\n")
	mustGit(t, source, "add", "later-main.txt")
	mustGit(t, source, "commit", "-m", "later main commit")
	mustGit(t, source, "push", "origin", "main")

	laneB, _ := makeMemberLane(t, source, "lane-b", [][3]string{
		{"b.txt", "b\n", "commit b"},
	})
	updated, err := AddBundleMembers(bundle.SessionID, []string{laneB.Name})
	if err != nil {
		t.Fatalf("AddBundleMembers(laneB): %v", err)
	}
	if len(updated.Members) != 2 || len(updated.Added) != 1 || len(updated.Added[0].Commits) != 1 {
		t.Fatalf("unexpected updated bundle: %+v", updated)
	}
	if _, statErr := os.Stat(filepath.Join(updated.Worktree, "later-main.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("unrelated later-main.txt leaked into bundle worktree")
	}

	laneBEvents, err := ReadEvents(laneB.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findEventByType(laneBEvents, "bundle.updated"); !ok {
		t.Fatal("laneB missing bundle.updated event")
	}
	bundleEvents, err := ReadEvents(bundle.SessionID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findEventByType(bundleEvents, "bundle.updated"); !ok {
		t.Fatal("bundle missing bundle.updated event")
	}

	laneConflict, _ := makeMemberLane(t, source, "lane-conflict", [][3]string{
		{"c-ok.txt", "ok\n", "first non-conflicting commit"},
		{"a.txt", "conflict with a\n", "conflicting commit"},
	})
	prevHead := updated.HeadRevision
	_, err = AddBundleMembers(bundle.SessionID, []string{laneConflict.Name})
	if err == nil {
		t.Fatal("expected conflict adding laneConflict")
	}
	var conflictErr *BundleConflictError
	if !errors.As(err, &conflictErr) || !conflictErr.RolledBack || conflictErr.Subject != "conflicting commit" {
		t.Fatalf("unexpected conflict error: %v", err)
	}
	if gotHead := mustGit(t, updated.Worktree, "rev-parse", "HEAD"); gotHead != prevHead {
		t.Fatalf("bundle HEAD after conflict rollback = %s, want %s", gotHead, prevHead)
	}
	if clean, cleanErr := worktreeClean(updated.Worktree); cleanErr != nil || !clean {
		t.Fatalf("bundle worktree dirty after rollback: clean=%v err=%v", clean, cleanErr)
	}
	if _, err := AddBundleMembers(bundle.SessionID, []string{laneA.Name}); err == nil {
		t.Fatal("expected error re-adding already-bundled member")
	}
}

func TestDropBundleMemberRebuildsWithoutCulpritAndProtectsManualCommits(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)

	laneA, _ := makeMemberLane(t, source, "lane-a", [][3]string{
		{"a.txt", "a\n", "commit a"},
	})
	laneB, _ := makeMemberLane(t, source, "lane-b", [][3]string{
		{"b.txt", "b\n", "commit b"},
	})
	laneC, _ := makeMemberLane(t, source, "lane-c", [][3]string{
		{"c.txt", "c\n", "commit c"},
	})

	bundle, err := CreateBundle(BundleCreateOptions{
		Name: "batch-drop",
		Repo: source,
		From: []string{laneA.Name, laneB.Name, laneC.Name},
	})
	if err != nil {
		t.Fatalf("CreateBundle: %v", err)
	}

	dropped, err := DropBundleMember(bundle.SessionID, laneB.Name)
	if err != nil {
		t.Fatalf("DropBundleMember: %v", err)
	}
	if dropped.Action != "member_dropped" || dropped.Dropped == nil || dropped.Dropped.SessionID != laneB.ID {
		t.Fatalf("unexpected drop result: %+v", dropped)
	}
	if len(dropped.Members) != 2 || dropped.Members[0].SessionID != laneA.ID || dropped.Members[1].SessionID != laneC.ID {
		t.Fatalf("remaining members = %+v", dropped.Members)
	}
	if _, err := os.Stat(filepath.Join(dropped.Worktree, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("dropped member's b.txt still exists in bundle worktree")
	}
	for _, kept := range []string{"a.txt", "c.txt"} {
		if _, err := os.Stat(filepath.Join(dropped.Worktree, kept)); err != nil {
			t.Fatalf("kept file %s missing after drop: %v", kept, err)
		}
	}

	bundleEvents, err := ReadEvents(bundle.SessionID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if ev, ok := findEventByType(bundleEvents, "bundle.member_dropped"); !ok || ev.Details["dropped_session_id"] != laneB.ID {
		t.Fatalf("bundle.member_dropped on bundle = %+v (ok=%v)", ev, ok)
	}
	laneBEvents, err := ReadEvents(laneB.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findEventByType(laneBEvents, "bundle.member_dropped"); !ok {
		t.Fatal("laneB missing bundle.member_dropped event")
	}

	// safety: manual commits on the bundle branch must prevent silent reset on drop.
	writeFile(t, filepath.Join(dropped.Worktree, "manual.txt"), "hand edit\n")
	mustGit(t, dropped.Worktree, "add", "manual.txt")
	mustGit(t, dropped.Worktree, "commit", "-m", "manual bundle edit")
	if _, err := DropBundleMember(bundle.SessionID, laneC.Name); err == nil || !strings.Contains(err.Error(), "differs from recorded bundle head") {
		t.Fatalf("expected protection against losing manual commits, got %v", err)
	}
}

func TestDropBundleMemberRollsBackOnReplayConflict(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)

	lane1, lane1Path := makeMemberLane(t, source, "lane-1", [][3]string{
		{"dep.txt", "line1\n", "create dep.txt"},
	})
	lane1Head := mustGit(t, lane1Path, "rev-parse", "HEAD")

	lane2, _, err := CreateSession("lane-2", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, lane2Res, err := AddRepository(lane2.ID, source, "lane-2", lane1Head)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(lane2Res.Path, "dep.txt"), "line1\nline2\n")
	mustGit(t, lane2Res.Path, "add", "dep.txt")
	mustGit(t, lane2Res.Path, "commit", "-m", "extend dep.txt")

	// safety: bundle lane-1 first, then add lane-2 using lane-1's head as effective base
	// would skip lane-1's commit only if lane-2's commit is replayed without lane-1.
	lane2Commit := mustGit(t, lane2Res.Path, "rev-parse", "HEAD")
	bundle, err := CreateBundle(BundleCreateOptions{
		Name: "batch-dep",
		Repo: source,
		From: []string{lane1.Name},
	})
	if err != nil {
		t.Fatal(err)
	}
	// safety: simulate lane-2 stacked directly on top of lane-1 in the bundle manifest
	// so dropping lane-1 triggers a genuine replay conflict on lane-2's patch.
	mustGit(t, bundle.Worktree, "cherry-pick", lane2Commit)
	stackedHead := mustGit(t, bundle.Worktree, "rev-parse", "HEAD")
	s, err := loadSession(bundle.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	s.Bundle.Members = append(s.Bundle.Members, BundleMember{
		SessionID:         lane2.ID,
		Number:            lane2.Number,
		Name:              lane2.Name,
		Branch:            "lane-2",
		BaseRevision:      lane1Head,
		HeadRevision:      lane2Commit,
		Commits:           []string{lane2Commit},
		CherryPickCommits: []string{stackedHead},
		AddedAt:           time.Now().UTC().Format(time.RFC3339),
	})
	s.Bundle.HeadRevision = stackedHead
	if err := saveSession(s); err != nil {
		t.Fatal(err)
	}

	_, err = DropBundleMember(bundle.SessionID, lane1.Name)
	if err == nil {
		t.Fatal("expected replay conflict dropping lane-1")
	}
	var conflictErr *BundleConflictError
	if !errors.As(err, &conflictErr) || conflictErr.Operation != "drop" || !conflictErr.RolledBack {
		t.Fatalf("unexpected drop conflict error: %v", err)
	}
	if gotHead := mustGit(t, bundle.Worktree, "rev-parse", "HEAD"); gotHead != stackedHead {
		t.Fatalf("bundle HEAD after drop rollback = %s, want %s", gotHead, stackedHead)
	}
}

func TestStatusBundleReportsStaleArchivedAndMissingMembers(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)

	laneA, laneAPath := makeMemberLane(t, source, "lane-a", [][3]string{
		{"a.txt", "a1\n", "a1"},
	})
	laneB, _ := makeMemberLane(t, source, "lane-b", [][3]string{
		{"b.txt", "b1\n", "b1"},
	})
	laneC, _ := makeMemberLane(t, source, "lane-c", [][3]string{
		{"c.txt", "c1\n", "c1"},
	})

	bundle, err := CreateBundle(BundleCreateOptions{
		Name: "batch-status",
		Repo: source,
		From: []string{laneA.Name, laneB.Name, laneC.Name},
	})
	if err != nil {
		t.Fatal(err)
	}

	initial, err := StatusBundle(bundle.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if initial.StaleMembers != 0 || initial.TotalCommits != 3 || len(initial.Members) != 3 {
		t.Fatalf("initial status = %+v", initial)
	}

	writeFile(t, filepath.Join(laneAPath, "a.txt"), "a1\na2\n")
	mustGit(t, laneAPath, "add", "a.txt")
	mustGit(t, laneAPath, "commit", "-m", "a2")

	if _, err := ArchiveSession(laneB.ID); err != nil {
		t.Fatalf("ArchiveSession(laneB): %v", err)
	}
	if _, _, err := RemoveSession(laneC.ID, true, true); err != nil {
		t.Fatalf("RemoveSession(laneC): %v", err)
	}

	status, err := StatusBundle(bundle.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if status.StaleMembers != 1 {
		t.Fatalf("StaleMembers = %d, want 1", status.StaleMembers)
	}
	if !status.Members[0].Stale || status.Members[0].Status != "stale" || status.Members[0].AheadOfBundled != 1 {
		t.Fatalf("laneA status = %+v", status.Members[0])
	}
	if status.Members[1].Status != "archived" {
		t.Fatalf("laneB status = %+v, want archived", status.Members[1])
	}
	if status.Members[2].Status != "missing" {
		t.Fatalf("laneC status = %+v, want missing", status.Members[2])
	}
}

func TestRecordBundleLandedNotifiesActiveAndArchivedMembersWithoutRecreatingDeleted(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)

	laneA, _ := makeMemberLane(t, source, "lane-a", [][3]string{
		{"a.txt", "a\n", "a"},
	})
	laneB, _ := makeMemberLane(t, source, "lane-b", [][3]string{
		{"b.txt", "b\n", "b"},
	})
	laneC, _ := makeMemberLane(t, source, "lane-c", [][3]string{
		{"c.txt", "c\n", "c"},
	})

	bundle, err := CreateBundle(BundleCreateOptions{
		Name: "batch-land",
		Repo: source,
		From: []string{laneA.Name, laneB.Name, laneC.Name},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ArchiveSession(laneB.ID); err != nil {
		t.Fatal(err)
	}
	laneCPath := SessionPath(laneC.ID)
	if _, _, err := RemoveSession(laneC.ID, true, true); err != nil {
		t.Fatal(err)
	}

	notified, err := RecordBundleLanded(bundle.SessionID, source, "main", bundle.HeadRevision, true, true, false)
	if err != nil {
		t.Fatalf("RecordBundleLanded: %v", err)
	}
	if len(notified) != 2 {
		t.Fatalf("notified = %v, want 2 members (laneA and archived laneB)", notified)
	}
	for _, id := range []string{laneA.ID, laneB.ID} {
		events, readErr := ReadEvents(id, time.Time{}, 0)
		if readErr != nil {
			t.Fatalf("ReadEvents(%s): %v", id, readErr)
		}
		ev, ok := findEventByType(events, "land")
		if !ok || ev.Details["merged"] != "true" || ev.Details["landed_via"] != "bundle" || ev.Details["bundle_session_id"] != bundle.SessionID || ev.Details["candidate_commit"] != bundle.HeadRevision {
			t.Fatalf("member %s land event = %+v (ok=%v)", id, ev, ok)
		}
	}
	if _, err := os.Stat(laneCPath); !os.IsNotExist(err) {
		t.Fatalf("deleted member directory %s was recreated", laneCPath)
	}
	if _, err := os.Stat(filepath.Join(SessionsRoot(), laneC.ID)); !os.IsNotExist(err) {
		t.Fatalf("ghost directory created for deleted member %s", laneC.ID)
	}
}

func TestRemoveCreatedBundleSessionRefusesEmptyID(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)
	lane, _ := makeMemberLane(t, source, "keep-me", [][3]string{
		{"keep.txt", "keep\n", "keep"},
	})
	if err := removeCreatedBundleSession(""); err == nil {
		t.Fatal("expected error for empty session id")
	}
	if _, err := LookupSession(lane.ID); err != nil {
		t.Fatalf("existing session damaged by empty-id guard: %v", err)
	}
}

func TestCreateBundleWithCheckoutRelativeBaseAndHookRollback(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)
	laneA, _ := makeMemberLane(t, source, "lane-head-a", [][3]string{
		{"a.txt", "a\n", "commit a"},
	})

	// safety: --base HEAD must resolve in the source checkout, not in lane-head-a.
	res, err := CreateBundle(BundleCreateOptions{
		Name: "batch-head-base",
		Repo: source,
		Base: "HEAD",
		From: []string{laneA.Name},
	})
	if err != nil {
		t.Fatalf("CreateBundle(--base HEAD): %v", err)
	}
	if res.TotalCommits != 1 || len(res.Members) != 1 {
		t.Fatalf("unexpected bundle for --base HEAD: %+v", res)
	}

	// safety: PostCreateHook failure must roll back worktree, branch, session, and events.
	laneB, _ := makeMemberLane(t, source, "lane-hook-b", [][3]string{
		{"b.txt", "b\n", "commit b"},
	})
	_, err = CreateBundle(BundleCreateOptions{
		Name: "batch-hook-fail",
		Repo: source,
		From: []string{laneB.Name},
		PostCreateHook: func(Session, RepositoryState) error {
			return errors.New("simulated copy failure")
		},
	})
	if err == nil || !strings.Contains(err.Error(), "simulated copy failure") {
		t.Fatalf("expected hook failure error, got %v", err)
	}
	if branchExists(source, "batch-hook-fail") {
		t.Fatal("hook rollback left branch behind")
	}
	if _, findErr := LookupSession("batch-hook-fail"); findErr == nil {
		t.Fatal("hook rollback left session behind")
	}
	events, err := ReadEvents(laneB.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findEventByType(events, "bundle.created"); ok {
		t.Fatal("laneB received bundle.created despite hook rollback")
	}
}

func TestAddBundleMembersProtectsManualCommitsAndExclusiveCreatePreservesExistingPolicy(t *testing.T) {
	source, _ := initBundleRepoWithOrigin(t)
	existing, _, err := CreateSession("reserved-name", "", FreshnessOff, PublishedAllow)
	if err != nil {
		t.Fatal(err)
	}
	laneA, _ := makeMemberLane(t, source, "lane-a", [][3]string{
		{"a.txt", "a\n", "commit a"},
	})
	laneB, _ := makeMemberLane(t, source, "lane-b", [][3]string{
		{"b.txt", "b\n", "commit b"},
	})

	if _, err := CreateBundle(BundleCreateOptions{Name: "reserved-name", Repo: source, From: []string{laneA.Name}}); err == nil {
		t.Fatal("expected error colliding with existing session name")
	}
	reloaded, err := LookupSession(existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Freshness != FreshnessOff || reloaded.Published != PublishedAllow {
		t.Fatalf("colliding CreateBundle mutated existing session policy: %+v", reloaded)
	}

	bundle, err := CreateBundle(BundleCreateOptions{Name: "batch-manual", Repo: source, From: []string{laneA.Name}})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(bundle.Worktree, "manual.txt"), "hand edit\n")
	mustGit(t, bundle.Worktree, "add", "manual.txt")
	mustGit(t, bundle.Worktree, "commit", "-m", "manual edit")

	if _, err := AddBundleMembers(bundle.SessionID, []string{laneB.Name}); err == nil || !strings.Contains(err.Error(), "differs from recorded bundle head") {
		t.Fatalf("expected add to refuse divergent manual HEAD, got %v", err)
	}
}
