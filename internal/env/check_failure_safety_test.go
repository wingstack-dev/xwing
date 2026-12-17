package env

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// failGitSubcommand puts a git on PATH that exits 128 for the named
// subcommand, as Git does when it cannot run, and runs the real git otherwise.
func failGitSubcommand(t *testing.T, subcommand string) {
	t.Helper()
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	wrapper := "#!/bin/sh\nfor arg in \"$@\"; do\n  if [ \"$arg\" = " + subcommand + " ]; then echo 'fatal: forced failure' >&2; exit 128; fi\ndone\nexec " + real + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestAFailedIgnoreCheckKeepsTheArchive(t *testing.T) {
	s := ignoredDataFixture(t, "check-fails", "private/\n", nil, map[string]string{"private/only-copy.txt": "only copy\n"})
	s = archiveFullTreeForTest(t, s.ID)
	failGitSubcommand(t, "check-ignore")

	if err := archiveDisposableFiles(s.Repositories[0]); err == nil {
		t.Fatal("classification accepted ignored data Git could not classify")
	}
	if l := AssessLifecycle(s, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() {
		t.Fatalf("lifecycle = %+v, want deletion blocked", l)
	}
	if report, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil || report.Deleted {
		t.Fatalf("delete = %+v %v, want refusal", report, err)
	}
	if got, err := os.ReadFile(filepath.Join(s.Repositories[0].Path, "private", "only-copy.txt")); err != nil || !strings.Contains(string(got), "only copy") {
		t.Fatalf("only copy lost: %q %v", got, err)
	}
}

// dueArchive archives a clean, pushed environment and returns it with the
// time automatic deletion first comes due.
func dueArchive(t *testing.T, name string) (Session, time.Time) {
	t.Helper()
	s := archiveFullTreeForTest(t, remoteArchiveFixture(t, name).ID)
	archivedAt, err := time.Parse(time.RFC3339Nano, s.ArchivedAt)
	if err != nil {
		t.Fatal(err)
	}
	due := archivedAt.Add(AutoDeleteAfter + time.Hour)
	if l := AssessLifecycle(s, due); !l.Eligible() {
		t.Fatalf("fixture is not eligible for deletion: %+v", l)
	}
	return s, due
}

// autoDelete runs gc's deletion of s at now under the retirement lock.
func autoDelete(t *testing.T, s Session, now time.Time) error {
	t.Helper()
	retirement, err := BeginRetirement(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer retirement.Release()
	_, err = retirement.AutoDelete(now, nil)
	return err
}

func appendEventLine(t *testing.T, id, line string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(EventsPath(id)), 0o700); err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(EventsPath(id), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(line); err != nil {
		t.Fatal(err)
	}
}

func TestArchiveDeletionWaitsOutRecentActivityAndKeepsAnUnreadableLog(t *testing.T) {
	cases := map[string]func(t *testing.T, s Session, now time.Time){
		"truncated activity log": func(t *testing.T, s Session, now time.Time) {
			appendEventLine(t, s.ID, `{"type":"hold.released","at":"`+now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)+`"}`+"\n")
			appendEventLine(t, s.ID, `{"type":"hold.regis`)
		},
		"event inside the retention window": func(t *testing.T, s Session, now time.Time) {
			appendEventLine(t, s.ID, `{"type":"hold.released","at":"`+now.Add(-24*time.Hour).UTC().Format(time.RFC3339Nano)+`"}`+"\n")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			s, now := dueArchive(t, "activity")
			change(t, s, now)
			if l := AssessLifecycle(s, now); l.Eligible() {
				t.Fatalf("lifecycle = %+v, want deletion blocked", l)
			}
			if err := autoDelete(t, s, now); err == nil {
				t.Fatal("gc deleted an archive whose recent activity it could not rule out")
			}
			if _, err := InspectDeleteSession("id:" + s.ID); err != nil {
				t.Fatalf("archive was deleted: %v", err)
			}
		})
	}
	t.Run("agent presence alone", func(t *testing.T) {
		s, now := dueArchive(t, "presence")
		appendEventLine(t, s.ID, `{"type":"agent.session","at":"`+now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)+`"}`+"\n")
		if l := AssessLifecycle(s, now); !l.Eligible() {
			t.Fatalf("lifecycle = %+v, want presence ignored", l)
		}
	})
}

