package candidate

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner"
	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func pendingFixture(t *testing.T) (Store, Session, PendingInstall) {
	t.Helper()
	s, session, source := fixture(t)
	stage := filepath.Join(s.Root, session.ID, "bitwing", "generations", "g-pending")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	p := PendingInstall{Version: 1, SessionID: session.ID, Tool: "bitwing", Source: source, Profile: "bitwing", Stage: stage, Owner: processowner.Reference{Path: filepath.Join(s.installOwnerRoot(), "missing.json"), Scope: installScope(session, "bitwing", stage)}}
	if err := s.registerPending(session, p); err != nil {
		t.Fatal(err)
	}
	return s, session, p
}

func TestRetireCompletedInstallerKeepsPublishedArtifact(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	published, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(s.Root, session.ID, "bitwing", "generations", "g-completed-attempt")
	if err = os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", "exit 0")
	cmd.Dir = source
	options := processowner.Options{Root: s.installOwnerRoot(), Scope: installScope(session, "bitwing", stage), Register: func(ref processowner.Reference) error {
		return s.registerPending(session, PendingInstall{Version: 1, SessionID: session.ID, Tool: "bitwing", Source: source, Profile: "bitwing", Stage: stage, Owner: ref})
	}}
	if err = processowner.Run(context.Background(), cmd, options); err != nil {
		t.Fatal(err)
	}
	if err = s.RetirePending(context.Background(), session, "bitwing"); err != nil {
		t.Fatal(err)
	}
	if p, err := s.Pending(session, "bitwing"); err != nil || p != nil {
		t.Fatalf("completed marker not retired: %+v %v", p, err)
	}
	if _, err = os.Stat(stage); !os.IsNotExist(err) {
		t.Fatalf("completed attempt stage not removed: %v", err)
	}
	if _, err = os.Stat(published.Binary); err != nil {
		t.Fatal("previous published artifact removed")
	}
}

func TestPendingOnlyInstallRemainsDiscoverableAndCannotBeForgotten(t *testing.T) {
	s, session, p := pendingFixture(t)
	r, err := s.Load(session, p.Tool, false)
	if err != nil || r.Kind != "pending_install" || r.Binary != "" || r.PendingInstall == nil || r.Status != "cleanup_unverified" {
		t.Fatalf("pending-only catalog: %+v %v", r, err)
	}
	rows, err := s.List(session, false)
	if err != nil || len(rows) != 1 {
		t.Fatalf("pending-only list: %v %v", rows, err)
	}
	ids, err := s.RecordedSessions()
	if err != nil || len(ids) != 1 || ids[0] != session.ID {
		t.Fatalf("pending discovery: %v %v", ids, err)
	}
	if err = s.Remove(session, p.Tool); err == nil {
		t.Fatal("unverified install was forgotten")
	}
	if _, _, err = s.Fence(session, p.Tool); err == nil {
		t.Fatal("unverified install was fenced as idle")
	}
	if err = s.RetirePending(context.Background(), session, p.Tool); err == nil {
		t.Fatal("missing owner record was treated as cleanup proof")
	}
	if _, err = os.Stat(p.Stage); err != nil {
		t.Fatal("unverified staging was deleted")
	}
	if current, err := s.Pending(session, p.Tool); err != nil || current == nil {
		t.Fatal("unverified ownership marker was deleted")
	}
}

func TestPendingInstallRejectsCrossAttemptOwnerReference(t *testing.T) {
	s, session, p := pendingFixture(t)
	p.Owner.Scope = installScope(session, p.Tool, filepath.Join(filepath.Dir(p.Stage), "different-attempt"))
	path, _ := s.pendingPath(session, p.Tool)
	if err := atomicJSON(path, p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pending(session, p.Tool); err == nil {
		t.Fatal("cross-attempt owner reference accepted")
	}
	if err := s.RetirePending(context.Background(), session, p.Tool); err == nil {
		t.Fatal("cross-attempt owner cleanup accepted")
	}
	if _, err := os.Stat(p.Stage); err != nil {
		t.Fatal("foreign owner reference deleted staging")
	}
}
