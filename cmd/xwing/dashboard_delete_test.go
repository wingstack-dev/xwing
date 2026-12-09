package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestDashboardDeleteRequiresExplicitConfirmation(t *testing.T) {
	values := url.Values{"action": {"delete"}, "session": {"identity"}}
	for _, confirmation := range []string{"", "delete", "identity"} {
		values.Set("confirmation", confirmation)
		if _, err := dashboardActionArgs(values); err == nil {
			t.Fatalf("accepted confirmation %q", confirmation)
		}
	}
	values.Set("confirmation", "DELETE")
	values.Set("discard-work", "true")
	args, err := dashboardActionArgs(values)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	if got != "env delete --confirm=identity --discard-work --session=id:identity -o json" {
		t.Fatal(got)
	}
	stop, err := dashboardActionArgs(url.Values{"action": {"stop-apps"}, "session": {"identity"}})
	if err != nil || strings.Join(stop, " ") != "app stop --all --session=id:identity -o json" {
		t.Fatalf("stop: %v %v", stop, err)
	}
}

func TestDashboardDeletePreviewCancellationReleasesState(t *testing.T) {
	binary := buildXwing(t)
	_, session := closeFixture(t)
	shim := t.TempDir()
	marker := filepath.Join(shim, "started")
	if err := os.WriteFile(filepath.Join(shim, "git"), []byte("#!/bin/sh\nprintf started > \"$XWING_PREVIEW_MARKER\"\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XWING_PREVIEW_MARKER", marker)
	s := dashboardTestServer(t)
	s.previewBinary = binary
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "http://localhost/delete-preview?session="+session.ID, nil).WithContext(ctx))
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			<-done
			t.Fatal("preview did not reach Git")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("canceled preview retained its process/state lock")
	}
	select {
	case s.state <- struct{}{}:
		<-s.state
	default:
		t.Fatal("preview kept state lock")
	}
}

func TestDashboardDeletePreviewShowsBlockersWithoutChangingWorkspace(t *testing.T) {
	repo := archiveCLIHome(t)
	s, _, err := env.CreateSession("delete-preview", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err = env.AddRepository(s.ID, repo, "delete-preview", "main")
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(s.Repositories[0].Path, "unsaved.txt")
	if err := os.WriteFile(work, []byte("preserve me"), 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := filepath.Join(env.SessionPath(s.ID), ".xwing")
	before, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	binary := buildXwing(t)
	h, err := newDashboardHandler()
	if err != nil {
		t.Fatal(err)
	}
	h.(*dashboardServer).previewBinary = binary
	for _, discard := range []bool{false, true} {
		query := "http://localhost/delete-preview?session=" + s.ID
		if discard {
			query += "&discard=true"
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, query, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%d: %s", w.Code, w.Body.String())
		}
		var preview env.DeleteReport
		if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil {
			t.Fatal(err)
		}
		if preview.ID != s.ID || len(preview.Worktrees) != 1 || !preview.Worktrees[0].Untracked {
			t.Fatalf("preview: %+v", preview)
		}
		if !discard && len(preview.Blockers) == 0 {
			t.Fatal("missing unsaved-work blocker")
		}
		if discard && len(preview.Blockers) != 0 {
			t.Fatalf("discard blockers: %v", preview.Blockers)
		}
	}
	after, err := os.ReadFile(manifest)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("preview changed manifest: %v", err)
	}
	if data, err := os.ReadFile(work); err != nil || string(data) != "preserve me" {
		t.Fatalf("preview changed work: %v", err)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "http://foreign.example/delete-preview?session="+s.ID, nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("foreign preview: %d", w.Code)
	}
}
