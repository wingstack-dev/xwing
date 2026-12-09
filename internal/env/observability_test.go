package env

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEventLogIsAppendOnlyAndCreatesStateContract(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	id := "event-session"
	if err := os.MkdirAll(SessionPath(id), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordEvent(id, "environment.created", "", map[string]string{"profile": "acme"}); err != nil {
		t.Fatal(err)
	}
	if _, err := RecordEvent(id, "branch.renamed", "api", map[string]string{"to": "feature/api"}); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEvents(id, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 2 || events[0].Type != "branch.renamed" || events[1].Type != "environment.created" {
		t.Fatalf("events = %+v", events)
	}
	for _, directory := range []string{"operations", "snapshots", "logs"} {
		if info, err := os.Stat(filepath.Join(GeneratedStatePath(id), directory)); err != nil || !info.IsDir() {
			t.Fatalf("generated state %s: %v", directory, err)
		}
	}
}

func TestReadEventsOrdersByInstantNotTimestampString(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	id := "ordering-session"
	if err := EnsureGeneratedState(id); err != nil {
		t.Fatal(err)
	}
	lines := "" +
		`{"id":"a","at":"2026-01-01T00:00:00.6Z","type":"metadata.appended"}` + "\n" +
		`{"id":"b","at":"2026-01-01T00:00:00.677178Z","type":"environment.restored"}` + "\n" +
		`{"id":"c","at":"2026-01-01T00:00:00.677178Z","type":"environment.entered"}` + "\n"
	if err := os.WriteFile(EventsPath(id), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	events, err := ReadEvents(id, time.Time{}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].ID != "c" || events[1].ID != "b" || events[2].ID != "a" {
		t.Fatalf("events = %+v", events)
	}
}
