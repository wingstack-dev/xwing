package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func captureCmdStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := fn()
	_ = w.Close()
	os.Stdout = orig
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String(), runErr
}

func TestSessionCatalogIncludesTicketsPullRequestsHoldsAndPinned(t *testing.T) {
	repo := archiveCLIHome(t)
	s := activeCLIEnvironment(t, repo, "enriched")
	if _, err := env.Annotate(s.ID, []string{"BW-11", "BW-22"}, []string{"org/repo#42"}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := env.SetLinkTitles(s.ID, map[string]string{"BW-11": "First ticket"}, map[string]string{"org/repo#42": "Perf PR"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.RegisterHold(s.ID, pinHoldOwner, pinHoldKey, defaultPinHoldLabel, ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := env.RegisterHold(s.ID, "weavewing", "thread-abc", "Work thread", "detail-1"); err != nil {
		t.Fatal(err)
	}

	legacyTicketSession, _, err := env.CreateSession("ticket-only", "BW-33", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}

	out, err := captureCmdStdout(t, func() error { return cmdEnvList([]string{"--sessions", "-o", "json"}) })
	if err != nil {
		t.Fatal(err)
	}
	records := map[string]catalogEnvironment{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var r catalogEnvironment
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("parse catalog line %q: %v", line, err)
		}
		records[r.ID] = r
	}

	got := records[s.ID]
	if got.Ticket != "BW-11" || len(got.Tickets) != 2 || got.Tickets[0].Title != "First ticket" || got.Tickets[1].Value != "BW-22" {
		t.Fatalf("tickets = %+v", got)
	}
	if len(got.PullRequests) != 1 || got.PullRequests[0].Value != "org/repo#42" || got.PullRequests[0].Title != "Perf PR" {
		t.Fatalf("pull_requests = %+v", got)
	}
	if !got.Pinned || len(got.Holds) != 2 {
		t.Fatalf("pinned/holds = pinned=%v holds=%+v", got.Pinned, got.Holds)
	}
	if got.Holds[0].SessionID != s.ID || got.Holds[0].Owner != pinHoldOwner || got.Holds[0].Key != pinHoldKey || got.Holds[1].SessionID != s.ID || got.Holds[1].Owner != "weavewing" || got.Holds[1].Detail != "detail-1" {
		t.Fatalf("holds order/fields = %+v", got.Holds)
	}

	ticketOnly := records[legacyTicketSession.ID]
	if ticketOnly.Ticket != "BW-33" || len(ticketOnly.Tickets) != 1 || ticketOnly.Tickets[0].Value != "BW-33" {
		t.Fatalf("primary ticket backfill = %+v", ticketOnly)
	}
	if ticketOnly.Pinned || len(ticketOnly.Holds) != 0 || len(ticketOnly.PullRequests) != 0 {
		t.Fatalf("unexpected holds/prs on ticket-only env: %+v", ticketOnly)
	}

	if err := os.WriteFile(filepath.Join(env.HoldsRoot(), s.ID+".json"), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCmdStdout(t, func() error { return cmdEnvList([]string{"--sessions", "-o", "json"}) }); err == nil {
		t.Fatal("corrupt hold file produced a partial catalog")
	}
}

func TestForegroundAppCommandRecordsCommitBoundEvent(t *testing.T) {
	repo := archiveCLIHome(t)
	manifest := "project: sample\nprofiles: [local]\ncommands:\n  test:\n    argv: [true]\n  lint:\n    argv: [false]\n"
	if err := os.WriteFile(filepath.Join(repo, ".xwing-env.yaml"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "add", ".xwing-env.yaml")
	gitForEnvCLI(t, repo, "commit", "-m", "add project manifest")

	s := activeCLIEnvironment(t, repo, "app-events")
	wt := s.Repositories[0].Path
	wantHead, _, ok := env.InspectWorktreeState(wt)
	if !ok || wantHead == "" {
		t.Fatalf("InspectWorktreeState(%s) failed", wt)
	}

	if err := cmdProjectAction("test", []string{"--session", s.ID, "-o", "plain"}); err != nil {
		t.Fatalf("app test: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt, "dirty.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdProjectAction("run", []string{"--session", s.ID, "--command", "lint", "-o", "plain"}); err == nil {
		t.Fatal("app run --command lint unexpectedly succeeded")
	}

	events, err := env.ReadEvents(s.ID, env.ManifestActivity(s).Add(-1), 0)
	if err != nil {
		t.Fatal(err)
	}
	var cmdEvents []env.Event
	for _, ev := range events {
		if ev.Type == "app.command" {
			cmdEvents = append(cmdEvents, ev)
		}
	}
	if len(cmdEvents) != 2 {
		t.Fatalf("app.command events = %+v, want 2", cmdEvents)
	}
	latest := cmdEvents[0]
	if latest.Repository != s.Repositories[0].Name || latest.Details["verb"] != "run" || latest.Details["command"] != "lint" ||
		latest.Details["head_revision"] != wantHead || latest.Details["dirty"] != "true" || latest.Details["exit_code"] != "1" || latest.Details["duration_ms"] == "" {
		t.Fatalf("latest app.command = %+v", latest)
	}
	first := cmdEvents[1]
	if first.Repository != s.Repositories[0].Name || first.Details["verb"] != "test" || first.Details["command"] != "test" ||
		first.Details["head_revision"] != wantHead || first.Details["dirty"] != "false" || first.Details["exit_code"] != "0" || first.Details["duration_ms"] == "" {
		t.Fatalf("first app.command = %+v", first)
	}
}
