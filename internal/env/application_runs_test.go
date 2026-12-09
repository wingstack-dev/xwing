package env

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/apprun"
)

func TestArchivePreservesEnvironmentWithUnknownRunOwnership(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("uncertain", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(ApplicationRunsRoot(), session.ID, "unknown-run", "record.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	record := apprun.Record{Version: 1, ID: "unknown-run", Name: "api", SessionID: session.ID, Status: apprun.StatusUnknown}
	data, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ArchiveSession(session.ID); err == nil || !strings.Contains(err.Error(), "unknown") {
		t.Fatalf("uncertain process ownership allowed archival: %v", err)
	}
	if _, err := os.Stat(SessionPath(session.ID)); err != nil {
		t.Fatal(err)
	}
}
