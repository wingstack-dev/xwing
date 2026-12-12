package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func archiveCLIHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("XWING_HOME", filepath.Join(root, "xwing"))
	t.Setenv("XWING_CONFIG", filepath.Join(root, "config.yaml"))
	t.Setenv("XWING_SOURCE_DIR", root)
	if err := os.WriteFile(filepath.Join(root, "config.yaml"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return initWorkspaceRepoWithOrigin(t, filepath.Join(root, "repo"), filepath.Join(root, "remote.git"))
}

func activeCLIEnvironment(t *testing.T, repo, name string) env.Session {
	t.Helper()
	s, _, err := env.CreateSession(name, "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err = env.AddRepository(s.ID, repo, name, "main")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func archivedCLIEnvironment(t *testing.T, repo, name string) env.Session {
	t.Helper()
	s, err := env.ArchiveSession(activeCLIEnvironment(t, repo, name).ID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// backdateArchive rewrites an archive's recorded archive time and ages its
// files and evidence to match, so a subprocess that reads the wall clock sees
// an archive untouched since then.
func backdateArchive(t *testing.T, s env.Session, age time.Duration) {
	t.Helper()
	backdateManifest(t, filepath.Join(env.SessionStoragePath(s), ".xwing"), age, "archived_at")
	then := time.Now().Add(-age)
	events := env.EventsPath(s.ID)
	if data, err := os.ReadFile(events); err == nil {
		var aged []string
		for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
			var event map[string]any
			if line == "" || json.Unmarshal([]byte(line), &event) != nil {
				t.Fatalf("unreadable event %q", line)
			}
			event["at"] = then.UTC().Format(time.RFC3339Nano)
			encoded, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			aged = append(aged, string(encoded))
		}
		if err := os.WriteFile(events, []byte(strings.Join(aged, "\n")+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tree := range []string{env.SessionStoragePath(s), env.SessionEvidencePath(s.ID)} {
		_ = filepath.WalkDir(tree, func(path string, entry fs.DirEntry, err error) error {
			if err == nil && entry.Type()&fs.ModeSymlink == 0 {
				_ = os.Chtimes(path, then, then)
			}
			return nil
		})
	}
}

// backdateManifest sets the named manifest time fields to age before now.
func backdateManifest(t *testing.T, path string, age time.Duration, fields ...string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err := yaml.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, field := range fields {
		manifest[field] = time.Now().Add(-age).UTC().Format(time.RFC3339)
	}
	if data, err = yaml.Marshal(manifest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func archiveCLI(t *testing.T, bin, cwd string, args ...string) (string, string) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env = cwd, gitenv.Environ()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("xwing %v: %v\n%s\n%s", args, err, &stdout, &stderr)
	}
	return stdout.String(), stderr.String()
}

// parseGCJSON reads the NDJSON stream gc emits: a summary line, then one line
// per due environment, keyed by session ID.
func parseGCJSON(t *testing.T, out string) (gcSummary, map[string]env.LifecycleCandidate) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var summary gcSummary
	if err := json.Unmarshal([]byte(lines[0]), &summary); err != nil {
		t.Fatalf("summary line %q: %v", lines[0], err)
	}
	candidates := map[string]env.LifecycleCandidate{}
	for _, line := range lines[1:] {
		var candidate env.LifecycleCandidate
		if err := json.Unmarshal([]byte(line), &candidate); err != nil {
			t.Fatalf("candidate line %q: %v", line, err)
		}
		candidates[candidate.SessionID] = candidate
	}
	return summary, candidates
}

func TestEnvGCArchivesInactiveAndDeletesOnlySafeArchives(t *testing.T) {
	repo := archiveCLIHome(t)
	idle := activeCLIEnvironment(t, repo, "idle")
	safe := archivedCLIEnvironment(t, repo, "safe")
	unpushedActive := activeCLIEnvironment(t, repo, "unpushed")
	gitForEnvCLI(t, unpushedActive.Repositories[0].Path, "commit", "--allow-empty", "-m", "local only")
	unpushed, err := env.ArchiveSession(unpushedActive.ID)
	if err != nil {
		t.Fatal(err)
	}
	dirtyActive := activeCLIEnvironment(t, repo, "dirty")
	if err := os.WriteFile(filepath.Join(dirtyActive.Repositories[0].Path, "notes.txt"), []byte("draft\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dirty, err := env.ArchiveSession(dirtyActive.ID)
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := runEnvGC(&out, env.LifecycleOptions{Now: time.Now()}, true, "json"); err != nil {
		t.Fatal(err)
	}
	if summary, candidates := parseGCJSON(t, out.String()); summary.Scanned != 4 || len(candidates) != 0 || summary.Archived+summary.Deleted != 0 {
		t.Fatalf("recent environments were due: %+v %+v", summary, candidates)
	}

	now := time.Now().Add(env.AutoDeleteAfter + time.Hour)
	out.Reset()
	if err := runEnvGC(&out, env.LifecycleOptions{Now: now}, false, "json"); err != nil {
		t.Fatal(err)
	}
	summary, candidates := parseGCJSON(t, out.String())
	if summary.Eligible != 2 || summary.Blocked != 2 || summary.Applied {
		t.Fatalf("dry-run summary = %+v", summary)
	}
	if c := candidates[idle.ID]; c.Action != env.LifecycleArchive || !c.Eligible() {
		t.Fatalf("inactive environment = %+v", c)
	}
	if c := candidates[safe.ID]; c.Action != env.LifecycleDelete || !c.Eligible() {
		t.Fatalf("safe archive = %+v", c)
	}
	if c := candidates[unpushed.ID]; c.Blocked != env.BlockedUnpushed || !strings.Contains(strings.Join(c.Blockers, ";"), "remote-tracking") {
		t.Fatalf("unpushed archive = %+v", c)
	}
	if c := candidates[dirty.ID]; c.Blocked != env.BlockedDirty {
		t.Fatalf("dirty archive = %+v", c)
	}
	out.Reset()
	if err := runEnvGC(&out, env.LifecycleOptions{Now: now}, false, "pretty"); err != nil || !strings.Contains(out.String(), "re-run with --apply") || !strings.Contains(out.String(), "blocked delete") {
		t.Fatalf("pretty dry run: %v\n%s", err, &out)
	}
	if _, err := env.FindSession("id:" + idle.ID); err != nil {
		t.Fatalf("dry run archived: %v", err)
	}

	out.Reset()
	if err := runEnvGC(&out, env.LifecycleOptions{Now: now}, true, "json"); err != nil {
		t.Fatal(err)
	}
	if summary, _ := parseGCJSON(t, out.String()); summary.Archived != 1 || summary.Deleted != 1 {
		t.Fatalf("apply summary = %+v", summary)
	}
	if _, err := env.FindSession("id:" + idle.ID); err == nil {
		t.Fatal("inactive environment stayed active")
	}
	if _, err := env.InspectDeleteSession("id:" + safe.ID); err == nil {
		t.Fatal("safe archive was not deleted")
	}
	for _, kept := range []env.Session{unpushed, dirty} {
		if _, err := os.Stat(kept.Path); err != nil {
			t.Fatalf("blocked archive lost its archive root: %v", err)
		}
	}
	restoredDirty, err := env.RestoreSession(dirty.ID)
	if err != nil {
		t.Fatalf("restore dirty archive: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(restoredDirty.Repositories[0].Path, "notes.txt")); err != nil || string(got) != "draft\n" {
		t.Fatalf("dirty archive changed: %q %v", got, err)
	}
}

// TestEnvGCFromAgentSessionArchivesIdleEnvironments runs gc the way an agent
// does: the scan must not record agent presence, which would reset every
// environment's idle clock and make the archive recheck refuse.
func TestEnvGCFromAgentSessionArchivesIdleEnvironments(t *testing.T) {
	repo := archiveCLIHome(t)
	idle := activeCLIEnvironment(t, repo, "idle")
	recent := activeCLIEnvironment(t, repo, "recent")
	idleAge := archiveWindow(t) + 24*time.Hour
	old := time.Now().Add(-idleAge).UTC()
	t.Setenv("GIT_COMMITTER_DATE", old.Format(time.RFC3339))
	gitForEnvCLI(t, idle.Repositories[0].Path, "commit", "--allow-empty", "-m", "old")
	backdateManifest(t, filepath.Join(env.SessionPath(idle.ID), ".xwing"), idleAge, "created_at", "updated_at", "last_entered_at")
	if err := os.Remove(env.EventsPath(idle.ID)); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "gc-session")

	var out bytes.Buffer
	if err := runEnvGC(&out, env.LifecycleOptions{Now: time.Now()}, true, "json"); err != nil {
		t.Fatalf("gc: %v\n%s", err, &out)
	}
	if summary, _ := parseGCJSON(t, out.String()); summary.Archived != 1 {
		t.Fatalf("idle environment was not archived from an agent session: %s", &out)
	}
	for _, s := range []env.Session{idle, recent} {
		if agents, err := env.AgentSessions(s.ID); err != nil || len(agents) != 0 {
			t.Fatalf("gc recorded agent presence on %s: %+v %v", s.Name, agents, err)
		}
	}
}

// TestInspectionCommandsDoNotRecordAgentPresence covers health, doctor, and
// activity run against an environment by reference from an agent session.
func TestInspectionCommandsDoNotRecordAgentPresence(t *testing.T) {
	repo := archiveCLIHome(t)
	s := activeCLIEnvironment(t, repo, "inspected")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "inspector")
	for name, run := range map[string]func([]string) error{"health": cmdHealth, "doctor": cmdDoctor, "activity": cmdActivity} {
		if err := run([]string{"--session", "id:" + s.ID, "-o", "plain"}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if agents, err := env.AgentSessions(s.ID); err != nil || len(agents) != 0 {
			t.Fatalf("%s recorded agent presence: %+v %v", name, agents, err)
		}
	}
}

func TestLifecycleSweepIsSilentAboutBlockedEnvironments(t *testing.T) {
	repo := archiveCLIHome(t)
	blockedActive := activeCLIEnvironment(t, repo, "blocked")
	gitForEnvCLI(t, blockedActive.Repositories[0].Path, "commit", "--allow-empty", "-m", "local only")
	blocked, err := env.ArchiveSession(blockedActive.ID)
	if err != nil {
		t.Fatal(err)
	}
	safe := archivedCLIEnvironment(t, repo, "safe")
	var stderr bytes.Buffer
	if err := sweepLifecycle(&stderr, time.Now().Add(env.AutoDeleteAfter+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stderr.String(), fmt.Sprintf("#%03d", blocked.Number)) || !strings.Contains(stderr.String(), fmt.Sprintf("deleted #%03d", safe.Number)) {
		t.Fatalf("sweep output:\n%s", &stderr)
	}
	if _, err := os.Stat(blocked.Path); err != nil {
		t.Fatalf("blocked archive removed: %v", err)
	}
}

func TestCreationArchiveCleanupAdvancesPastBlockedBatch(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	var archives []env.Session
	for i := range 6 {
		s := archivedCLIEnvironment(t, repo, fmt.Sprintf("expired-%d", i))
		backdateArchive(t, s, env.AutoDeleteAfter+time.Hour)
		archives = append(archives, s)
	}
	sort.Slice(archives, func(i, j int) bool { return archives[i].ID < archives[j].ID })
	for _, s := range archives[:4] {
		if err := os.WriteFile(filepath.Join(s.Path, "keep.txt"), []byte("user data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	output, stderr := archiveCLI(t, bin, repo, "env", "create", "--name", "first", "-o", "json")
	if !json.Valid([]byte(output)) || strings.Contains(stderr, "archive cleanup") {
		t.Fatalf("create output=%s stderr=%s", output, stderr)
	}
	cursor, err := os.ReadFile(filepath.Join(env.Home(), "archive-gc.cursor"))
	if err != nil || strings.TrimSpace(string(cursor)) != archives[3].ID {
		t.Fatalf("cursor=%q err=%v", cursor, err)
	}
	for _, s := range archives {
		if _, err := os.Stat(s.Path); err != nil {
			t.Fatal("first batch processed beyond four due archives")
		}
	}
	archiveCLI(t, bin, repo, "env", "create", "--name", "second", "-o", "json")
	for i, s := range archives {
		_, err := os.Stat(s.Path)
		if i < 4 && err != nil {
			t.Fatal("blocked archive lost user data")
		}
		if i >= 4 && !os.IsNotExist(err) {
			t.Fatal("blocked first batch starved later archives")
		}
	}
}

func TestCreationCleanupDeletesOnlyDueArchives(t *testing.T) {
	bin := buildXwing(t)
	for _, mode := range []string{"create", "set", "adopt"} {
		t.Run(mode, func(t *testing.T) {
			repo := archiveCLIHome(t)
			due := archivedCLIEnvironment(t, repo, "expired")
			backdateArchive(t, due, env.AutoDeleteAfter+time.Hour)
			active := activeCLIEnvironment(t, repo, "active")
			recent := archivedCLIEnvironment(t, repo, "recent")
			switch mode {
			case "create":
				archiveCLI(t, bin, repo, "env", "create", "--name", "new", "-o", "json")
			case "set":
				archiveCLI(t, bin, repo, "env", "set", "--new", "--offline", "--current", "-o", "json")
			case "adopt":
				gitForEnvCLI(t, repo, "branch", "adopt-me")
				archiveCLI(t, bin, repo, "env", "adopt", "--branch", "adopt-me", "-o", "json")
			}
			if _, err := os.Stat(due.Path); !os.IsNotExist(err) {
				t.Fatal("creation did not delete the due archive")
			}
			for _, p := range []string{active.Repositories[0].Path, recent.Path} {
				if _, err := os.Stat(p); err != nil {
					t.Fatal("creation removed an active or recent archive")
				}
			}
		})
	}
}

func TestReusedCreationDoesNotRunArchiveCleanup(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	archiveCLI(t, bin, repo, "env", "create", "--name", "existing", "-o", "json")
	due := archivedCLIEnvironment(t, repo, "expired")
	backdateArchive(t, due, env.AutoDeleteAfter+time.Hour)
	archiveCLI(t, bin, repo, "env", "create", "--name", "existing", "-o", "json")
	if _, err := os.Stat(due.Path); err != nil {
		t.Fatal("reusing environment triggered cleanup")
	}
}

func TestArchiveCleanupFailureDoesNotFailCreation(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	if err := os.MkdirAll(filepath.Join(env.Home(), "archive-gc.cursor"), 0o700); err != nil {
		t.Fatal(err)
	}
	output, stderr := archiveCLI(t, bin, repo, "env", "create", "--name", "new", "-o", "json")
	if !json.Valid([]byte(output)) || !strings.Contains(stderr, "archive cleanup:") || !strings.Contains(stderr, "environment creation succeeded") {
		t.Fatalf("output=%s stderr=%s", output, stderr)
	}
	if _, err := env.FindSession("new"); err != nil {
		t.Fatal("cleanup failure lost creation")
	}
}

func TestLifecycleIsVisibleInShowDoctorAndSwitchRows(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	active := activeCLIEnvironment(t, repo, "visible")
	output, _ := archiveCLI(t, bin, repo, "env", "show", "--session", active.ID, "-o", "json")
	var shown env.Session
	if err := json.Unmarshal([]byte(output), &shown); err != nil || shown.Lifecycle == nil || shown.Lifecycle.Action != env.LifecycleArchive {
		t.Fatalf("show lifecycle: %v\n%s", err, output)
	}
	since, sinceErr := time.Parse(time.RFC3339, shown.Lifecycle.Since)
	due, dueErr := time.Parse(time.RFC3339, shown.Lifecycle.DueAt)
	if sinceErr != nil || dueErr != nil || due.Sub(since) != archiveWindow(t) || shown.Lifecycle.Due {
		t.Fatalf("show schedule = %+v", shown.Lifecycle)
	}
	output, _ = archiveCLI(t, bin, repo, "env", "doctor", "--session", active.ID, "-o", "json")
	var report healthReport
	if err := json.Unmarshal([]byte(output), &report); err != nil {
		t.Fatal(err)
	}
	if check, found := findCheck(report, "lifecycle.archive"); !found || !strings.Contains(check.Message, "archives automatically after") {
		t.Fatalf("doctor lifecycle check = %+v %t", check, found)
	}

	unpushed := activeCLIEnvironment(t, repo, "unpushed")
	gitForEnvCLI(t, unpushed.Repositories[0].Path, "commit", "--allow-empty", "-m", "local only")
	archived, err := env.ArchiveSession(unpushed.ID)
	if err != nil {
		t.Fatal(err)
	}
	archives, err := env.ListArchived()
	if err != nil {
		t.Fatal(err)
	}
	lifecycles := sessionLifecycles(archives, time.Now())
	lifecycle := lifecycles[archived.ID]
	if row := switchRow(archived, lifecycle, false, "relative"); !strings.Contains(row, env.BlockedUnpushed) {
		t.Fatalf("switch row does not flag the blocked archive: %q", row)
	}
	if preview := lifecyclePreview(lifecycle); !strings.Contains(preview, "deletes automatically after") || !strings.Contains(preview, "blocked: ") {
		t.Fatalf("preview = %q", preview)
	}
}

// TestEnvHoldCLIContract drives holds through separate processes, as an
// external application does, and checks the cleanup surfaces that report them.
func TestEnvHoldCLIContract(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	held := activeCLIEnvironment(t, repo, "held")
	plain := activeCLIEnvironment(t, repo, "plain")
	idleAt := time.Now().Add(archiveWindow(t) + time.Hour)
	session := "--session=id:" + held.ID
	register := func(key, label string) holdRecord {
		t.Helper()
		out, _ := archiveCLI(t, bin, repo, "env", "hold", "register", session, "--owner", "weavewing:host-1", "--key", key, "--label", label, "--detail", "project web", "-o", "json")
		var record holdRecord
		if err := json.Unmarshal([]byte(out), &record); err != nil {
			t.Fatalf("register output %q: %v", out, err)
		}
		return record
	}
	if r := register("thread:1", "Fix login"); r.Result != env.HoldCreated || r.Kind != "hold" || r.SessionID != held.ID || r.Number != held.Number || r.Status != "active" || r.Detail != "project web" {
		t.Fatalf("register = %+v", r)
	}
	if r := register("thread:1", "Fix login"); r.Result != env.HoldUnchanged {
		t.Fatalf("repeated register = %+v", r)
	}
	register("thread:2", "Review docs")

	for _, bad := range [][]string{
		{"register", session, "--owner", "weave wing", "--key", "thread:1", "--label", "x"},
		{"register", session, "--owner", "weavewing", "--key", "thread:1"},
		{"register", "--session=id:missing", "--owner", "weavewing", "--key", "thread:1", "--label", "x"},
		{"release", session, "--owner", "weavewing", "--key", "../x"},
		{"register", "--help", "-o", "invalid"},
		{"--help", "-o", "invalid"},
		{"unknown"},
	} {
		cmd := exec.Command(bin, append([]string{"env", "hold"}, bad...)...)
		cmd.Dir, cmd.Env = repo, gitenv.Environ()
		if out, err := cmd.CombinedOutput(); err == nil {
			t.Errorf("hold %v succeeded: %s", bad, out)
		}
	}

	for _, args := range [][]string{{"--help"}, {"register", "--help"}, {"list", "-h"}, {}} {
		out, _ := archiveCLI(t, bin, repo, append(append([]string{"env", "hold"}, args...), "-o", "json")...)
		var help struct{ Kind, Text string }
		if err := json.Unmarshal([]byte(out), &help); err != nil || help.Kind != "help" || !strings.Contains(help.Text, "env hold register") {
			t.Fatalf("hold %v help = %q %v", args, out, err)
		}
	}

	out, _ := archiveCLI(t, bin, repo, "env", "hold", "list", "--owner", "weavewing:host-1", "-o", "json")
	if lines := strings.Split(strings.TrimSpace(out), "\n"); len(lines) != 2 || !strings.Contains(lines[0], `"key":"thread:1"`) {
		t.Fatalf("list = %s", out)
	}
	if out, _ := archiveCLI(t, bin, repo, "env", "hold", "list", "--owner", "other", "-o", "json"); out != "" {
		t.Fatalf("owner filter = %q", out)
	}

	var gcOut bytes.Buffer
	if err := runEnvGC(&gcOut, env.LifecycleOptions{Now: idleAt}, false, "json"); err != nil {
		t.Fatal(err)
	}
	_, candidates := parseGCJSON(t, gcOut.String())
	if c := candidates[held.ID]; c.Blocked != env.BlockedHeld || len(c.Blockers) != 2 {
		t.Fatalf("held gc candidate = %+v", c)
	}
	if c := candidates[plain.ID]; !c.Eligible() {
		t.Fatalf("unheld environment changed: %+v", c)
	}
	out, _ = archiveCLI(t, bin, repo, "env", "delete", session, "--dry-run", "-o", "json")
	var preview env.DeleteReport
	if err := json.Unmarshal([]byte(out), &preview); err != nil || len(preview.Holds) != 2 || !strings.Contains(strings.Join(preview.Blockers, ";"), "Review docs") {
		t.Fatalf("delete preview = %s %v", out, err)
	}
	cmd := exec.Command(bin, "env", "close", session)
	cmd.Dir, cmd.Env = repo, gitenv.Environ()
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "env hold release") {
		t.Fatalf("close of held environment: %v %s", err, out)
	}

	for _, key := range []string{"thread:1", "thread:2"} {
		out, _ := archiveCLI(t, bin, repo, "env", "hold", "release", session, "--owner", "weavewing:host-1", "--key", key, "-o", "json")
		if !strings.Contains(out, `"result":"released"`) {
			t.Fatalf("release %s = %s", key, out)
		}
	}
	if out, _ := archiveCLI(t, bin, repo, "env", "hold", "release", session, "--owner", "weavewing:host-1", "--key", "thread:1", "-o", "json"); !strings.Contains(out, `"result":"absent"`) {
		t.Fatalf("repeated release = %s", out)
	}
	gcOut.Reset()
	if err := runEnvGC(&gcOut, env.LifecycleOptions{Now: idleAt}, true, "json"); err != nil {
		t.Fatal(err)
	}
	if summary, _ := parseGCJSON(t, gcOut.String()); summary.Archived != 2 {
		t.Fatalf("released environments were not archived: %s", &gcOut)
	}
	if _, _, err := env.RegisterHold("id:"+held.ID, "weavewing:host-1", "thread:history", "Keep history", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(env.SessionPath(plain.ID), ".xwing"), []byte("{not yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(bin, "env", "hold", "list", "-o", "json")
	cmd.Dir, cmd.Env = repo, gitenv.Environ()
	var failedList bytes.Buffer
	cmd.Stdout = &failedList
	if err := cmd.Run(); err == nil || failedList.Len() != 0 {
		t.Fatalf("unreadable environment yielded a misleading hold catalog: %q %v", failedList.String(), err)
	}
}

// TestEnvListSessionsIsACompleteReadOnlyCatalog lists empty, populated and
// archived environments from inside one, as an agent would, without writing.
func TestEnvListSessionsIsACompleteReadOnlyCatalog(t *testing.T) {
	bin := buildXwing(t)
	repo := archiveCLIHome(t)
	populated := activeCLIEnvironment(t, repo, "populated")
	empty, _, err := env.CreateSession("empty", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	archived := archivedCLIEnvironment(t, repo, "archived")
	list := func(args ...string) (string, error) {
		cmd := exec.Command(bin, append([]string{"env", "list"}, args...)...)
		cmd.Dir = populated.Repositories[0].Path
		cmd.Env = append(gitenv.Environ(), "CODEX_THREAD_ID=catalog-reader")
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if err != nil {
			err = fmt.Errorf("%w: %s", err, &stderr)
		}
		return stdout.String(), err
	}
	snapshot := func() map[string]string {
		files := map[string]string{}
		if err := filepath.WalkDir(env.Home(), func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			files[path] = fmt.Sprintf("%d %s", info.Size(), info.ModTime())
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return files
	}

	before := snapshot()
	out, err := list("--sessions", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if after := snapshot(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("session catalog changed Xwing state:\nbefore %v\nafter  %v", before, after)
	}
	records := map[string]catalogEnvironment{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var r catalogEnvironment
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("catalog line %q: %v", line, err)
		}
		records[r.ID] = r
	}
	if r := records[populated.ID]; r.Kind != "environment" || r.Status != "active" || r.Number != populated.Number || r.Name != "populated" || len(r.Repositories) != 1 ||
		r.Repositories[0].Source != populated.Repositories[0].Source || r.Repositories[0].Path != populated.Repositories[0].Path || r.Repositories[0].Branch != "populated" {
		t.Fatalf("populated = %+v", r)
	}
	if r := records[empty.ID]; r.Status != "active" || r.Repositories == nil || len(r.Repositories) != 0 || r.Path != env.SessionPath(empty.ID) {
		t.Fatalf("empty = %+v", r)
	}
	if r := records[archived.ID]; r.Status != "archived" || r.ArchivedAt == "" || r.Path != env.SessionStoragePath(archived) || len(r.Repositories) != 1 || !strings.HasPrefix(r.Repositories[0].Path, r.Path) {
		t.Fatalf("archived = %+v", r)
	}
	if len(records) != 3 {
		t.Fatalf("catalog = %s", out)
	}
	if out, err := list("-o", "json"); err != nil || strings.Count(out, "\n") != 1 || !strings.Contains(out, `"branch":"populated"`) {
		t.Fatalf("default worktree rows changed: %q %v", out, err)
	}

	for _, args := range [][]string{
		{"--help", "--sessions", "-o", "json"},
		{"--sessions", "--help", "--output=json"},
	} {
		out, err := list(args...)
		var help struct {
			Kind string `json:"kind"`
		}
		if err != nil || json.Unmarshal([]byte(out), &help) != nil || help.Kind != "help" {
			t.Fatalf("catalog help %v = %q, %v", args, out, err)
		}
	}
	if out, err := list("--help", "--sessions", "-o", "invalid"); err == nil || out != "" {
		t.Fatalf("catalog help ignored invalid output: %q %v", out, err)
	}

	if err := os.WriteFile(filepath.Join(env.SessionStoragePath(archived), ".xwing"), []byte("{not yaml\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := list("--sessions", "-o", "json"); err == nil {
		t.Fatalf("unreadable archive produced a partial catalog: %s", out)
	}
}

func TestCreationDefersIndividualRetirementErrorsToGC(t *testing.T) {
	repo := archiveCLIHome(t)
	blocked := activeCLIEnvironment(t, repo, "unverified")
	store, err := candidateStore()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(store.Root, blocked.ID, "fixture")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "record.json"), []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(archiveWindow(t) + time.Hour)
	var output bytes.Buffer
	if err := sweepLifecycle(&output, now); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("creation printed unrelated failure: %s", &output)
	}
	if err := runEnvGC(&output, env.LifecycleOptions{Now: now}, true, "plain"); err == nil {
		t.Fatal("gc hid retirement failure")
	}
	if !strings.Contains(output.String(), "failed archive") {
		t.Fatalf("gc did not explain failure: %s", &output)
	}
}

// archiveWindow is the configured automatic archive window.
func archiveWindow(t *testing.T) time.Duration {
	t.Helper()
	window, err := env.AutoArchiveAfter()
	if err != nil {
		t.Fatal(err)
	}
	return window
}

func TestEnvGCFailsOnAnUnreadableConfigInPreviewAndApply(t *testing.T) {
	repo := archiveCLIHome(t)
	activeCLIEnvironment(t, repo, "idle-under-broken-config")
	if err := os.WriteFile(os.Getenv("XWING_CONFIG"), []byte("maintenance:\n  archive_after_days: 4\nnot_a_setting: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(30 * 24 * time.Hour)
	for _, apply := range []bool{false, true} {
		var out bytes.Buffer
		if err := runEnvGC(&out, env.LifecycleOptions{Now: now}, apply, "json"); err == nil || !strings.Contains(err.Error(), "archive_after_days") || out.Len() != 0 {
			t.Fatalf("gc apply=%v under a broken config = %v\n%s; want it to fail with the reason and no summary", apply, err, &out)
		}
	}
}
