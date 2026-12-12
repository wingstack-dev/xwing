package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestStorageBudgetDeletesOnlySafeArchivesOldestFirst(t *testing.T) {
	repo := archiveCLIHome(t)
	age := func(s env.Session, by time.Duration) {
		backdateManifest(t, filepath.Join(env.SessionStoragePath(s), ".xwing"), by, "created_at", "updated_at", "archived_at", "last_entered_at")
	}
	oldest := archivedCLIEnvironment(t, repo, "oldest")
	newer := archivedCLIEnvironment(t, repo, "newer")
	held := archivedCLIEnvironment(t, repo, "held")
	if _, _, err := env.RegisterHold("id:"+held.ID, "user", "pin", "keep", ""); err != nil {
		t.Fatal(err)
	}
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
	fresh := archivedCLIEnvironment(t, repo, "fresh")
	for _, s := range []env.Session{oldest, held, unpushed, dirty} {
		age(s, 96*time.Hour)
	}
	age(newer, 72*time.Hour)
	now, protect := time.Now(), 24*time.Hour

	trim := env.StorageTrim{After: 1 << 40}
	planned, failures := trimStorageByDeleting(now, 0, protect, true, &trim)
	if len(failures) != 0 || len(planned) != 2 || planned[0].SessionID != oldest.ID || planned[1].SessionID != newer.ID || planned[0].Deleted || trim.Deleted != 2 {
		t.Fatalf("dry run = %+v %v, want %s then %s planned", planned, failures, oldest.ID, newer.ID)
	}
	for _, s := range []env.Session{oldest, newer} {
		if _, err := env.InspectDeleteSession("id:" + s.ID); err != nil {
			t.Fatalf("dry run deleted %s: %v", s.Name, err)
		}
	}

	trim = env.StorageTrim{After: 1}
	deleted, failures := trimStorageByDeleting(now, 0, protect, false, &trim)
	if len(failures) != 0 || len(deleted) != 1 || deleted[0].SessionID != oldest.ID || !deleted[0].Deleted {
		t.Fatalf("pass = %+v %v, want only %s deleted before reaching target", deleted, failures, oldest.ID)
	}
	if _, err := env.InspectDeleteSession("id:" + oldest.ID); err == nil {
		t.Fatal("oldest safe archive remains")
	}
	for _, kept := range []env.Session{newer, held, unpushed, dirty, fresh} {
		if _, err := env.InspectDeleteSession("id:" + kept.ID); err != nil {
			t.Fatalf("%s was deleted: %v", kept.Name, err)
		}
	}

	var out bytes.Buffer
	report := maintainReport{Storage: &env.StorageTrim{Before: 2, After: 1, Deleted: 1}, StorageMax: 1, Deletions: deleted}
	if err := printMaintainReport(&out, report, "plain"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "deleted 1 archives") || !strings.Contains(out.String(), "storage\tdeleted archive #") || !strings.Contains(out.String(), deleted[0].Path) {
		t.Fatalf("maintenance log does not name the deletion:\n%s", &out)
	}
}

func TestStorageBudgetRechecksArchiveAgeBeforeDeleting(t *testing.T) {
	repo := archiveCLIHome(t)
	s := archivedCLIEnvironment(t, repo, "rearchived")
	backdateManifest(t, filepath.Join(env.SessionStoragePath(s), ".xwing"), 96*time.Hour, "created_at", "updated_at", "archived_at", "last_entered_at")
	now, protect := time.Now(), 24*time.Hour
	order, err := env.StorageDeletionOrder(now, protect)
	if err != nil || len(order) != 1 || order[0].ID != s.ID {
		t.Fatalf("order = %+v %v, want %s selected", order, err, s.ID)
	}
	if _, err := env.RestoreSession(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.ArchiveSession(s.ID); err != nil {
		t.Fatal(err)
	}
	if err := deleteArchiveForStorage(order[0], now, protect); err == nil {
		t.Fatal("storage deletion removed an archive made inside the protection window")
	}
	if _, err := env.InspectDeleteSession("id:" + s.ID); err != nil {
		t.Fatalf("rearchived environment was deleted: %v", err)
	}
}
