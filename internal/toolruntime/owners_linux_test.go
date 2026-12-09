//go:build linux

package toolruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

func TestUnverifiedOwnerBlocksRunAndRetirement(t *testing.T) {
	s := fixture(t, "bitwing", "echo must-not-run\n")
	ref := processowner.Reference{Path: filepath.Join(ownerRoot(s), "missing.json"), Scope: ownerScope(s)}
	if err := registerOwner(s, "foreground", ref); err != nil {
		t.Fatal(err)
	}
	description, describeErr := Describe(s)
	if describeErr != nil || description.Activity != "unverified" || description.OwnerProblem == "" {
		t.Fatalf("unverified ownership hidden by inspection: %+v %v", description, describeErr)
	}
	var out bytes.Buffer
	err := Run(context.Background(), s, []string{"version"}, nil, &out, io.Discard)
	var incomplete *processowner.IncompleteError
	if !errors.As(err, &incomplete) || out.Len() != 0 {
		t.Fatalf("unverified run: %v %q", err, out.String())
	}
	if err = Stop(s); !errors.As(err, &incomplete) {
		t.Fatalf("unverified retirement: %v", err)
	}
	if _, err = os.Stat(activeOwnerPath(s, ref)); err != nil {
		t.Fatalf("ownership registration lost: %v", err)
	}
}

func TestForegroundRegistrationsKeepBothNestedOwners(t *testing.T) {
	s := fixture(t, "bitwing", "exit 0\n")
	first := processowner.Reference{Path: filepath.Join(ownerRoot(s), "first.json"), Scope: ownerScope(s)}
	second := processowner.Reference{Path: filepath.Join(ownerRoot(s), "second.json"), Scope: ownerScope(s)}
	for _, ref := range []processowner.Reference{first, second} {
		if err := registerOwner(s, "foreground", ref); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := readActiveOwners(s)
	if err != nil || len(entries) != 2 {
		t.Fatalf("nested ownership overwritten: %+v %v", entries, err)
	}
	if err = forgetOwner(s, second); err != nil {
		t.Fatal(err)
	}
	entries, err = readActiveOwners(s)
	if err != nil || len(entries) != 1 || entries[0].Reference != first {
		t.Fatalf("enclosing ownership lost: %+v %v", entries, err)
	}
}

func TestServiceRegistrationRecoversBeforeDashboardReceipt(t *testing.T) {
	s := dashboardFixture(t)
	environment, err := Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(s.Binary, "wingd", "run")
	cmd.Env = environment
	cmd.Dir = workingDir(s)
	p, info, err := startManaged(context.Background(), s, cmd, "service-dashboard")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	defer func() {
		if err := Stop(s); err != nil {
			t.Error(err)
		}
	}()
	if got := describeDashboard(s); got.State != "unknown" {
		t.Fatalf("missing receipt hid registered service: %+v", got)
	}
	if err = Stop(s); err != nil {
		t.Fatal(err)
	}
	if alive, e := ownedServiceAlive(info); e != nil || alive {
		t.Fatalf("registered owner survived recovery: %v %v", alive, e)
	}
	if got := describeDashboard(s); got.State != "stopped" {
		t.Fatalf("recovered state: %+v", got)
	}
	entries, err := readActiveOwners(s)
	if err != nil || len(entries) != 0 {
		t.Fatalf("completed registrations remain: %+v %v", entries, err)
	}
}

func TestZeroPIDCannotHideForeignProtectedOwner(t *testing.T) {
	first, second := dashboardFixture(t), dashboardFixture(t)
	dashboardCommand(t, first, "start")
	dashboardCommand(t, second, "start")
	original, err := readDashboard(first)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := readDashboard(second)
	if err != nil {
		t.Fatal(err)
	}
	malformed := original
	malformed.Daemon.PID = 0
	malformed.Daemon.Owner = foreign.Daemon.Owner
	if err = writeDashboard(first, malformed); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := writeDashboard(first, original); err != nil {
			t.Error(err)
		}
	}()
	if err = Stop(first); err == nil {
		t.Fatal("zero PID authorized foreign cleanup")
	}
	for _, info := range []processInfo{original.Daemon, foreign.Daemon} {
		if alive, e := ownedServiceAlive(info); e != nil || !alive {
			t.Fatalf("rejected metadata changed a service: %v %v", alive, e)
		}
	}
}

func TestEarlyDaemonExitClosesController(t *testing.T) {
	s := dashboardFixture(t)
	environment, err := Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(s.RuntimeRoot, "home", ".sparkwing", "test-daemon"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, _, err = startDaemon(context.Background(), s, environment); err == nil {
		t.Fatal("fixture did not fail")
	}
	runtime.GC()
	oldGC := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(oldGC)
	before, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, _, err = startDaemon(context.Background(), s, environment); err == nil {
			t.Fatal("fixture did not fail")
		}
	}
	after, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatal(err)
	}
	if len(after) > len(before)+1 {
		t.Fatalf("early daemon failures retained controller descriptors: before=%d after=%d", len(before), len(after))
	}
}

func TestRetirementReleasesOwnerFromPreviousBoot(t *testing.T) {
	s := fixture(t, "bitwing", "exit 0\n")
	if _, err := Prepare(s); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	ref := processowner.Reference{Path: filepath.Join(ownerRoot(s), id+".json"), Scope: ownerScope(s)}
	saved := map[string]any{"version": 1, "id": id, "scope": ref.Scope, "token": strings.Repeat("b", 64), "owner_birth": "1", "boot": "previous-boot", "status": map[string]any{"owner_pid": os.Getpid(), "phase": "running"}}
	data, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ownerRoot(s), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ref.Path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := registerOwner(s, "foreground", ref); err != nil {
		t.Fatal(err)
	}
	if err := Stop(s); err != nil {
		t.Fatal(err)
	}
	entries, err := readActiveOwners(s)
	if err != nil || len(entries) != 0 {
		t.Fatalf("stale registration remains: %+v %v", entries, err)
	}
	if err := Stop(s); err != nil {
		t.Fatalf("repeated retirement: %v", err)
	}
}
