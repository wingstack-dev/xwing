package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestEnvEvidencePathCreatesForActiveAndResolvesArchived(t *testing.T) {
	repo := archiveCLIHome(t)
	s := activeCLIEnvironment(t, repo, "evidence-cli")
	bin := buildXwing(t)

	stdout, _ := archiveCLI(t, bin, s.Repositories[0].Path, "env", "evidence", "path", "-o", "json")
	var payload struct {
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
	}
	if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
		t.Fatalf("decode json %q: %v", stdout, err)
	}
	want := env.SessionEvidencePath(s.ID)
	if payload.SessionID != s.ID || payload.Path != want {
		t.Fatalf("evidence path json = %+v, want session=%s path=%s", payload, s.ID, want)
	}
	if info, err := os.Stat(want); err != nil || !info.IsDir() {
		t.Fatalf("evidence dir not created: %v", err)
	}

	if _, err := env.ArchiveSession(s.ID); err != nil {
		t.Fatal(err)
	}
	plainOut, _ := archiveCLI(t, bin, filepath.Dir(repo), "env", "evidence", "path", "--session", "id:"+s.ID, "-o", "plain")
	if strings.TrimSpace(plainOut) != want {
		t.Fatalf("archived evidence path = %q, want %q", plainOut, want)
	}
}

func TestEnvEvidenceProjectAndScratchCLI(t *testing.T) {
	repo := archiveCLIHome(t)
	s := activeCLIEnvironment(t, repo, "evidence-scratch-cli")
	bin := buildXwing(t)

	stdout, _ := archiveCLI(t, bin, filepath.Dir(repo), "env", "evidence", "path", "--project", "weavewing", "--work", "benchmarks", "-o", "json")
	var proj struct {
		Project string `json:"project"`
		Work    string `json:"work"`
		Path    string `json:"path"`
	}
	if err := json.Unmarshal([]byte(stdout), &proj); err != nil {
		t.Fatalf("decode project json %q: %v", stdout, err)
	}
	wantProj, err := env.ProjectEvidencePath("weavewing", "benchmarks")
	if err != nil {
		t.Fatal(err)
	}
	if proj.Project != "weavewing" || proj.Work != "benchmarks" || proj.Path != wantProj {
		t.Fatalf("project evidence json = %+v, want path %q", proj, wantProj)
	}
	if info, err := os.Stat(wantProj); err != nil || !info.IsDir() {
		t.Fatalf("project evidence dir not created: %v", err)
	}

	scratchOut, _ := archiveCLI(t, bin, s.Repositories[0].Path, "env", "scratch", "path", "-o", "json")
	var scratchPayload struct {
		SessionID string `json:"session_id"`
		Path      string `json:"path"`
	}
	if err := json.Unmarshal([]byte(scratchOut), &scratchPayload); err != nil {
		t.Fatalf("decode scratch json %q: %v", scratchOut, err)
	}
	wantScratch := env.SessionScratchPath(s.ID)
	if scratchPayload.SessionID != s.ID || scratchPayload.Path != wantScratch {
		t.Fatalf("scratch path json = %+v, want session=%s path=%s", scratchPayload, s.ID, wantScratch)
	}
	if info, err := os.Lstat(wantScratch); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected real .scratch directory: info=%v err=%v", info, err)
	}
	probe := filepath.Join(wantScratch, "probe.txt")
	if err := os.WriteFile(probe, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := env.ArchiveSession(s.ID); err != nil {
		t.Fatal(err)
	}
	archScratchOut, _ := archiveCLI(t, bin, filepath.Dir(repo), "env", "scratch", "path", "--session", "id:"+s.ID, "-o", "plain")
	if strings.TrimSpace(archScratchOut) != wantScratch {
		t.Fatalf("archived scratch path = %q, want %q", archScratchOut, wantScratch)
	}
	if data, err := os.ReadFile(probe); err != nil || string(data) != "keep\n" {
		t.Fatalf("archived scratch file did not survive in-place archive: %q %v", data, err)
	}
}

func TestEnvPinAndUnpinCLI(t *testing.T) {
	repo := archiveCLIHome(t)
	s := activeCLIEnvironment(t, repo, "pin-cli")
	bin := buildXwing(t)

	pinOut, _ := archiveCLI(t, bin, s.Repositories[0].Path, "env", "pin", "--reason", "keep for investigation", "-o", "json")
	var pinPayload struct {
		Owner  string `json:"owner"`
		Key    string `json:"key"`
		Label  string `json:"label"`
		Result string `json:"result"`
	}
	if err := json.Unmarshal([]byte(pinOut), &pinPayload); err != nil {
		t.Fatalf("decode pin json %q: %v", pinOut, err)
	}
	if pinPayload.Owner != "user" || pinPayload.Key != "pin" || pinPayload.Label != "keep for investigation" || pinPayload.Result != env.HoldCreated {
		t.Fatalf("pin payload = %+v", pinPayload)
	}
	if _, err := env.ArchiveSession(s.ID); err == nil {
		t.Fatal("ArchiveSession succeeded on pinned environment")
	}

	unpinOut, _ := archiveCLI(t, bin, s.Repositories[0].Path, "env", "unpin", "-o", "json")
	var unpinPayload struct {
		Result string `json:"result"`
	}
	if err := json.Unmarshal([]byte(unpinOut), &unpinPayload); err != nil {
		t.Fatalf("decode unpin json %q: %v", unpinOut, err)
	}
	if unpinPayload.Result != env.HoldReleased {
		t.Fatalf("unpin payload = %+v, want released", unpinPayload)
	}
	if _, err := env.ArchiveSession(s.ID); err != nil {
		t.Fatalf("ArchiveSession after unpin failed: %v", err)
	}
}
