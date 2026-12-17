package env

import (
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/candidate"
)

func archiveFixture(t *testing.T, source, name string) Session {
	t.Helper()
	s, _, err := CreateSession(name, "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err = AddRepository(s.ID, source, name+"-work", "main")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func remoteArchiveFixture(t *testing.T, name string) Session {
	t.Helper()
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	return archiveFixture(t, source, name)
}

func TestAutoArchiveWaitsForTwoDaysWithoutActivity(t *testing.T) {
	s := remoteArchiveFixture(t, "idle")
	start := time.Now()
	if l := AssessLifecycle(s, start.Add(archiveWindow(t)-time.Hour)); l.Due || l.Action != LifecycleArchive {
		t.Fatalf("recently used environment is due: %+v", l)
	}
	if l := AssessLifecycle(s, start.Add(archiveWindow(t)+time.Hour)); !l.Eligible() {
		t.Fatalf("inactive environment is not eligible: %+v", l)
	}

	eventAt := start.Add(10 * 24 * time.Hour)
	release, err := lockEventLog(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = appendEvent(s.ID, Event{ID: "repo", At: eventAt.UTC().Format(time.RFC3339Nano), Type: "repo.refresh"})
	release()
	if err != nil {
		t.Fatal(err)
	}
	if l := ScheduleLifecycle(s, start.Add(archiveWindow(t)+time.Hour)); l.Due {
		t.Fatalf("a recent event did not count as activity: %+v", l)
	}
	if l := ScheduleLifecycle(s, eventAt.Add(archiveWindow(t)+time.Hour)); !l.Due {
		t.Fatalf("an old event kept the environment active: %+v", l)
	}

	commitAt := start.Add(20 * 24 * time.Hour).Truncate(time.Second)
	worktree := s.Repositories[0].Path
	writeFile(t, filepath.Join(worktree, "later.txt"), "later\n")
	mustGit(t, worktree, "add", "later.txt")
	t.Setenv("GIT_COMMITTER_DATE", commitAt.Format(time.RFC3339))
	mustGit(t, worktree, "commit", "-m", "later")
	if l := ScheduleLifecycle(s, eventAt.Add(archiveWindow(t)+time.Hour)); l.Due {
		t.Fatalf("a recent commit did not count as activity: %+v", l)
	}
	due := commitAt.Add(archiveWindow(t))
	if _, err := AutoArchiveSession(s.ID, due.Add(-time.Second)); err == nil {
		t.Fatal("archived before inactivity came due")
	}
	writeFile(t, filepath.Join(worktree, "draft.txt"), "uncommitted\n")
	archived, err := AutoArchiveSession(s.ID, due)
	if err != nil {
		t.Fatal(err)
	}
	if archived.Status != "archived" || archived.ArchivedAt == "" {
		t.Fatalf("archive record = %+v", archived)
	}
	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, "draft.txt")); err != nil || string(got) != "uncommitted\n" {
		t.Fatalf("archiving lost uncommitted work: %q %v", got, err)
	}
}

