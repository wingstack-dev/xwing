package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"github.com/wingstack-dev/xwing/internal/candidate"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/processowner"
)

func legacyCatalogFixture(t *testing.T) (env.Session, candidate.Store, candidate.Record, string) {
	t.Helper()
	home := tempHome(t)
	s, _, err := env.CreateSession("legacy-fixture", "", "off", "deny")
	if err != nil {
		t.Fatal(err)
	}
	root := env.SessionPath(s.ID)
	source := filepath.Join(root, "fixture")
	if err = os.MkdirAll(source, 0o700); err != nil {
		t.Fatal(err)
	}
	s.Repositories = []env.RepositoryState{{Name: "fixture", Path: source, Source: source, Branch: "main"}}
	data, _ := json.Marshal(s)
	if err = os.WriteFile(filepath.Join(root, ".xwing"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := candidateStore()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(store.Root, s.ID, "bitwing")
	binary := filepath.Join(dir, "generations", "fixture", "bitwing")
	private := filepath.Join(dir, "bin")
	for _, path := range []string{filepath.Dir(binary), private, store.LauncherDir} {
		if err = os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	marker := filepath.Join(home, "legacy-manager-executed")
	managerBody := []byte("#!/bin/sh\nprintf unsafe > '" + marker + "'\nexit 0\n")
	managerHash := sha256.Sum256(managerBody)
	digest := hex.EncodeToString(managerHash[:])
	manager := filepath.Join(store.Root, ".managers", digest, "xwing")
	if err = os.MkdirAll(filepath.Dir(manager), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(manager, managerBody, 0o700); err != nil {
		t.Fatal(err)
	}
	body := []byte("#!/bin/sh\nexit 0\n")
	hash := sha256.Sum256(body)
	if err = os.WriteFile(binary, body, 0o700); err != nil {
		t.Fatal(err)
	}
	r := candidate.Record{FormatVersion: 1, Kind: "candidate", Tool: "bitwing", SessionID: s.ID, SessionNumber: s.Number, Source: source, Profile: "bitwing", Generation: "fixture", ArtifactDigest: hex.EncodeToString(hash[:]), Manager: manager, ManagerDigest: digest, Binary: binary, Launcher: filepath.Join(store.LauncherDir, fmt.Sprintf("x-bitwing-%d", s.Number)), RuntimeRoot: filepath.Join(dir, "runtime"), Bin: private, Status: "ready"}
	launcher := fmt.Sprintf("#!/bin/sh\n# xwing candidate %s bitwing\nexport XWING_HOME='%s'\nexec '%s' tool run --session 'id:%s' --tool 'bitwing' -- \"$@\"\n", s.ID, filepath.Dir(store.Root), manager, s.ID)
	for _, path := range []string{r.Launcher, filepath.Join(private, r.Tool)} {
		if err = os.WriteFile(path, []byte(launcher), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	data, _ = json.Marshal(r)
	if err = os.WriteFile(filepath.Join(dir, "record.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	return s, store, r, marker
}

func TestLegacyCandidateRunRefusesBeforeRuntimeOrManagerExecution(t *testing.T) {
	s, store, r, marker := legacyCatalogFixture(t)
	for _, action := range []string{"run", "resolve"} {
		args := []string{"--session", s.ID, "--tool", r.Tool}
		if action == "run" {
			args = append(args, "--", "version", "--help")
		}
		if err := cmdToolCandidate(action, args); err == nil || !strings.Contains(err.Error(), "refresh") {
			t.Fatalf("%s accepted legacy candidate: %v", action, err)
		}
	}
	for _, path := range []string{marker, r.RuntimeRoot, filepath.Join(store.Root, s.ID, ".lock")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("legacy refusal created or executed %s: %v", path, err)
		}
	}
}

func TestInitFencesWithoutBuildingAndKeepsProfileAssignments(t *testing.T) {
	s, store, r, marker := legacyCatalogFixture(t)
	home, _ := os.UserHomeDir()
	t.Setenv("SHELL", "/bin/zsh")
	profile := filepath.Join(home, ".zshrc_profile")
	text := "export XWING_SOURCE_DIR=/custom/source\nif command -v xwing >/dev/null; then eval \"$(xwing config shell-init --shell zsh --output plain)\"; fi\n"
	if err := os.WriteFile(profile, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cmdInit([]string{"-o", "json"}); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(candidateSession(s), r.Tool, false)
	if err != nil || got.FormatVersion != 2 || got.RuntimeContract != candidate.LegacyRuntimeContract || got.Binary != r.Binary || got.Manager == r.Manager {
		t.Fatalf("fenced record: %+v %v", got, err)
	}
	if body, err := os.ReadFile(profile); err != nil || string(body) != text {
		t.Fatal("existing profile assignment or loader changed")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("legacy manager executed")
	}
	if _, err := os.Stat(r.RuntimeRoot); !os.IsNotExist(err) {
		t.Fatal("fence created product runtime")
	}
	if err := cmdToolCandidate("run", []string{"--session", s.ID, "--tool", r.Tool, "--", "version"}); err == nil {
		t.Fatal("fencing reauthorized legacy runtime")
	}
}

func TestFenceReportsBusyOrUnverifiedWithoutChangingBindings(t *testing.T) {
	s, store, r, marker := legacyCatalogFixture(t)
	before, _ := os.ReadFile(r.Launcher)
	unlock, err := store.Lock(candidateSession(s), false)
	if err != nil {
		t.Fatal(err)
	}
	busy := fenceCandidateManagers()
	unlock()
	if busy.PendingCount != 1 || busy.Fenced != 0 || busy.Pending[0].Reason != "session_busy" {
		t.Fatalf("busy summary: %+v", busy)
	}
	if err = os.MkdirAll(r.RuntimeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(r.RuntimeRoot, "invocation.json"), []byte("malformed"), 0o600); err != nil {
		t.Fatal(err)
	}
	unknown := fenceCandidateManagers()
	if unknown.PendingCount != 1 || unknown.Fenced != 0 {
		t.Fatalf("unverified summary: %+v", unknown)
	}
	if err = cmdToolCandidate("remove", []string{"--session", s.ID, "--tool", r.Tool}); err == nil {
		t.Fatal("unverified legacy runtime removed")
	}
	after, _ := os.ReadFile(r.Launcher)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("pending fence changed launcher")
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("legacy manager executed")
	}
}

func TestInitValidatesHelpModesAndArgumentsBeforeWrites(t *testing.T) {
	for _, args := range [][]string{{"--help", "--output", "invalid"}, {"--output="}, {"unexpected"}} {
		t.Run(strings.Join(args, "_"), func(t *testing.T) {
			home := tempHome(t)
			if err := cmdInit(args); err == nil {
				t.Fatal("invalid init accepted")
			}
			entries, err := os.ReadDir(home)
			if err != nil || len(entries) != 0 {
				t.Fatalf("invalid init wrote state: %v %v", entries, err)
			}
		})
	}
}

func TestFencePendingReferencesAreBounded(t *testing.T) {
	var r candidateFenceSummary
	for i := 0; i < 25; i++ {
		r.pending(env.Session{Number: i + 1, ID: fmt.Sprint(i + 1)}, "bitwing", "session_busy")
	}
	if r.PendingCount != 25 || len(r.Pending) != 10 || r.PendingOmitted != 15 {
		t.Fatalf("unbounded pending list: %+v", r)
	}
}

func TestLegacyCandidateListDoesNotCreateLocksOrRuntime(t *testing.T) {
	s, store, r, marker := legacyCatalogFixture(t)
	if err := cmdToolCandidate("list", []string{"--session", s.ID, "-o", "json"}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{marker, r.RuntimeRoot, filepath.Join(store.Root, s.ID, ".lock")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("inspection changed %s: %v", path, err)
		}
	}
}

func TestFenceReportsUnresolvableCatalogWithoutGuessingSession(t *testing.T) {
	s, _, r, marker := legacyCatalogFixture(t)
	if err := os.Remove(filepath.Join(env.SessionPath(s.ID), ".xwing")); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(r.Launcher)
	result := fenceCandidateManagers()
	if result.PendingCount != 1 || result.Fenced != 0 || result.Pending[0].SessionID != s.ID || result.Pending[0].Reason != "session_unresolved" {
		t.Fatalf("orphan catalog: %+v", result)
	}
	after, _ := os.ReadFile(r.Launcher)
	if string(before) != string(after) {
		t.Fatal("orphan launcher changed")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("orphan manager executed")
	}
}

func TestIncompleteCleanupTakesPrecedenceOverPayloadExit(t *testing.T) {
	err := candidateRunError(errors.Join(&processowner.ExitError{Code: 7, Signal: int(syscall.SIGTERM)}, &processowner.IncompleteError{RecordPath: "/private/owner.json", Reason: "no acknowledgement"}))
	var result *candidateExitError
	if !errors.As(err, &result) || result.code != 2 || result.signal != 0 {
		t.Fatalf("incomplete cleanup hidden by payload status: %v", err)
	}
	err = candidateRunError(&processowner.ExitError{Code: 143, Signal: int(syscall.SIGTERM)})
	if !errors.As(err, &result) || result.code != 143 || result.signal != syscall.SIGTERM {
		t.Fatalf("payload signal lost: %v", err)
	}
}

func TestOldCatalogCannotClaimProtectedRetirementWithNewField(t *testing.T) {
	s, _, r, _ := legacyCatalogFixture(t)
	r.RuntimeContract = candidate.CurrentRuntimeContract
	if got := runtimeSpec(s, r).RuntimeContract; got != candidate.LegacyRuntimeContract {
		t.Fatalf("old format claimed protected retirement: %d", got)
	}
}

func TestFenceReportsBusyFirstInstallWithoutRecord(t *testing.T) {
	session, store, record, _ := legacyCatalogFixture(t)
	path := filepath.Join(store.Root, session.ID, record.Tool, "record.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(record.Launcher); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(record.Bin, record.Tool)); err != nil {
		t.Fatal(err)
	}
	unlock, err := store.Lock(candidateSession(session), true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	result := fenceCandidateManagers()
	if result.PendingCount == 0 {
		t.Fatalf("fence claimed completion while first installer held the catalog lock: %+v", result)
	}
}
