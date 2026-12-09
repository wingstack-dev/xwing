package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

// fakeTool installs an executable named name that runs script, ahead of the
// real tools on PATH.
func fakeTool(t *testing.T, dir, name, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
}

func fakeToolPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func TestLinearTicketReadsTitleAndState(t *testing.T) {
	var authorization, variable string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		var body struct {
			Variables map[string]string `json:"variables"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		variable = body.Variables["id"]
		switch variable {
		case "ENG-1":
			_, _ = w.Write([]byte(`{"data":{"issue":{"title":"Index merge queue","state":{"name":"In Progress"}}}}`))
		case "ENG-2":
			_, _ = w.Write([]byte(`{"data":{"issue":null},"errors":[{"message":"Entity not found: Issue"}]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"errors":[{"message":"Authentication required"}]}`))
		}
	}))
	defer server.Close()
	title, status, err := linearTicket(server.URL, "lin_api_secret", "ENG-1")
	if err != nil || title != "Index merge queue" || status != "In Progress" {
		t.Fatalf("linear ticket = %q %q %v", title, status, err)
	}
	if authorization != "lin_api_secret" || variable != "ENG-1" {
		t.Fatalf("request sent authorization %q and id %q", authorization, variable)
	}
	for _, key := range []string{"ENG-2", "ENG-3"} {
		if _, _, err := linearTicket(server.URL, "lin_api_secret", key); err == nil {
			t.Errorf("%s: expected the API error to be reported", key)
		}
	}
}

func TestTicketDetailsChoosesTheConfiguredSource(t *testing.T) {
	tools := fakeToolPath(t)
	fakeTool(t, tools, "bitwing", `printf '{"title":"From bitwing","status":"in_flight"}'`)
	show := filepath.Join(t.TempDir(), "show")
	if err := os.WriteFile(show, []byte("#!/bin/sh\nprintf '{\"title\":\"Shown %s\",\"status\":\"open\"}' \"$1\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(linearAPIKey, "")
	cfg := config.Config{Trackers: map[string]config.Tracker{
		"CUS": {Kind: "custom", Link: "https://example.com/{key}", Show: []string{show, "{key}"}},
		"ENG": {Kind: "linear", Link: "https://linear.app/acme/issue/{key}"},
	}}
	for key, want := range map[string]string{"CUS-4": "Shown CUS-4", "BW-9": "From bitwing", "ENG-5": "", "not a key": ""} {
		title, _, err := ticketDetails(cfg, key)
		if err != nil || title != want {
			t.Errorf("%s: title %q, %v; want %q", key, title, err, want)
		}
	}
}

func TestSyncLinkTitlesRecordsTicketsAndDiscoveredPullRequests(t *testing.T) {
	tempHome(t)
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	tools := fakeToolPath(t)
	fakeTool(t, tools, "bitwing", `printf '{"title":"Fix the %s reaper","status":"in_flight"}' "$4"`)
	fakeTool(t, tools, "gh", `case "$2" in
list) printf '[{"url":"https://github.com/acme/widget/pull/7","title":"Reap expired leases"}]' ;;
view) printf '{"title":"Linked by hand"}' ;;
esac`)
	repo := workflowTestRepo(t)
	gitForEnvCLI(t, repo, "remote", "add", "origin", "git@github.com:acme/widget.git")
	session, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if session, _, err = env.AddRepository(session.ID, repo, "bw-3-reaper", ""); err != nil {
		t.Fatal(err)
	}
	session, err = annotateSession(immutableSessionRef(session.ID), []string{"BW-3"}, []string{"https://github.com/acme/widget/pull/2"}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(session.Tickets) != 1 || session.Tickets[0].Title != "Fix the BW-3 reaper" || session.PullRequests[0].Title != "Linked by hand" {
		t.Fatalf("annotation titles: %+v %+v", session.Tickets, session.PullRequests)
	}
	session, errs := syncLinkTitles(config.Config{}, session, linkSyncOptions{discover: true})
	if len(errs) != 0 || len(session.PullRequests) != 2 || session.PullRequests[1].Title != "Reap expired leases" {
		t.Fatalf("discovered pull requests: %+v %v", session.PullRequests, errs)
	}
	if got := switchRow(session, env.Lifecycle{}, false, "relative"); !strings.Contains(got, "Fix the BW-3 reap") {
		t.Errorf("an unnamed environment should show its ticket title: %q", got)
	}
	if got := rankSessions([]env.Session{session}, fieldsFor([]env.Session{session}), "expired leases"); len(got) != 1 {
		t.Errorf("pull request titles should be searchable")
	}
	fakeTool(t, tools, "bitwing", "exit 1")
	if session, _ = syncLinkTitles(config.Config{}, session, linkSyncOptions{refetch: true}); session.Tickets[0].Title != "Fix the BW-3 reaper" {
		t.Errorf("a failed lookup erased the recorded title: %+v", session.Tickets)
	}
}

func TestAnnotateSessionOfflineSkipsLookups(t *testing.T) {
	tempHome(t)
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	tools := fakeToolPath(t)
	marker := filepath.Join(t.TempDir(), "called")
	fakeTool(t, tools, "bitwing", "touch "+marker)
	session, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := annotateSession(immutableSessionRef(session.ID), []string{"BW-3"}, nil, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("offline annotation consulted bitwing")
	}
}

func TestBranchCommitSubjectsIndexesCommitsPastTheBase(t *testing.T) {
	repo := workflowTestRepo(t)
	base := gitOutOrFail(t, repo, "rev-parse", "HEAD")
	gitForEnvCLI(t, repo, "commit", "--allow-empty", "-m", "Teach the picker about commits")
	sessions := []env.Session{
		{ID: "with", Repositories: []env.RepositoryState{{Path: repo, BaseRevision: base}}},
		{ID: "missing", Repositories: []env.RepositoryState{{Path: filepath.Join(t.TempDir(), "gone"), Base: "main"}}},
	}
	fields := buildSwitchIndex(sessions).fields
	if got := rankSessions(sessions, fields, "picker commits"); len(got) != 1 || got[0].ID != "with" {
		t.Fatalf("commit subject search: %v", got)
	}
	if got := rankSessions(sessions, fields, "initial"); len(got) != 0 {
		t.Errorf("commits at or before the base should not be indexed: %v", got)
	}
	preview := derivedPreview(buildSwitchIndex(sessions).derived["with"])
	if !strings.Contains(preview, "not in the manifest") || !strings.Contains(preview, "  Teach the picker about commits\n") {
		t.Errorf("the preview should show indexed commit subjects under the divider:\n%s", preview)
	}
}

func TestSwitchSearchFindsAgentSessions(t *testing.T) {
	tempHome(t)
	session, err := env.CreateWorkspace("fixture", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CODE_SESSION_ID", "bea0f6c6-5d9a-4d43-add0-65e3054e1783")
	if _, err := env.RecordEvent(session.ID, "metadata.appended", "", nil); err != nil {
		t.Fatal(err)
	}
	sessions := []env.Session{session}
	index := buildSwitchIndex(sessions)
	if got := rankSessions(sessions, index.fields, "bea0f6c6"); len(got) != 1 {
		t.Fatalf("agent session IDs should be searchable")
	}
	if preview := derivedPreview(index.derived[session.ID]); !strings.Contains(preview, "resume: claude --resume bea0f6c6-5d9a-4d43-add0-65e3054e1783") {
		t.Fatalf("preview lacks the resume hint:\n%s", preview)
	}
}
