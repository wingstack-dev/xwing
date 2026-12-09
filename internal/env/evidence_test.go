package env

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSessionEvidencePathLifecycleAndArchiveCap(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "evidence-lifecycle")

	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}
	wantDir := SessionEvidencePath(s.ID)
	if payload["evidence_path"] != wantDir {
		t.Fatalf("evidence_path = %v, want %q", payload["evidence_path"], wantDir)
	}

	dir, err := EnsureSessionEvidence(s.ID)
	if err != nil || dir != wantDir {
		t.Fatalf("EnsureSessionEvidence = %q, %v", dir, err)
	}
	summary := filepath.Join(dir, "summary.md")
	screenshot := filepath.Join(dir, "screen.png")
	oldVideo := filepath.Join(dir, "recordings", "old.mp4")
	newArchive := filepath.Join(dir, "recordings", "new.tar.gz")
	writeTree(t, summary, strings.Repeat("m", 600))
	writeTree(t, screenshot, strings.Repeat("p", 600))
	writeTree(t, oldVideo, strings.Repeat("v", 2000))
	writeTree(t, newArchive, strings.Repeat("z", 1500))
	oldTime := time.Now().Add(-2 * time.Hour)
	newTime := time.Now().Add(-1 * time.Hour)
	if err := os.Chtimes(oldVideo, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(newArchive, newTime, newTime); err != nil {
		t.Fatal(err)
	}

	count, freed, err := PruneArchivedEvidence(s.ID, 3000)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || freed != 2000 {
		t.Fatalf("PruneArchivedEvidence = (%d, %d), want (1, 2000)", count, freed)
	}
	if _, err := os.Stat(oldVideo); !os.IsNotExist(err) {
		t.Fatalf("oldest blob survived pruning: %v", err)
	}
	for _, kept := range []string{summary, screenshot, newArchive} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to remain: %v", kept, err)
		}
	}

	count, freed, err = PruneArchivedEvidence(s.ID, 1500)
	if err != nil {
		t.Fatal(err)
	}
	if count != 1 || freed != 1500 {
		t.Fatalf("second prune = (%d, %d), want (1, 1500)", count, freed)
	}
	if _, err := os.Stat(filepath.Join(dir, "recordings")); !os.IsNotExist(err) {
		t.Fatalf("empty recordings subdir was not cleaned up: %v", err)
	}
	for _, kept := range []string{summary, screenshot} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("summary/capture %s was removed: %v", kept, err)
		}
	}

	if _, err := ArchiveSession(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(summary); err != nil {
		t.Fatalf("evidence lost on archive: %v", err)
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("evidence directory survived permanent deletion: %v", err)
	}
}

func TestRemoveSessionDeletesEvidenceDirectory(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "remove-evidence")
	dir, err := EnsureSessionEvidence(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, filepath.Join(dir, "notes.md"), "findings\n")

	if _, _, err := RemoveSession(s.ID, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("evidence directory survived RemoveSession: %v", err)
	}
}

func TestPruneArchivedEvidenceReportsUnreadableSubtree(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permission checks")
	}
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "unreadable-evidence")
	dir, err := EnsureSessionEvidence(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	locked := filepath.Join(dir, "locked")
	writeTree(t, filepath.Join(locked, "video.mp4"), strings.Repeat("x", 4096))
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(locked, 0o700) }()

	if _, _, err := PruneArchivedEvidence(s.ID, 1024); err == nil {
		t.Fatal("PruneArchivedEvidence succeeded despite unreadable subtree")
	}
	if _, err := ArchiveSession(s.ID); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEvents(s.ID, time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, ev := range events {
		if ev.Type == "evidence.prune_failed" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected evidence.prune_failed event, got %+v", events)
	}
}

func TestEnvSymlinksAcrossArchiveRestoreAndDelete(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "symlink-lifecycle")

	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	var payload map[string]any
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}
	wantEvidence := SessionEvidencePath(s.ID)
	activeRoot := SessionPath(s.ID)
	wantScratch := filepath.Join(activeRoot, EnvScratchDirName)
	if !strings.HasSuffix(wantEvidence, filepath.Join("evidence", "envs", s.ID)) {
		t.Fatalf("SessionEvidencePath = %q, want .../evidence/envs/%s", wantEvidence, s.ID)
	}
	if SessionScratchPath(s.ID) != wantScratch {
		t.Fatalf("SessionScratchPath = %q, want %q", SessionScratchPath(s.ID), wantScratch)
	}
	if payload["evidence_path"] != wantEvidence || payload["scratch_path"] != wantScratch {
		t.Fatalf("session JSON paths = (evidence=%v, scratch=%v), want (%q, %q)", payload["evidence_path"], payload["scratch_path"], wantEvidence, wantScratch)
	}

	evLink := filepath.Join(activeRoot, EnvEvidenceLinkName)
	if info, err := os.Lstat(evLink); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected symlink at %s: info=%v err=%v", evLink, info, err)
	}
	if info, err := os.Lstat(wantScratch); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected real directory at %s: info=%v err=%v", wantScratch, info, err)
	}

	writeTree(t, filepath.Join(evLink, "report.md"), "findings\n")
	writeTree(t, filepath.Join(wantScratch, "probe.sh"), "echo hi\n")
	if _, err := os.Stat(filepath.Join(wantEvidence, "report.md")); err != nil {
		t.Fatalf("evidence write via symlink missed target: %v", err)
	}

	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if archived.Path != activeRoot {
		t.Fatalf("in-place archived.Path = %q, want %q", archived.Path, activeRoot)
	}
	if _, err := os.Stat(filepath.Join(wantEvidence, "report.md")); err != nil {
		t.Fatalf("evidence lost on archive: %v", err)
	}
	archEvLink := filepath.Join(archived.Path, EnvEvidenceLinkName)
	if info, err := os.Lstat(archEvLink); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("archived .evidence symlink missing: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(archEvLink, "report.md")); err != nil {
		t.Fatalf("archived .evidence symlink does not resolve to report.md: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(archived.Path, EnvScratchDirName, "probe.sh")); err != nil || string(data) != "echo hi\n" {
		t.Fatalf("per-env scratch did not survive archive: %q %v", data, err)
	}

	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Path != activeRoot {
		t.Fatalf("restored.Path = %q, want %q", restored.Path, activeRoot)
	}
	if _, err := os.Stat(filepath.Join(restored.Path, EnvEvidenceLinkName, "report.md")); err != nil {
		t.Fatalf("restored .evidence symlink broken: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(restored.Path, EnvScratchDirName, "probe.sh")); err != nil || string(data) != "echo hi\n" {
		t.Fatalf("restored scratch file missing: %q %v", data, err)
	}

	if _, err := DeleteSession("id:"+s.ID, s.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{wantEvidence, wantScratch, restored.Path} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed on delete: %v", gone, err)
		}
	}
}