func TestAgentPresenceDoesNotCountAsActivity(t *testing.T) {
	s := remoteArchiveFixture(t, "watched")
	start := time.Now()
	presenceAt := start.Add(archiveWindow(t) + time.Hour)
	release, err := lockEventLog(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	err = appendEvent(s.ID, Event{ID: "agent", At: presenceAt.UTC().Format(time.RFC3339Nano), Type: agentSessionEvent, Agent: &AgentIdentity{Harness: "claude-code", Session: "s1"}})
	release()
	if err != nil {
		t.Fatal(err)
	}
	if last := LastActivity(s); !last.Before(presenceAt) {
		t.Fatalf("agent presence moved last activity to %s", last)
	}
	if l := ScheduleLifecycle(s, presenceAt); !l.Due {
		t.Fatalf("agent presence alone kept the environment active: %+v", l)
	}
}

// idleArchiveFixture builds an active environment whose manifest times and
// HEAD commit are older than the automatic archive window and whose event log is empty.
func idleArchiveFixture(t *testing.T, name string) Session {
	t.Helper()
	s := remoteArchiveFixture(t, name)
	old := time.Now().Add(-(archiveWindow(t) + 24*time.Hour)).UTC()
	t.Setenv("GIT_COMMITTER_DATE", old.Format(time.RFC3339))
	mustGit(t, s.Repositories[0].Path, "commit", "--allow-empty", "-m", "old")
	loaded, err := loadSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	stamp := old.Format(time.RFC3339Nano)
	loaded.CreatedAt, loaded.UpdatedAt, loaded.LastEnteredAt = stamp, stamp, ""
	if err := saveSession(loaded); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(EventsPath(s.ID)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return loaded
}

// TestAgentWorkingInsideEnvironmentCountsAsActivity separates an agent whose
// working directory is the environment, which is using it, from one that runs
// xwing elsewhere, which leaves the environment idle.
func TestAgentWorkingInsideEnvironmentCountsAsActivity(t *testing.T) {
	s := idleArchiveFixture(t, "worked")
	agent := &AgentIdentity{Harness: "claude-code", Session: "worker"}
	now := time.Now()
	if err := RecordAgentWork(t.TempDir(), agent, now); err != nil {
		t.Fatal(err)
	}
	if l := ScheduleLifecycle(s, now); !l.Due {
		t.Fatalf("an agent outside the environment kept it active: %+v", l)
	}
	if err := RecordAgentWork(s.Repositories[0].Path, agent, now); err != nil {
		t.Fatal(err)
	}
	if l := ScheduleLifecycle(s, now); l.Due {
		t.Fatalf("an agent working inside the environment did not count as activity: %+v", l)
	}
	if _, err := AutoArchiveSession("id:"+s.ID, now); err == nil {
		t.Fatal("archived an environment an agent is working in")
	}
	if err := RecordAgentWork(s.Repositories[0].Path, agent, now); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEvents(s.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, event := range events {
		counts[event.Type]++
	}
	if counts[agentActivityEvent] != 1 || counts[agentSessionEvent] != 1 {
		t.Fatalf("repeated work within the interval was not throttled: %v", counts)
	}
}

// TestAutoArchiveUnderAgentDoesNotRecordPresence covers gc run from an agent
// session: resolving the environment must not append presence that the
// inactivity recheck then reads as fresh activity.
func TestAutoArchiveUnderAgentDoesNotRecordPresence(t *testing.T) {
	s := idleArchiveFixture(t, "stale")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "gc-session")
	if _, err := AutoArchiveSession("id:"+s.ID, time.Now()); err != nil {
		t.Fatalf("idle environment was not archived from an agent session: %v", err)
	}
	if sessions, err := AgentSessions(s.ID); err != nil || len(sessions) != 0 {
		t.Fatalf("automatic archive recorded agent presence: %+v %v", sessions, err)
	}
}

func TestAutoArchiveKeepsEnvironmentWithRunningCommand(t *testing.T) {
	s := remoteArchiveFixture(t, "busy")
	store := candidate.Store{Root: filepath.Join(Home(), "candidates")}
	release, err := store.Lock(candidate.Session{ID: s.ID, Number: s.Number, Root: SessionPath(s.ID)}, false)
	if err != nil {
		t.Fatal(err)
	}
	due := time.Now().Add(archiveWindow(t) + time.Hour)
	l := AssessLifecycle(s, due)
	_, archiveErr := AutoArchiveSession(s.ID, due)
	release()
	if l.Eligible() || l.Blocked != BlockedRunning {
		t.Fatalf("running command did not block archiving: %+v", l)
	}
	if archiveErr == nil || !strings.Contains(archiveErr.Error(), "busy") {
		t.Fatalf("archive ignored the running command: %v", archiveErr)
	}
	if _, err := FindSession("id:" + s.ID); err != nil {
		t.Fatalf("environment left the active set: %v", err)
	}
}

func TestAutoDeleteRequiresSevenDaysCleanPushedWork(t *testing.T) {
	s := remoteArchiveFixture(t, "archived")
	s, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	archivedAt, err := time.Parse(time.RFC3339Nano, s.ArchivedAt)
	if err != nil {
		t.Fatal(err)
	}
	due := archivedAt.Add(AutoDeleteAfter)
	if l := AssessLifecycle(s, due.Add(-time.Second)); l.Due || l.Action != LifecycleDelete || len(l.Blockers) > 0 {
		t.Fatalf("recent archive = %+v", l)
	}
	if l := AssessLifecycle(s, due); !l.Eligible() {
		t.Fatalf("clean pushed archive is not eligible: %+v", l)
	}

	s, err = RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.Repositories[0].Path, "scratch.txt"), "local\n")
	s, err = ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	archivedAt, _ = time.Parse(time.RFC3339Nano, s.ArchivedAt)
	due = archivedAt.Add(AutoDeleteAfter)
	if l := AssessLifecycle(s, due); l.Eligible() || l.Blocked != BlockedDirty {
		t.Fatalf("untracked work did not block deletion: %+v", l)
	}

	s, err = RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, s.Repositories[0].Path, "add", "scratch.txt")
	mustGit(t, s.Repositories[0].Path, "commit", "-m", "local only")
	s, err = ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	archivedAt, _ = time.Parse(time.RFC3339Nano, s.ArchivedAt)
	due = archivedAt.Add(AutoDeleteAfter)
	l := AssessLifecycle(s, due)
	if l.Eligible() || l.Blocked != BlockedUnpushed {
		t.Fatalf("unpushed commit did not block deletion: %+v", l)
	}
	report, err := DueLifecycles(LifecycleOptions{Now: due})
	if err != nil || len(report.Candidates) != 1 || report.Candidates[0].Blocked != BlockedUnpushed {
		t.Fatalf("due pass = %+v %v", report, err)
	}
	mustGit(t, s.Repositories[0].Source, "push", "origin", "refs/heads/"+s.Repositories[0].Branch)
	if l := AssessLifecycle(s, due); !l.Eligible() {
		t.Fatalf("pushed archive is not eligible: %+v", l)
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, false); err != nil {
		t.Fatal(err)
	}
	if report, err := DueLifecycles(LifecycleOptions{Now: due}); err != nil || len(report.Candidates) != 0 {
		t.Fatalf("deleted archive still listed: %+v %v", report, err)
	}
}

