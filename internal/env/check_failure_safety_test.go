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

func TestChangeTimeSeesACopyThatKeptAnOldModificationTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "copied.png")
	writeFile(t, path, "capture\n")
	old := time.Now().Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if changed := changeTime(info); changed.Before(time.Now().Add(-time.Hour)) {
		t.Fatalf("change time %s follows the preserved modification time", changed)
	}
	if _, at, err := fileChangedAfter(filepath.Dir(path), time.Now().Add(-time.Hour), nil); err != nil || at.IsZero() {
		t.Fatalf("fileChangedAfter = %s %v, want the copy found", at, err)
	}
}