func TestArchiveDeletionKeepsFilesWrittenInsideTheRetentionWindow(t *testing.T) {
	cases := map[string]func(s Session) string{
		"capture in .scratch": func(s Session) string {
			return filepath.Join(SessionStoragePath(s), EnvScratchDirName, "capture.png")
		},
		"foreign exchange entry": func(s Session) string {
			return filepath.Join(SessionStoragePath(s), ".exchange", "handoff.txt")
		},
		"environment evidence": func(s Session) string {
			return filepath.Join(SessionEvidencePath(s.ID), "report.md")
		},
	}
	for name, place := range cases {
		t.Run(name, func(t *testing.T) {
			s, now := dueArchive(t, "writes")
			path := place(s)
			writeTree(t, path, "only copy\n")
			today := now.Add(-2 * time.Hour)
			if err := os.Chtimes(path, today, today); err != nil {
				t.Fatal(err)
			}
			if l := AssessLifecycle(s, now); l.Eligible() {
				t.Fatalf("lifecycle = %+v, want deletion blocked", l)
			}
			if err := autoDelete(t, s, now); err == nil {
				t.Fatal("gc deleted an archive holding a file written inside the retention window")
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "only copy\n" {
				t.Fatalf("capture lost: %q %v", got, err)
			}
		})
	}
}

func TestReclaimKeepsStorageWrittenAfterTheReport(t *testing.T) {
	s := ignoredDataFixture(t, "stale-age", "dist/\n.tmp/\nnode_modules/\n", nil, map[string]string{
		"dist/app.js": "built\n", ".tmp/old.txt": "old\n", "packages/web/node_modules/installed.js": "old\n",
	})
	worktree := s.Repositories[0].Path
	modules := filepath.Join(worktree, "packages/web/node_modules")
	exchange := filepath.Join(SessionStoragePath(s), ".exchange", "scratch")
	writeTree(t, filepath.Join(exchange, "old.txt"), "old\n")
	past := time.Now().Add(-48 * time.Hour)
	for _, dir := range []string{filepath.Join(worktree, "dist"), filepath.Join(worktree, ".tmp"), exchange, modules} {
		_ = filepath.Walk(dir, func(path string, _ os.FileInfo, _ error) error { return os.Chtimes(path, past, past) })
	}
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Dependencies: true})
	if err != nil {
		t.Fatal(err)
	}
	junk, err := JunkItems(time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{filepath.Join(worktree, "dist"): true, filepath.Join(worktree, ".tmp"): true, exchange: true, modules: true}
	found := 0
	for _, item := range append(report.Items, junk...) {
		if !want[item.Path] {
			continue
		}
		found++
		fresh := filepath.Join(item.Path, "written-after-the-report.txt")
		writeFile(t, fresh, "new work\n")
		if err := Reclaim(item); err == nil {
			t.Fatalf("reclaim removed %s although %s was written after the report", item.Path, fresh)
		}
		if _, err := os.Stat(fresh); err != nil {
			t.Fatalf("new file lost: %v", err)
		}
		_ = os.Remove(fresh)
	}
	if found < len(want) {
		t.Fatalf("report %+v and junk %+v miss some of %v", report.Items, junk, want)
	}
}

func TestDeletionKeepsASnapshotWhoseSourceCannotBeInspected(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads unreadable directories")
	}
	s := remoteArchiveFixture(t, "hidden-source")
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !archived.Repositories[0].ArchiveSnapshot {
		t.Fatal("fixture did not archive as a snapshot")
	}
	evidence := filepath.Join(SessionEvidencePath(s.ID), "report.md")
	writeTree(t, evidence, "evidence\n")
	parent := filepath.Dir(archived.Repositories[0].Source)
	if err := os.Chmod(parent, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

	if report, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil || report.Deleted {
		t.Fatalf("delete = %+v %v, want refusal", report, err)
	}
	if _, err := os.Stat(evidence); err != nil {
		t.Fatalf("deletion removed evidence before failing: %v", err)
	}
	if _, err := InspectDeleteSession("id:" + s.ID); err != nil {
		t.Fatalf("archive record lost: %v", err)
	}
}

