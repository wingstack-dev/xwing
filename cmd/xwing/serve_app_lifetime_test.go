package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestServeAppSurvivesDashboardRestartAndStop(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed ownership requires Linux")
	}
	repo := archiveCLIHome(t)
	session, _, err := env.CreateSession("dashboard-app", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = env.AddRepository(session.ID, repo, "dashboard-app", "main")
	if err != nil {
		t.Fatal(err)
	}
	declaration := "project: dashboard-app\nprofiles: [local]\ncommands:\n  wait:\n    argv: [sleep, '300']\n"
	if err := os.WriteFile(filepath.Join(session.Repositories[0].Path, ".xwing-env.yaml"), []byte(declaration), 0o600); err != nil {
		t.Fatal(err)
	}
	binary, root := buildXwing(t), env.Home()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if _, err := appRunStore().StopSession(ctx, session.ID); err != nil {
			t.Errorf("stop fixture apps: %v", err)
		}
		runServeBinary(t, binary, root, "serve", "stop")
	})
	report := requireServeReport(t, binary, root, 0, "serve", "start", "--addr", "127.0.0.1:0")
	base := "http://" + report.Bind
	client := &http.Client{Timeout: 10 * time.Second}
	response, err := client.Get(base + "/?session=" + session.ID + "&tab=apps")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	token := regexp.MustCompile(`name="csrf" value="([^"]+)"`).FindSubmatch(body)
	if len(token) < 2 {
		t.Fatalf("dashboard omitted action token: status %d", response.StatusCode)
	}
	page, err := dashboardRead(context.Background(), url.Values{"session": {session.ID}, "tab": {"apps"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Selected.Commands) != 1 {
		t.Fatalf("commands: %+v", page.Selected.Commands)
	}
	command := page.Selected.Commands[0]
	response, err = client.PostForm(base+"/actions", url.Values{"csrf": {string(token[1])}, "action": {"app-start"}, "session": {session.ID}, "repo": {command.Repository}, "command": {command.Name}})
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("start action status %d", response.StatusCode)
	}
	jobURL := base + "/jobs/" + response.Request.URL.Query().Get("job")
	deadline := time.Now().Add(15 * time.Second)
	for {
		runs, err := appRunStore().List(session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) == 1 && runs[0].Status == "running" {
			break
		}
		if time.Now().After(deadline) {
			response, err := client.Get(jobURL)
			if err != nil {
				t.Fatalf("app never started: %v", err)
			}
			body, _ := io.ReadAll(response.Body)
			response.Body.Close()
			t.Fatalf("app never started: %s", body)
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, action := range []string{"restart", "stop"} {
		requireServeReport(t, binary, root, 0, "serve", action)
		runs, err := appRunStore().List(session.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(runs) != 1 || runs[0].Status != "running" {
			t.Fatalf("dashboard %s ended independent app: %+v", action, runs)
		}
	}
}