func TestForeignEnvSymlinkBlocksArchiveAndDelete(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "foreign-symlink")

	outside := filepath.Join(t.TempDir(), "outside-precious")
	writeTree(t, filepath.Join(outside, "keep.txt"), "precious\n")

	evLink := filepath.Join(SessionPath(s.ID), EnvEvidenceLinkName)
	if err := os.Remove(evLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, evLink); err != nil {
		t.Fatal(err)
	}

	if _, err := ArchiveSession(s.ID); err == nil {
		t.Fatal("ArchiveSession accepted a foreign .evidence symlink")
	}
	report, err := PreviewDelete("id:"+s.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Blockers) == 0 {
		t.Fatal("PreviewDelete did not block on foreign .evidence symlink")
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, true); err == nil {
		t.Fatal("DeleteSession deleted despite foreign .evidence symlink")
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatalf("foreign symlink target was damaged: %v", err)
	}
}

func TestProjectEvidencePathValidationAndCreation(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))

	dir, err := EnsureProjectEvidence("weavewing", "benchmarks")
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(ProjectEvidenceRoot(), "weavewing", "benchmarks")
	if dir != want {
		t.Fatalf("EnsureProjectEvidence = %q, want %q", dir, want)
	}
	nested, err := EnsureProjectEvidence("weavewing", "sparkwing/runs/release/run-1")
	if err != nil {
		t.Fatal(err)
	}
	if nested != filepath.Join(ProjectEvidenceRoot(), "weavewing", "sparkwing", "runs", "release", "run-1") {
		t.Fatalf("nested project evidence = %q", nested)
	}

	for _, bad := range [][2]string{
		{"", ""},
		{"..", ""},
		{"a/b", ""},
		{"weavewing", "../escape"},
		{"weavewing", "/abs"},
		{"weavewing", "a//b"},
		{"weavewing", `a\b`},
	} {
		if _, err := EnsureProjectEvidence(bad[0], bad[1]); err == nil {
			t.Fatalf("EnsureProjectEvidence(%q, %q) unexpectedly succeeded", bad[0], bad[1])
		}
	}
}

func TestEnvScratchSurvivesReclaimAndRefusesSymlink(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s := archiveFixture(t, source, "scratch-preserve")

	scratchDir := SessionScratchPath(s.ID)
	staleFile := filepath.Join(scratchDir, "old-probe.py")
	writeTree(t, staleFile, strings.Repeat("a", 4096))
	old := time.Now().Add(-72 * time.Hour)
	if err := os.Chtimes(staleFile, old, old); err != nil {
		t.Fatal(err)
	}

	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), OlderThan: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range report.Items {
		if pathInside(item.Path, scratchDir) || item.Path == scratchDir {
			t.Fatalf("reclaim unexpectedly targeted live .scratch entry: %+v", item)
		}
	}

	outside := filepath.Join(t.TempDir(), "outside")
	writeTree(t, filepath.Join(outside, "keep.txt"), "precious\n")
	if err := os.RemoveAll(scratchDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, scratchDir); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchiveSession(s.ID); err == nil {
		t.Fatal("ArchiveSession accepted a symlinked .scratch")
	}
	if _, err := DeleteSession("id:"+s.ID, s.ID, true); err == nil {
		t.Fatal("DeleteSession accepted a symlinked .scratch")
	}
	if _, err := os.Stat(filepath.Join(outside, "keep.txt")); err != nil {
		t.Fatalf("outside target of symlinked .scratch was damaged: %v", err)
	}
}

func TestEnsureProjectEvidenceRefusesSymlinkBeforeCreatingDescendants(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ProjectEvidenceRoot(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(ProjectEvidenceRoot(), "escape")); err != nil {
		t.Fatal(err)
	}

	if _, err := EnsureProjectEvidence("escape", "nested/child"); err == nil {
		t.Fatal("EnsureProjectEvidence accepted symlinked project dir")
	}
	entries, err := os.ReadDir(outside)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("EnsureProjectEvidence created descendants outside root: %v", entries)
	}
}
