package candidate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner"
	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func TestFenceRejectsSymlinkedPrivateBin(t *testing.T) {
	processownertest.Require(t)
	store, session, record := legacyFixture(t)
	old, err := os.ReadFile(filepath.Join(record.Bin, record.Tool))
	if err != nil {
		t.Fatal(err)
	}
	foreign := t.TempDir()
	foreignLauncher := filepath.Join(foreign, record.Tool)
	if err = os.WriteFile(foreignLauncher, old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(record.Bin, record.Bin+"-retained"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(foreign, record.Bin); err != nil {
		t.Fatal(err)
	}
	manager := filepath.Join(t.TempDir(), "manager")
	write(t, manager, "#!/bin/sh\nexit 42\n", 0o700)
	store.Manager = manager
	unlock, err := store.Lock(session, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, _, err = store.Fence(session, record.Tool)
	after, readErr := os.ReadFile(foreignLauncher)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err == nil || string(after) != string(old) {
		t.Fatalf("fence traversed symlinked bin: err=%v changed=%v", err, string(after) != string(old))
	}
}

func TestFenceRejectsSymlinkedGlobalDirectory(t *testing.T) {
	processownertest.Require(t)
	store, session, record := legacyFixture(t)
	old, err := os.ReadFile(record.Launcher)
	if err != nil {
		t.Fatal(err)
	}
	foreign := t.TempDir()
	foreignLauncher := filepath.Join(foreign, filepath.Base(record.Launcher))
	if err = os.WriteFile(foreignLauncher, old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(filepath.Dir(record.Launcher), filepath.Dir(record.Launcher)+"-retained"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(foreign, filepath.Dir(record.Launcher)); err != nil {
		t.Fatal(err)
	}
	manager := filepath.Join(t.TempDir(), "manager")
	write(t, manager, "#!/bin/sh\nexit 42\n", 0o700)
	store.Manager = manager
	unlock, err := store.Lock(session, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	_, _, err = store.Fence(session, record.Tool)
	after, readErr := os.ReadFile(foreignLauncher)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if err == nil || string(after) != string(old) {
		t.Fatalf("fence traversed symlinked bin: err=%v changed=%v", err, string(after) != string(old))
	}
}

func TestPendingRetirementCannotRetargetStageByBasename(t *testing.T) {
	processownertest.Require(t)
	store, session, pending := pendingFixture(t)
	path, _ := store.pendingPath(session, pending.Tool)
	options := processowner.Options{Root: store.installOwnerRoot(), Scope: pending.Owner.Scope, Register: func(ref processowner.Reference) error { pending.Owner = ref; return atomicJSON(path, pending) }}
	if err := processowner.Run(context.Background(), exec.Command("true"), options); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(filepath.Dir(pending.Stage), "other-generation", filepath.Base(pending.Stage))
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(other, "keep")
	write(t, sentinel, "not the registered attempt", 0o600)
	pending.Stage = other
	if err := atomicJSON(path, pending); err != nil {
		t.Fatal(err)
	}
	err := store.RetirePending(context.Background(), session, pending.Tool)
	if _, statErr := os.Stat(sentinel); err == nil || statErr != nil {
		t.Fatalf("owner scope for original stage authorized other stage: err=%v sentinel=%v", err, statErr)
	}
}

func TestRemoveRejectsSymlinkedPrivateBin(t *testing.T) {
	processownertest.Require(t)
	store, session, record := legacyFixture(t)
	old, err := os.ReadFile(filepath.Join(record.Bin, record.Tool))
	if err != nil {
		t.Fatal(err)
	}
	foreign := t.TempDir()
	foreignLauncher := filepath.Join(foreign, record.Tool)
	if err = os.WriteFile(foreignLauncher, old, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(record.Bin, record.Bin+"-retained"); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(foreign, record.Bin); err != nil {
		t.Fatal(err)
	}
	unlock, err := store.Lock(session, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	err = store.Remove(session, record.Tool)
	if _, e := os.Stat(record.Launcher); e != nil {
		t.Fatalf("global launcher changed before refusal: %v", e)
	}
	after, readErr := os.ReadFile(foreignLauncher)
	if err == nil || readErr != nil || string(after) != string(old) {
		t.Fatalf("remove crossed symlinked bin: err=%v foreign=%v", err, readErr)
	}
}
