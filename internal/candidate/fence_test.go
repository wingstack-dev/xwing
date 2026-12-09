package candidate

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func legacyFixture(t *testing.T) (Store, Session, Record) {
	t.Helper()
	s, session, source := fixture(t)
	r, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	r.FormatVersion, r.RuntimeContract = 1, 0
	dir, _ := s.toolDir(session, r.Tool)
	if err = atomicJSON(filepath.Join(dir, "record.json"), r); err != nil {
		t.Fatal(err)
	}
	return s, session, r
}

func TestFencePreservesArtifactAndLegacyRuntime(t *testing.T) {
	processownertest.Require(t)
	s, session, old := legacyFixture(t)
	if err := os.MkdirAll(old.RuntimeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(old.RuntimeRoot, "preserved-state")
	write(t, state, "do not rebuild or remove", 0o600)
	manager := filepath.Join(t.TempDir(), "protected-manager")
	write(t, manager, "#!/bin/sh\nexit 0\n", 0o700)
	s.Manager = manager
	unlock, err := s.Lock(session, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	r, changed, err := s.Fence(session, old.Tool)
	if err != nil || !changed {
		t.Fatalf("fence: %+v %v %v", r, changed, err)
	}
	if r.FormatVersion != 2 || r.RuntimeContract != LegacyRuntimeContract || !r.NeedsRefresh() {
		t.Fatalf("legacy runtime was reauthorized: %+v", r)
	}
	if r.Binary != old.Binary || r.Generation != old.Generation || r.Identity != old.Identity || r.ArtifactDigest != old.ArtifactDigest || r.RuntimeRoot != old.RuntimeRoot {
		t.Fatal("fence changed build or runtime identity")
	}
	if r.Manager == old.Manager {
		t.Fatal("manager was not replaced")
	}
	for _, path := range []string{r.Launcher, filepath.Join(r.Bin, r.Tool)} {
		body, e := os.ReadFile(path)
		if e != nil || !strings.Contains(string(body), r.Manager) || strings.Contains(string(body), old.Manager) {
			t.Fatalf("launcher not fenced: %s %v", path, e)
		}
	}
	if body, e := os.ReadFile(state); e != nil || string(body) != "do not rebuild or remove" {
		t.Fatal("runtime data changed")
	}
	if _, e := os.Stat(old.Manager); e != nil {
		t.Fatal("old retained manager removed")
	}
	loaded, e := s.Load(session, r.Tool, false)
	if e != nil || loaded.Status != "refresh_required" {
		t.Fatalf("legacy inspection: %+v %v", loaded, e)
	}
	if _, changed, e = s.Fence(session, r.Tool); e != nil || changed {
		t.Fatalf("fence not idempotent: %v %v", changed, e)
	}
	// safety: the retained v1 reader must reject before reaching any runtime cleanup.
	dir, _ := s.toolDir(session, r.Tool)
	body, e := os.ReadFile(filepath.Join(dir, "record.json"))
	if e != nil {
		t.Fatal(e)
	}
	var oldReader struct {
		FormatVersion int `json:"format_version"`
	}
	if e = json.Unmarshal(body, &oldReader); e != nil || oldReader.FormatVersion == 1 {
		t.Fatal("old reader would accept fenced record")
	}
}

func TestFenceRefusesChangedLauncherWithoutRebinding(t *testing.T) {
	processownertest.Require(t)
	s, session, r := legacyFixture(t)
	dir, _ := s.toolDir(session, r.Tool)
	before, _ := os.ReadFile(filepath.Join(dir, "record.json"))
	private, _ := os.ReadFile(filepath.Join(r.Bin, r.Tool))
	write(t, r.Launcher, "#!/bin/sh\necho user owned\n", 0o700)
	if _, _, err := s.Fence(session, r.Tool); err == nil {
		t.Fatal("changed launcher accepted")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "record.json"))
	child, _ := os.ReadFile(filepath.Join(r.Bin, r.Tool))
	if string(before) != string(after) || string(private) != string(child) {
		t.Fatal("failed fence changed existing binding")
	}
}

func TestFenceRollsBackLaunchersWhenRecordCannotPublish(t *testing.T) {
	processownertest.Require(t)
	if os.Geteuid() == 0 {
		t.Skip("directory write denial requires an unprivileged process")
	}
	s, session, r := legacyFixture(t)
	manager := filepath.Join(t.TempDir(), "new-manager")
	write(t, manager, "#!/bin/sh\nexit 0\n", 0o700)
	s.Manager = manager
	dir, _ := s.toolDir(session, r.Tool)
	before, _ := os.ReadFile(r.Launcher)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(dir, 0o700)
	if _, _, err := s.Fence(session, r.Tool); err == nil {
		t.Fatal("record publication unexpectedly succeeded")
	}
	for _, path := range []string{r.Launcher, filepath.Join(r.Bin, r.Tool)} {
		after, e := os.ReadFile(path)
		if e != nil || string(after) != string(before) {
			t.Fatalf("launcher rollback failed: %s %v", path, e)
		}
	}
	loaded, e := s.Load(session, r.Tool, false)
	if e != nil || loaded.Manager != r.Manager || loaded.FormatVersion != 1 {
		t.Fatalf("previous record changed: %+v %v", loaded, e)
	}
}

func TestCatalogReadLockLeavesFreshStoreAbsent(t *testing.T) {
	s, session, _ := fixture(t)
	unlock, err := s.ReadLock(session)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if _, err = os.Stat(s.Root); !os.IsNotExist(err) {
		t.Fatalf("read lock created state: %v", err)
	}
}
