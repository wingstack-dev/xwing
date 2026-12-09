package env

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/candidate"
	"github.com/wingstack-dev/xwing/internal/processowner"
	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

func candidateFixture(t *testing.T) (Session, candidate.Store, candidate.Session, string) {
	t.Helper()
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	session, _, err := CreateSession("candidate-test", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepository(session.ID, source, "candidate-work", "")
	if err != nil {
		t.Fatal(err)
	}
	store := candidate.Store{Root: filepath.Join(Home(), "candidates"), LauncherDir: filepath.Join(t.TempDir(), "bin"), Manager: "/bin/true"}
	identity := candidate.Session{ID: session.ID, Number: session.Number, Root: SessionPath(session.ID)}
	return session, store, identity, session.Repositories[0].Path
}

func TestPendingOnlyInstallerGuardsEverySourceRetirement(t *testing.T) {
	session, store, _, path := candidateFixture(t)
	dir := filepath.Join(store.Root, session.ID, "bitwing")
	stage := filepath.Join(dir, "generations", "g-pending")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	pending := candidate.PendingInstall{Version: 1, SessionID: session.ID, Tool: "bitwing", Source: path, Profile: "bitwing", Stage: stage, Owner: processowner.Reference{Path: filepath.Join(store.Root, ".process-owners", "unknown.json"), Scope: session.ID + "/bitwing/install/g-pending"}}
	data, err := json.Marshal(pending)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "pending-install.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, retire := range map[string]func() error{
		"remove":     func() error { _, _, err := RemoveSession(session.ID, true, false); return err },
		"archive":    func() error { _, err := ArchiveSession(session.ID); return err },
		"repository": func() error { _, err := Remove(path, true, false); return err },
	} {
		t.Run(name, func(t *testing.T) {
			if err := retire(); err == nil || !strings.Contains(err.Error(), "candidate tools") {
				t.Fatalf("pending-only installer did not block retirement: %v", err)
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("source removed")
			}
		})
	}
	if err = os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err = Prune(path); err == nil || !strings.Contains(err.Error(), "candidate tools") {
		t.Fatalf("prune forgot pending installer: %v", err)
	}
	remaining, err := FindSession(session.ID)
	if err != nil || len(remaining.Repositories) != 1 {
		t.Fatalf("pending source membership lost: %+v %v", remaining, err)
	}
}

func TestCandidateLeasePreventsSourceRetirement(t *testing.T) {
	session, store, identity, path := candidateFixture(t)
	release, err := store.Lock(identity, false)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	for name, retire := range map[string]func() error{
		"remove":     func() error { _, _, err := RemoveSession(session.ID, true, false); return err },
		"archive":    func() error { _, err := ArchiveSession(session.ID); return err },
		"repository": func() error { _, err := Remove(path, true, false); return err },
	} {
		t.Run(name, func(t *testing.T) {
			if err := retire(); err == nil || !strings.Contains(err.Error(), "busy") {
				t.Fatalf("retirement did not report active candidate lease: %v", err)
			}
			if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
				t.Fatalf("source changed: %v", err)
			}
		})
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Prune(path); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("prune ignored candidate lease: %v", err)
	}
	remaining, err := FindSession(session.ID)
	if err != nil || len(remaining.Repositories) != 1 {
		t.Fatalf("prune dropped source record: %+v %v", remaining, err)
	}
}

func TestCandidateMustBeUnpublishedBeforeEnvironmentRemoval(t *testing.T) {
	processownertest.Require(t)
	session, store, identity, path := candidateFixture(t)
	release, err := store.Lock(identity, true)
	if err != nil {
		t.Fatal(err)
	}
	hook := projectenv.Tool{Install: []string{"sh", "-c", "printf '#!/bin/sh\\nexit 0\\n' > \"$XWING_TOOL_DEST\"; chmod 700 \"$XWING_TOOL_DEST\""}, Runtime: "bitwing"}
	record, err := store.Install(context.Background(), identity, path, "bitwing", hook, io.Discard)
	release()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := RemoveSession(session.ID, true, false); err == nil || !strings.Contains(err.Error(), "candidate tools") {
		t.Fatalf("published candidate did not guard removal: %v", err)
	}
	release, err = store.Lock(identity, true)
	if err != nil {
		t.Fatal(err)
	}
	err = store.Remove(identity, "bitwing")
	release()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := RemoveSession(session.ID, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(record.Binary); err != nil {
		t.Fatalf("retained candidate generation was deleted: %v", err)
	}
}