func TestArchiveWithoutRecordedTimeUsesItsLastUpdate(t *testing.T) {
	s := remoteArchiveFixture(t, "legacy")
	s, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	s.UpdatedAt = "2026-01-01T00:00:00Z"
	s.ArchivedAt = ""
	if err := writeSessionManifest(s, s.Path); err != nil {
		t.Fatal(err)
	}
	archives, err := ListArchived()
	if err != nil || len(archives) != 1 || archives[0].ArchivedAt != s.UpdatedAt {
		t.Fatalf("legacy archive time = %+v %v", archives, err)
	}
}

func TestAutoDeleteDisposesIgnoredOutputAndProtectsSecrets(t *testing.T) {
	for _, tc := range []struct {
		secret       string
		nextOnly     bool
		contentsOnly bool
	}{
		{},
		{nextOnly: true},
		{contentsOnly: true, secret: "internal/web/next-out/404.html"},
		{secret: ".env"},
		{secret: "internal/config/.env"},
		{secret: ".env/.terraform.lock.hcl"},
		{secret: "out"},
		{secret: "web/out"},
		{secret: "data.tsbuildinfo/authored"},
	} {
		secret := tc.secret
		name := secret
		if name == "" {
			name = "output"
		}
		if tc.nextOnly {
			name = "next-output"
		}
		if tc.contentsOnly {
			name = "ignored-contents"
		}
		t.Run(name, func(t *testing.T) {
			s := remoteArchiveFixture(t, "ignored")
			worktree := s.Repositories[0].Path
			ignore := ".next/\nnext-out/\nnext-env.d.ts\n.build-state/\n.lint-cache/\n.tmp/\n*.tsbuildinfo\n.terraform.lock.hcl\n.env\nout\n"
			if tc.contentsOnly {
				ignore = "internal/web/next-out/*\n!internal/web/next-out/.gitkeep\n.resolved.mod\n"
				writeTree(t, filepath.Join(worktree, "internal", "web", "next-out", ".gitkeep"), "")
				mustGit(t, worktree, "add", "internal/web/next-out/.gitkeep")
			}
			writeFile(t, filepath.Join(worktree, ".gitignore"), ignore)
			mustGit(t, worktree, "add", ".gitignore")
			mustGit(t, worktree, "commit", "-m", "ignore generated data and local configuration")
			mustGit(t, worktree, "push", "origin", "HEAD:refs/heads/"+s.Repositories[0].Branch)
			files := []string{".next/chunk.js", "web/.next/chunk.js", "internal/web/.build-state/state", ".lint-cache/data", ".tmp/data", "foo.tsbuildinfo", "pkg/foo.tsbuildinfo", "web/tsconfig.tsbuildinfo", "terraform/eks/.terraform.lock.hcl"}
			if tc.nextOnly {
				files = []string{"web/next-env.d.ts", "internal/web/next-out/404.html"}
			}
			if tc.contentsOnly {
				files = []string{"internal/web/next-out/assets/app.js", ".sparkwing/.resolved.mod"}
			}
			if secret != "" {
				files = append(files, secret)
			}
			for _, name := range files {
				writeTree(t, filepath.Join(worktree, name), "local data\n")
			}
			if secret == "" {
				t.Logf("ignored paths in temporary repository:\n%s", mustGit(t, worktree, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory"))
			}
			s, err := ArchiveSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			l := AssessLifecycle(s, time.Now().Add(AutoDeleteAfter+time.Hour))
			if l.Eligible() == (secret != "") {
				t.Fatalf("deletion eligibility = %+v", l)
			}
			report, err := DeleteSession("id:"+s.ID, s.ID, false)
			if secret != "" {
				if err == nil || !strings.Contains(err.Error(), "archive snapshot") || report.Deleted {
					t.Fatalf("secret deletion = %+v %v", report, err)
				}
				restored, err := RestoreSession(s.ID)
				if err != nil {
					t.Fatal(err)
				}
				if data, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, secret)); err != nil || string(data) != "local data\n" {
					t.Fatalf("secret lost: %q %v", data, err)
				}
				return
			}
			if err != nil || !report.Deleted {
				t.Fatalf("output deletion = %+v %v", report, err)
			}
			if _, err := os.Stat(s.Repositories[0].Path); !os.IsNotExist(err) {
				t.Fatalf("worktree including ignored output remains: %v", err)
			}
			if _, err := os.Stat(report.Root); !os.IsNotExist(err) {
				t.Fatalf("archive root remains: %v", err)
			}
		})
	}
}

