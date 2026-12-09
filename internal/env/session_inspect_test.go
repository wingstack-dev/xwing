package env

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestInspectSessionsDoesNotMigrateLegacyOrRestoreArchives(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XWING_HOME", root)
	legacy := filepath.Join(root, "sessions", "legacy-id")
	archive := filepath.Join(SessionsRoot(), "8")
	for _, dir := range []string{legacy, archive, WorktreesRoot()} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for dir, body := range map[string]string{legacy: "version: 1\nid: legacy-id\nnumber: 7\nname: legacy\nticket: BW-1\n", archive: "version: 2\nid: archived-id\nnumber: 8\nname: archived\nstatus: archived\n"} {
		if err := os.WriteFile(filepath.Join(dir, ".xwing"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	snapshot := func() []string {
		var paths []string
		err := filepath.WalkDir(root, func(path string, _ os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			paths = append(paths, path)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return paths
	}
	before := snapshot()
	sessions, err := InspectSessions()
	if err != nil || len(sessions) != 1 {
		t.Fatalf("active sessions: %+v %v", sessions, err)
	}
	for _, ref := range []string{"legacy", "7", "BW-1", "id:legacy-id"} {
		s, err := InspectSession(ref)
		if err != nil || s.ID != "legacy-id" || s.Version != 2 {
			t.Fatalf("legacy reference %s: %+v %v", ref, s, err)
		}
		status, err := InspectSessionStatus(ref)
		if err != nil || status.ID != s.ID {
			t.Fatalf("legacy status %s: %+v %v", ref, status, err)
		}
	}
	if _, err = InspectSession("archived-id"); err == nil {
		t.Fatal("archive was implicitly restored or adopted")
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("inspection wrote state: before %v after %v", before, after)
	}
}

func TestInspectSessionsLeavesMissingRootsAbsent(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	t.Setenv("XWING_HOME", root)
	sessions, err := InspectSessions()
	if err != nil || len(sessions) != 0 {
		t.Fatalf("empty catalog: %v %v", sessions, err)
	}
	if _, err = InspectSession("missing"); err == nil {
		t.Fatal("missing reference resolved")
	}
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("inspection created root: %v", err)
	}
}
