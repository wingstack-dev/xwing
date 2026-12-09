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

func TestEnvGCDiscardOrphanedDeletesOnlyArchivesWhoseOtherGuardsPass(t *testing.T) {
	repo := archiveCLIHome(t)
	root := filepath.Dir(repo)
	gone := initWorkspaceRepoWithOrigin(t, filepath.Join(root, "gone"), filepath.Join(root, "gone.git"))
	alsoGone := initWorkspaceRepoWithOrigin(t, filepath.Join(root, "also-gone"), filepath.Join(root, "also-gone.git"))
	orphan := archivedCLIEnvironment(t, gone, "orphan")
	mixed := activeCLIEnvironment(t, repo, "mixed")
	mixed, _, err := env.AddRepository(mixed.ID, alsoGone, "mixed-gone", "main")
	if err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(mixed.Repositories[0].Path, "notes.txt")
	if mixed.Repositories[0].Source != repo {
		notes = filepath.Join(mixed.Repositories[1].Path, "notes.txt")
	}
	if err := os.WriteFile(notes, []byte("draft\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if mixed, err = env.ArchiveSession(mixed.ID); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{gone, alsoGone} {
		if err := os.RemoveAll(source); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().Add(env.AutoDeleteAfter + time.Hour)

	var out bytes.Buffer
	if err := runEnvGC(&out, env.LifecycleOptions{Now: now}, true, "json"); err != nil {
		t.Fatal(err)
	}
	if _, candidates := parseGCJSON(t, out.String()); candidates[orphan.ID].Blocked != env.BlockedOrphaned || candidates[orphan.ID].Applied {
		t.Fatalf("orphan without --discard-orphaned = %+v", candidates[orphan.ID])
	}

	out.Reset()
	if err := runEnvGC(&out, env.LifecycleOptions{Now: now, DiscardOrphaned: true}, false, "pretty"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "loses\tgone's repository is gone") {
		t.Fatalf("preview does not list what deletion loses:\n%s", &out)
	}

	out.Reset()
	if err := runEnvGC(&out, env.LifecycleOptions{Now: now, DiscardOrphaned: true}, true, "json"); err != nil {
		t.Fatal(err)
	}
	summary, candidates := parseGCJSON(t, out.String())
	if summary.Deleted != 1 || !candidates[orphan.ID].Applied || candidates[mixed.ID].Blocked != env.BlockedDirty {
		t.Fatalf("apply = %+v; orphan %+v; mixed %+v", summary, candidates[orphan.ID], candidates[mixed.ID])
	}
	if _, err := env.InspectDeleteSession("id:" + orphan.ID); err == nil {
		t.Fatal("orphaned archive survived --discard-orphaned")
	}
	if _, err := os.Stat(env.SessionStoragePath(mixed)); err != nil {
		t.Fatalf("archive with untracked work was deleted: %v", err)
	}
}

func TestEnvGCRefusesAnArchiveRestoredAfterTheScanBeforeStoppingAnything(t *testing.T) {
	repo := archiveCLIHome(t)
	safe := archivedCLIEnvironment(t, repo, "restored-late")
	now := time.Now().Add(env.AutoDeleteAfter + time.Hour)
	report, err := env.DueLifecycles(env.LifecycleOptions{Now: now})
	if err != nil || len(report.Candidates) != 1 || !report.Candidates[0].Eligible() {
		t.Fatalf("scan = %+v, %v; want one eligible archive", report, err)
	}
	if _, err := env.RestoreSession(safe.ID); err != nil {
		t.Fatal(err)
	}
	err = autoDeleteEnvironment(safe.ID, safe.Number, now, nil)
	if err == nil || !strings.Contains(err.Error(), "no longer eligible") {
		t.Fatalf("gc on an archive restored after its scan = %v, want refused as no longer eligible", err)
	}
	if _, err := env.FindSession("id:" + safe.ID); err != nil {
		t.Fatalf("restored environment removed: %v", err)
	}
}