func TestDueArchivePassResumesAfterBlockedArchives(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing-home"))
	source, _ := setupRemoteRepo(t)
	var archived []Session
	for _, name := range []string{"first", "second", "third"} {
		s := archiveFullTreeForTest(t, archiveFixture(t, source, name).ID)
		archived = append(archived, s)
	}
	sort.Slice(archived, func(i, j int) bool { return archived[i].ID < archived[j].ID })
	for _, s := range archived[:2] {
		writeFile(t, filepath.Join(s.Repositories[0].Path, "notes.txt"), "user data\n")
	}
	now := time.Now().Add(AutoDeleteAfter + time.Hour)
	cursor := ""
	for i := range archived {
		report, err := DueLifecycles(LifecycleOptions{Now: now, ArchiveLimit: 1, AfterID: cursor})
		if err != nil || len(report.Candidates) != 1 || report.Candidates[0].SessionID != archived[i].ID {
			t.Fatalf("bounded pass %d: %+v %v", i, report, err)
		}
		if eligible := report.Candidates[0].Eligible(); eligible != (i == 2) {
			t.Fatalf("pass %d eligibility = %+v", i, report.Candidates[0])
		}
		cursor = report.NextCursor
	}
	if cursor != "" {
		t.Fatalf("cursor after the last archive = %q", cursor)
	}
}