func TestArchiveKeepsAnIgnoredDirectoryNamedLikeAPathspec(t *testing.T) {
	s := ignoredDataFixture(t, "pathspec-name", ":(top)private/\n", nil, map[string]string{":(top)private/only-copy.txt": "only copy\n"})
	if err := archiveDisposableFiles(s.Repositories[0]); err == nil {
		t.Fatal("deletion would discard an ignored directory whose name reads as a pathspec")
	}
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	worktree := archived.Repositories[0].Path
	if archived.Repositories[0].ArchiveSnapshot {
		restored, err := RestoreSession(archived.ID)
		if err != nil {
			t.Fatal(err)
		}
		worktree = restored.Repositories[0].Path
	}
	if got, err := os.ReadFile(filepath.Join(worktree, ":(top)private", "only-copy.txt")); err != nil || string(got) != "only copy\n" {
		t.Fatalf("archive lost the only copy: %q %v", got, err)
	}
}

func TestArchiveDeletionCountsChangesSoonAfterArchiving(t *testing.T) {
	cases := map[string]func(t *testing.T, s Session, at time.Time){
		"capture": func(t *testing.T, s Session, at time.Time) {
			path := filepath.Join(SessionStoragePath(s), EnvScratchDirName, "capture.png")
			writeTree(t, path, "only copy\n")
			if err := os.Chtimes(path, at, at); err != nil {
				t.Fatal(err)
			}
		},
		"event": func(t *testing.T, s Session, at time.Time) {
			appendEventLine(t, s.ID, `{"type":"hold.released","at":"`+at.UTC().Format(time.RFC3339Nano)+`"}`+"\n")
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			s := archiveFullTreeForTest(t, remoteArchiveFixture(t, "soon-after").ID)
			archivedAt, err := time.Parse(time.RFC3339Nano, s.ArchivedAt)
			if err != nil {
				t.Fatal(err)
			}
			change(t, s, archivedAt.Add(20*time.Minute))
			now := archivedAt.Add(AutoDeleteAfter + 10*time.Minute)
			if l := AssessLifecycle(s, now); l.Eligible() {
				t.Fatalf("lifecycle = %+v, want a change 20 minutes after archiving to hold the archive", l)
			}
			if err := autoDelete(t, s, now); err == nil {
				t.Fatal("gc deleted an archive inside the retention window of a change made after archiving")
			}
		})
	}
}

func TestReclaimSeesASubSecondChangeAfterTheReport(t *testing.T) {
	s := ignoredDataFixture(t, "sub-second", "dist/\n.tmp/\n", nil, map[string]string{"dist/app.js": "built\n", ".tmp/old.txt": "old\n"})
	worktree := s.Repositories[0].Path
	then := time.Now().Add(-48 * time.Hour).Truncate(time.Second).Add(100 * time.Millisecond)
	files := map[string]string{filepath.Join(worktree, "dist"): "app.js", filepath.Join(worktree, ".tmp"): "old.txt"}
	for dir := range files {
		_ = filepath.Walk(dir, func(path string, _ os.FileInfo, _ error) error { return os.Chtimes(path, then, then) })
	}
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	junk, err := JunkItems(time.Now(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, item := range append(report.Items, junk...) {
		name, ok := files[item.Path]
		if !ok {
			continue
		}
		found[item.Path] = true
		file := filepath.Join(item.Path, name)
		later := then.Add(300 * time.Millisecond)
		if err := os.Chtimes(file, later, later); err != nil {
			t.Fatal(err)
		}
		if err := Reclaim(item); err == nil {
			t.Fatalf("reclaim removed %s although %s changed 300 ms after the report", item.Path, file)
		}
		if err := os.Chtimes(file, then, then); err != nil {
			t.Fatal(err)
		}
	}
	if len(found) != len(files) {
		t.Fatalf("report %+v and junk %+v miss some of %v", report.Items, junk, files)
	}
}
