package main

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestDashboardActionsKeepArgumentsLiteralAndRemovalGuarded(t *testing.T) {
	values := url.Values{"action": {"remove"}, "session": {"--force"}, "force": {"true"}}
	args, err := dashboardActionArgs(values)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"env", "remove", "--session=--force", "-o", "json"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("args=%q", args)
	}
	var session, output string
	force := false
	if _, err := extractFlags(args[2:], map[string]*string{"session": &session, "o": &output}, map[string]*bool{"force": &force}); err != nil {
		t.Fatal(err)
	}
	if session != "--force" || force {
		t.Fatal("value escaped its argument")
	}
	for _, values := range []url.Values{
		{"action": {"exec"}, "command": {"sh"}},
		{"action": {"app-start"}, "session": {"1"}, "command": {"check"}},
		{"action": {"remove"}, "session": {"1", "2"}},
		{"action": {"rename"}, "session": {"1"}, "name": {"bad\nname"}},
	} {
		if _, err := dashboardActionArgs(values); err == nil {
			t.Fatalf("accepted %v", values)
		}
	}
}

func TestDashboardActionLifecycleUsesCLIContract(t *testing.T) {
	archiveCLIHome(t)
	binary := buildXwing(t)
	run := func(values url.Values) {
		t.Helper()
		args, err := dashboardActionArgs(values)
		if err != nil {
			t.Fatal(err)
		}
		if output, err := exec.Command(binary, args...).CombinedOutput(); err != nil {
			t.Fatalf("%q: %v\n%s", args, err, output)
		}
	}
	run(url.Values{"action": {"create"}, "name": {"dashboard-lifecycle"}})
	s, err := env.FindSession("dashboard-lifecycle")
	if err != nil {
		t.Fatal(err)
	}
	run(url.Values{"action": {"rename"}, "session": {s.ID}, "name": {"dashboard-renamed"}})
	run(url.Values{"action": {"archive"}, "session": {s.ID}})
	run(url.Values{"action": {"restore"}, "session": {s.ID}})
	run(url.Values{"action": {"remove"}, "session": {s.ID}})
	if _, err := env.FindSession(s.ID); err == nil {
		t.Fatal("removed session still exists")
	}
}

func TestDashboardRemovalCannotForceDirtyWorktree(t *testing.T) {
	repo := archiveCLIHome(t)
	binary := buildXwing(t)
	s, _, err := env.CreateSession("--force", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err = env.AddRepository(s.ID, repo, "dashboard-guard", "main")
	if err != nil {
		t.Fatal(err)
	}
	dirty := filepath.Join(s.Repositories[0].Path, "untracked.txt")
	if err := os.WriteFile(dirty, []byte("keep my work"), 0o600); err != nil {
		t.Fatal(err)
	}
	args, err := dashboardActionArgs(url.Values{"action": {"remove"}, "session": {"--force"}, "force": {"true"}})
	if err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(binary, args...).CombinedOutput()
	if err == nil || !strings.Contains(string(output), "uncommitted") {
		t.Fatalf("expected dirty-work refusal: %v %s", err, output)
	}
	if data, err := os.ReadFile(dirty); err != nil || string(data) != "keep my work" {
		t.Fatalf("dirty work was touched: %q %v", data, err)
	}
}
