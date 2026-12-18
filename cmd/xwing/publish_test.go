package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/env"
)

func TestPublishMixedDelivery(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XWING_CONFIG", filepath.Join(t.TempDir(), "config.yaml"))
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	root := t.TempDir()
	session, _, err := env.CreateSession("publish", "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	repos := make([]env.RepositoryState, 0, 2)
	for _, name := range []string{"a-personal", "b-employer"} {
		source := initWorkspaceRepoWithOrigin(t, filepath.Join(root, name), filepath.Join(root, name+".git"))
		mode := "fast-forward"
		if name == "b-employer" {
			mode = "pull-request"
		}
		manifest := "project: fixture\nprofiles: [local]\ncommands:\n  verify: {argv: [true]}\nlanding:\n  branch: main\n  verify: verify\n  push: true\n  delivery: " + mode + "\n  required_sections: [Summary, Validation]\n"
		writePublishFile(t, filepath.Join(source, ".xwing-env.yaml"), manifest, 0o644)
		writePublishFile(t, filepath.Join(source, ".github/PULL_REQUEST_TEMPLATE.md"), "## Summary\n<!-- Fill this -->\n## Validation\n", 0o644)
		gitForEnvCLI(t, source, "add", ".xwing-env.yaml", ".github/PULL_REQUEST_TEMPLATE.md")
		gitForEnvCLI(t, source, "commit", "-m", "declare policy")
		gitForEnvCLI(t, source, "push", "origin", "main")
		_, repo, err := env.AddRepository(session.ID, source, "work", "main")
		if err != nil {
			t.Fatal(err)
		}
		repos = append(repos, env.RepositoryState{Name: name, Source: source, Path: repo.Path, Branch: "work"})
		gitForEnvCLI(t, repo.Path, "commit", "--allow-empty", "-m", "Add useful behavior")
	}
	prs := filepath.Join(root, "prs.json")
	logPath := filepath.Join(root, "gh.log")
	captured := filepath.Join(root, "body.md")
	t.Setenv("PUBLISH_PRS", prs)
	t.Setenv("PUBLISH_LOG", logPath)
	t.Setenv("PUBLISH_BODY", captured)
	t.Setenv("GH_REPO", "wrong/repository")
	writePublishFile(t, prs, "[]", 0o600)
	shimDir := filepath.Join(root, "shims")
	writePublishFile(t, filepath.Join(shimDir, "gh"), `#!/bin/sh
expected=$(git remote get-url origin)
repository=
previous=
for arg do
 if [ "$previous" = '--repo' ]; then repository=$arg; fi
 previous=$arg
done
[ "$repository" = "$expected" ] || { echo 'missing explicit origin repository' >&2; exit 11; }
case "$1 $2" in
 'pr list') cat "$PUBLISH_PRS" ;;
 'pr create'|'pr edit')
  printf '%s\n' "$@" >> "$PUBLISH_LOG"
  while [ "$#" -gt 0 ]; do
   if [ "$1" = '--body-file' ]; then shift; cat "$1" > "$PUBLISH_BODY"; fi
   shift
  done
  if [ "$PUBLISH_FAIL" = 1 ]; then echo 'fixture delivery failure' >&2; exit 7; fi
  echo 'https://github.com/fixture/app/pull/23'
  ;;
 *) exit 9 ;;
esac
`, 0o755)
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	bin := buildXwing(t)
	run := func(extra ...string) (string, error) {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"env", "publish", "--session", session.ID, "-o", "json"}, extra...)...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	remoteWork := func(repo env.RepositoryState) string {
		t.Helper()
		return landingGitOutput(t, repo.Source, "ls-remote", "origin", "refs/heads/work")
	}
	if out, err := run("--output", "invalid"); err == nil || !strings.Contains(out, "pretty") {
		t.Fatalf("invalid output accepted: %v %s", err, out)
	}
	for _, repo := range repos {
		report := inspectHealth(env.Session{Repositories: []env.RepositoryState{repo}})
		if _, ok := findCheck(report, "branch.unpushed"); !ok {
			t.Fatalf("missing portability warning: %+v", report)
		}
	}
	candidatePolicy := filepath.Join(repos[1].Path, ".xwing-env.yaml")
	data, err := os.ReadFile(candidatePolicy)
	if err != nil {
		t.Fatal(err)
	}
	writePublishFile(t, candidatePolicy, strings.ReplaceAll(string(data), "[Summary, Validation]", "[]"), 0o644)
	gitForEnvCLI(t, repos[1].Path, "add", ".xwing-env.yaml")
	gitForEnvCLI(t, repos[1].Path, "commit", "-m", "change candidate policy")
	if out, err := run(); err == nil || !strings.Contains(out, `section "Summary" is empty`) {
		t.Fatalf("empty template accepted: %v %s", err, out)
	}
	for _, repo := range repos {
		if remoteWork(repo) != "" {
			t.Fatal("preflight failure pushed a branch")
		}
	}
	bodyPath := filepath.Join(root, "filled.md")
	body := "## Summary\nPublish the selected work.\n## Validation\nRan focused tests.\n"
	writePublishFile(t, bodyPath, body, 0o600)
	if out, err := run("--body-file", bodyPath, "--dry-run"); err != nil {
		t.Fatalf("dry run: %v %s", err, out)
	}
	for _, repo := range repos {
		if remoteWork(repo) != "" {
			t.Fatal("dry run pushed a branch")
		}
	}
	writeMachineLandingPolicy(t, "disable_fast_forward: true\n")
	if out, err := run("--body-file", bodyPath); err == nil || !strings.Contains(out, "fast-forward landing is disabled") {
		t.Fatalf("machine policy did not block the mixed publish: %v %s", err, out)
	}
	for _, repo := range repos {
		if remoteWork(repo) != "" {
			t.Fatal("blocked mixed publish pushed a branch")
		}
	}
	if out, err := run("--repo", "b-employer", "--body-file", bodyPath, "--dry-run"); err != nil {
		t.Fatalf("machine policy blocked PR delivery: %v %s", err, out)
	}
	if err := os.Remove(filepath.Join(filepath.Dir(os.Getenv("XWING_CONFIG")), "landing.yaml")); err != nil {
		t.Fatal(err)
	}
	employerBefore := landingGitOutput(t, repos[1].Source, "rev-parse", "HEAD")
	t.Setenv("PUBLISH_FAIL", "1")
	if out, err := run("--body-file", bodyPath); err == nil || !strings.Contains(out, "fixture delivery failure") {
		t.Fatalf("missing partial failure: %v %s", err, out)
	}
	for _, repo := range repos {
		if remoteWork(repo) == "" {
			t.Fatal("delivery began before all branches were pushed")
		}
	}
	if landingGitOutput(t, repos[0].Source, "rev-parse", "HEAD") != landingGitOutput(t, repos[0].Path, "rev-parse", "HEAD") {
		t.Fatal("fast-forward was not preserved after later failure")
	}
	if landingGitOutput(t, repos[1].Source, "rev-parse", "HEAD") != employerBefore {
		t.Fatal("PR repository was fast-forwarded")
	}
	t.Setenv("PUBLISH_FAIL", "")
	if out, err := run("--body-file", bodyPath); err != nil {
		t.Fatalf("publish retry: %v %s", err, out)
	}
	publishedSession, err := env.InspectSession("id:" + session.ID)
	if err != nil {
		t.Fatalf("inspect published session: %v", err)
	}
	if len(publishedSession.PullRequests) != 1 || publishedSession.PullRequests[0].Value != "https://github.com/fixture/app/pull/23" {
		t.Fatalf("persisted pull_requests = %+v, want PR URL recorded on manifest", publishedSession.PullRequests)
	}
	defaultMode := exec.Command(bin, "env", "publish", "--session", session.ID, "--repo", "a-personal")
	if out, err := defaultMode.CombinedOutput(); err != nil || !strings.Contains(string(out), `"kind":"publish"`) {
		t.Fatalf("default piped output: %v %s", err, out)
	}
	gotBody, err := os.ReadFile(captured)
	if err != nil || string(gotBody) != body {
		t.Fatalf("body changed: %q %v", gotBody, err)
	}
	for _, repo := range repos {
		if _, ok := findCheck(inspectHealth(env.Session{Repositories: []env.RepositoryState{repo}}), "branch.unpushed"); ok {
			t.Fatal("pushed commit still reported as unpushed")
		}
	}
	existing := []publishedPR{{Number: 23, URL: "https://github.com/fixture/app/pull/23", Title: "Existing title", Body: body}}
	data, err = json.Marshal(existing)
	if err != nil {
		t.Fatal(err)
	}
	writePublishFile(t, prs, string(data), 0o600)
	if out, err := run("--repo", "b-employer"); err != nil {
		t.Fatalf("update PR: %v %s", err, out)
	}
	log, err := os.ReadFile(logPath)
	if err != nil || !strings.Contains(string(log), "edit\n23\n--title\nExisting title\n") {
		t.Fatalf("PR not updated: %s %v", log, err)
	}
	existing[0].Body = "## Summary\nDone\n## Validation\n<!-- fill -->\n"
	data, err = json.Marshal(existing)
	if err != nil {
		t.Fatal(err)
	}
	writePublishFile(t, prs, string(data), 0o600)
	if out, err := run("--repo", "b-employer"); err == nil || !strings.Contains(out, `section "Validation" is empty`) {
		t.Fatalf("existing body unchecked: %v %s", err, out)
	}
	writePublishFile(t, filepath.Join(repos[0].Path, "uncommitted"), "dirty", 0o600)
	if out, err := run("--body-file", bodyPath); err == nil || !strings.Contains(out, "uncommitted") {
		t.Fatalf("dirty work published: %v %s", err, out)
	}
}

func writePublishFile(t *testing.T, path, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
}

func TestPublishSectionContent(t *testing.T) {
	for _, tc := range []struct{ name, body, want string }{
		{"missing", "## Other\nText\n", "missing"},
		{"empty", "## Summary\n\n## Other\nText\n", "empty"},
		{"comment", "## Summary\n<!-- placeholder\ncontent -->\n", "empty"},
		{"headings", "## Summary\n### Detail\n", "empty"},
		{"fenced heading", "```md\n## Summary\ntext\n```\n", "missing"},
		{"content", "## Summary\nChanged behavior\n", ""},
		{"nested", "## Summary\n### Detail\nChanged behavior\n", ""},
		{"case and closing", "## SUMMARY ##\nChanged behavior\n", ""},
		{"code", "## Summary\n```sh\ngo test ./...\n```\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validatePRSections(tc.body, []string{"Summary"})
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want %s", err, tc.want)
			}
		})
	}
}