// TestHoldsBlockRetirementUntilEveryOwnerReleases covers two independent
// owners on one environment through archive and deletion.
func TestHoldsBlockRetirementUntilEveryOwnerReleases(t *testing.T) {
	s := idleArchiveFixture(t, "held")
	now := time.Now()
	if l := AssessLifecycle(s, now); !l.Eligible() {
		t.Fatalf("unheld idle environment is not eligible: %+v", l)
	}
	thread, result, err := RegisterHold("#"+strconv.Itoa(s.Number), "weavewing:a", "thread:1", "Fix login", "project web")
	if err != nil || result != HoldCreated || thread.SessionID != s.ID {
		t.Fatalf("register = %+v %q %v", thread, result, err)
	}
	if again, result, err := RegisterHold("id:"+s.ID, "weavewing:a", "thread:1", "Fix login", "project web"); err != nil || result != HoldUnchanged || again != thread {
		t.Fatalf("repeated register = %+v %q %v", again, result, err)
	}
	if _, result, err := RegisterHold("id:"+s.ID, "scheduler:b", "schedule:nightly", "Nightly sync", ""); err != nil || result != HoldCreated {
		t.Fatalf("second owner = %q %v", result, err)
	}
	if holds, err := ReadHolds(s.ID); err != nil || len(holds) != 2 {
		t.Fatalf("holds = %+v %v", holds, err)
	}

	l := AssessLifecycle(s, now)
	if l.Eligible() || l.Blocked != BlockedHeld || len(l.Blockers) != 2 || !strings.Contains(l.Blockers[0], "xwing env hold release --session id:"+s.ID) {
		t.Fatalf("held environment = %+v", l)
	}
	if _, err := AutoArchiveSession("id:"+s.ID, now); err == nil {
		t.Fatal("automatic archive ignored the holds")
	}
	if _, err := ArchiveSession("id:" + s.ID); err == nil || !strings.Contains(err.Error(), "Fix login") {
		t.Fatalf("explicit archive = %v", err)
	}
	if _, _, err := RemoveSession("id:"+s.ID, true, false); err == nil {
		t.Fatal("forced session removal ignored the holds")
	}
	if _, err := Remove(s.Repositories[0].Path, true, false); err == nil {
		t.Fatal("forced worktree removal ignored the holds")
	}

	if _, result, err := ReleaseHold("id:"+s.ID, "weavewing:a", "thread:1"); err != nil || result != HoldReleased {
		t.Fatalf("release = %q %v", result, err)
	}
	if _, result, err := ReleaseHold("id:"+s.ID, "weavewing:a", "thread:1"); err != nil || result != HoldAbsent {
		t.Fatalf("repeated release = %q %v", result, err)
	}
	if l := AssessLifecycle(s, now); l.Eligible() || len(l.Blockers) != 1 || !strings.Contains(l.Blockers[0], "Nightly sync") {
		t.Fatalf("one release freed the other owner's hold: %+v", l)
	}
	if _, _, err := ReleaseHold("id:"+s.ID, "scheduler:b", "schedule:nightly"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(HoldsRoot(), s.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("released environment kept a hold file: %v", err)
	}
	if l := AssessLifecycle(s, now); l.Eligible() {
		t.Fatalf("environment is due at once after its last hold went: %+v", l)
	}
	released := time.Now().Add(archiveWindow(t) + time.Hour)
	if l := AssessLifecycle(s, released); !l.Eligible() {
		t.Fatalf("released environment is not eligible after the archive window: %+v", l)
	}
	archived, err := AutoArchiveSession("id:"+s.ID, released)
	if err != nil {
		t.Fatal(err)
	}

	mustGit(t, archived.Repositories[0].Source, "push", "origin", archived.Repositories[0].Branch+":refs/heads/"+archived.Repositories[0].Branch)
	if _, _, err := RegisterHold("id:"+s.ID, "weavewing:a", "thread:2", "Archived thread", ""); err != nil {
		t.Fatalf("register on archive: %v", err)
	}
	due := now.Add(AutoDeleteAfter + time.Hour)
	if l := AssessLifecycle(archived, due); l.Eligible() || l.Blocked != BlockedHeld || len(l.Blockers) != 1 {
		t.Fatalf("held archive deletion = %+v", l)
	}
	report, err := PreviewDelete("id:"+s.ID, true)
	if err != nil || len(report.Holds) != 1 || report.Holds[0].Key != "thread:2" || !strings.Contains(strings.Join(report.Blockers, ";"), "Archived thread") {
		t.Fatalf("delete preview = %+v %v", report, err)
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, true); err == nil {
		t.Fatal("deletion with --discard-work ignored the hold")
	}
	if _, _, err := ReleaseHold("id:"+s.ID, "weavewing:a", "thread:2"); err != nil {
		t.Fatal(err)
	}
	if l := AssessLifecycle(archived, due); !l.Eligible() {
		t.Fatalf("released archive is not eligible: %+v", l)
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, false); err != nil {
		t.Fatal(err)
	}
}

func TestHoldRegistrationValidatesInputAndUpdatesInPlace(t *testing.T) {
	s := remoteArchiveFixture(t, "validated")
	for _, bad := range [][4]string{
		{"", "thread:1", "label"},
		{"weavewing", "", "label"},
		{"weave wing", "thread:1", "label"},
		{"-weavewing", "thread:1", "label"},
		{"weavewing", "../thread", "label"},
		{"weavewing", strings.Repeat("k", 129), "label"},
		{"weavewing", "thread:1", "  "},
		{"weavewing", "thread:1", "two\nlines"},
		{"weavewing", "thread:1", strings.Repeat("l", 201)},
		{"weavewing", "thread:1", "label", "tab\there"},
	} {
		if _, _, err := RegisterHold("id:"+s.ID, bad[0], bad[1], bad[2], bad[3]); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, _, err := RegisterHold("id:missing", "weavewing", "thread:1", "label", ""); err == nil {
		t.Fatal("held an environment that does not exist")
	}
	if holds, err := ListHolds(); err != nil || len(holds) != 0 {
		t.Fatalf("rejected registrations left holds: %+v %v", holds, err)
	}

	first, _, err := RegisterHold("id:"+s.ID, "weavewing", "thread:1", "Old title", "")
	if err != nil {
		t.Fatal(err)
	}
	updated, result, err := RegisterHold("id:"+s.ID, "weavewing", "thread:1", "New title", "turn running")
	if err != nil || result != HoldUpdated || updated.CreatedAt != first.CreatedAt || updated.Label != "New title" {
		t.Fatalf("update = %+v %q %v", updated, result, err)
	}
	if holds, err := ReadHolds(s.ID); err != nil || len(holds) != 1 || holds[0].Detail != "turn running" {
		t.Fatalf("holds after update = %+v %v", holds, err)
	}

	if err := os.RemoveAll(SessionPath(s.ID)); err != nil {
		t.Fatal(err)
	}
	if holds, err := ListHolds(); err != nil || len(holds) != 1 || holds[0].SessionID != s.ID {
		t.Fatalf("orphaned hold = %+v %v", holds, err)
	}
	if _, result, err := ReleaseHold("id:"+s.ID, "weavewing", "thread:1"); err != nil || result != HoldReleased {
		t.Fatalf("orphan release = %q %v", result, err)
	}
}

func TestUnreadableHoldsBlockRetirement(t *testing.T) {
	s := remoteArchiveFixture(t, "corrupt")
	if err := os.MkdirAll(HoldsRoot(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(HoldsRoot(), s.ID+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if l := AssessLifecycle(s, time.Now().Add(archiveWindow(t)+time.Hour)); l.Blocked != BlockedHeld {
		t.Fatalf("unreadable holds did not block: %+v", l)
	}
	if _, err := ArchiveSession("id:" + s.ID); err == nil {
		t.Fatal("archived with unreadable holds")
	}
}

func TestAutoArchiveWaitsTheConfiguredDaysWithoutActivity(t *testing.T) {
	s := remoteArchiveFixture(t, "configured")
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, cfg, "maintenance:\n  archive_after_days: 4\n")
	t.Setenv("XWING_CONFIG", cfg)
	start := LastActivity(s)
	if l := ScheduleLifecycle(s, start.Add(3*24*time.Hour)); l.Due {
		t.Fatalf("environment idle 3 of 4 configured days is due: %+v", l)
	}
	if l := ScheduleLifecycle(s, start.Add(4*24*time.Hour+time.Hour)); !l.Due {
		t.Fatalf("environment idle past 4 configured days is not due: %+v", l)
	}
}

func TestAutoDeleteWaitsTheConfiguredArchiveDeleteDays(t *testing.T) {
	s := remoteArchiveFixture(t, "configured-delete")
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, cfg, "maintenance:\n  delete_archive_after_days: 3\n")
	t.Setenv("XWING_CONFIG", cfg)
	archivedAt, err := time.Parse(time.RFC3339Nano, archived.ArchivedAt)
	if err != nil {
		t.Fatal(err)
	}
	if l := ScheduleLifecycle(archived, archivedAt.Add(2*24*time.Hour)); l.Due {
		t.Fatalf("archive aged 2 of 3 configured days is due: %+v", l)
	}
	if l := ScheduleLifecycle(archived, archivedAt.Add(3*24*time.Hour+time.Hour)); !l.Due {
		t.Fatalf("archive aged past 3 configured days is not due: %+v", l)
	}
}

func TestHoldChangesCountAsEnvironmentActivity(t *testing.T) {
	s := remoteArchiveFixture(t, "hold-activity")
	if _, _, err := RegisterHold("id:"+s.ID, "owner", "key", "work", ""); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEvents(s.ID, time.Time{}, 0)
	if err != nil || len(events) == 0 || events[0].Type != "environment.hold.registered" {
		t.Fatalf("events = %+v, %v; want the registration recorded", events, err)
	}
	if registered, err := time.Parse(time.RFC3339Nano, events[0].At); err != nil || !LastActivity(s).Equal(registered) {
		t.Fatalf("last activity = %s, want the hold registration at %s (%v)", LastActivity(s), events[0].At, err)
	}
	if _, _, err := ReleaseHold("id:"+s.ID, "owner", "key"); err != nil {
		t.Fatal(err)
	}
	events, err = ReadEvents(s.ID, time.Time{}, 0)
	if err != nil || len(events) == 0 || events[0].Type != "environment.hold.released" {
		t.Fatalf("events = %+v, %v; want the release recorded last", events, err)
	}
	released, err := time.Parse(time.RFC3339Nano, events[0].At)
	if err != nil {
		t.Fatal(err)
	}
	if got := LastActivity(s); !got.Equal(released) {
		t.Fatalf("last activity = %s, want the hold release at %s", got, released)
	}
}

// archiveWindow is the configured automatic archive window.
func archiveWindow(t *testing.T) time.Duration {
	t.Helper()
	window, err := AutoArchiveAfter()
	if err != nil {
		t.Fatal(err)
	}
	return window
}

func TestUnreadableConfigBlocksAutomaticArchiving(t *testing.T) {
	s := remoteArchiveFixture(t, "broken-config")
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, cfg, "maintenance:\n  archive_after_days: 4\nnot_a_setting: 1\n")
	t.Setenv("XWING_CONFIG", cfg)
	l := ScheduleLifecycle(s, LastActivity(s).Add(30*24*time.Hour))
	if l.Due || l.Blocked != BlockedOther || !strings.Contains(strings.Join(l.Blockers, ";"), "archive_after_days") {
		t.Fatalf("lifecycle under a broken config = %+v, want archiving blocked with the reason", l)
	}
	if report, err := DueLifecycles(LifecycleOptions{Now: LastActivity(s).Add(30 * 24 * time.Hour)}); err == nil || !strings.Contains(err.Error(), "archive_after_days") {
		t.Fatalf("gc pass under a broken config = %+v, %v; want it to fail with the reason", report, err)
	}
}

func TestReleasingAHoldBesideAMalformedManifestKeepsItsGrace(t *testing.T) {
	s := remoteArchiveFixture(t, "release-target")
	other, _, err := CreateSession("malformed-neighbor", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := RegisterHold("id:"+s.ID, "owner", "key", "work", ""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(SessionPath(other.ID), ".xwing"), "{not yaml: [")
	if _, result, err := ReleaseHold("id:"+s.ID, "owner", "key"); err != nil || result != HoldReleased {
		t.Fatalf("release beside a malformed manifest = %q, %v", result, err)
	}
	events, err := ReadEvents(s.ID, time.Time{}, 0)
	if err != nil || len(events) == 0 || events[0].Type != "environment.hold.released" {
		t.Fatalf("events = %+v, %v; want the release recorded", events, err)
	}
}

func TestReleasingAHoldLeftOnADeletedEnvironmentRecreatesNothing(t *testing.T) {
	s := remoteArchiveFixture(t, "deleted-holder")
	if _, _, err := RegisterHold("id:"+s.ID, "owner", "key", "work", ""); err != nil {
		t.Fatal(err)
	}
	holdFile := filepath.Join(HoldsRoot(), s.ID+".json")
	saved, err := os.ReadFile(holdFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ReleaseHold("id:"+s.ID, "owner", "key"); err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(holdFile, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, result, err := ReleaseHold("id:"+s.ID, "owner", "key"); err != nil || result != HoldReleased {
		t.Fatalf("release on a deleted environment = %q, %v", result, err)
	}
	if _, err := os.Stat(SessionPath(s.ID)); !os.IsNotExist(err) {
		t.Fatalf("releasing a leftover hold recreated the environment root: %v", err)
	}
}

func TestDueArchiveWithAMissingWorktreeIsBlocked(t *testing.T) {
	s := remoteArchiveFixture(t, "gone")
	worktree := s.Repositories[0].Path
	if err := os.RemoveAll(worktree); err != nil {
		t.Fatal(err)
	}
	l := AssessLifecycle(s, time.Now().Add(archiveWindow(t)+time.Hour))
	if !l.Due || l.Eligible() || !strings.Contains(strings.Join(l.Blockers, "\n"), "xwing env prune "+worktree) {
		t.Fatalf("missing worktree did not block archiving: %+v", l)
	}
}
