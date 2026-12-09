package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/projectenv"
	"github.com/wingstack-dev/xwing/internal/toolruntime"
)

func writeInstallerFixture(t *testing.T, path string, tools map[string]projectenv.Tool) {
	t.Helper()
	value := "must-not-print-default"
	secret := false
	data, err := yaml.Marshal(projectenv.Manifest{Project: "fixture", Tools: tools, Variables: map[string]projectenv.Variable{"DETAIL": {Default: &value, Secret: &secret}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, projectenv.ManifestName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCandidateDiscoveryFindsDeclarationsBeforeInstallation(t *testing.T) {
	repo := t.TempDir()
	writeInstallerFixture(t, repo, map[string]projectenv.Tool{"bitwing": {Install: []string{"sh", "install.sh"}, Runtime: "bitwing"}, "utility": {Install: []string{"make", "install"}}})
	s := env.Session{ID: "session-id", Number: 42, Repositories: []env.RepositoryState{{Name: "fixture", Path: repo}}}
	d := discoverCandidateInstallers(s)
	if len(d.Installers) != 2 || len(d.Warnings) != 0 {
		t.Fatalf("discovery: %+v", d)
	}
	runtimeHint, buildOnly := d.Installers[0], d.Installers[1]
	if buildOnly.Runtime != "build-only" || len(buildOnly.Run) != 0 {
		t.Fatalf("build-only guidance: %+v", buildOnly)
	}
	var out bytes.Buffer
	printCandidateDiscovery(&out, &out, d)
	if !strings.Contains(out.String(), "xwing tool install --session 42") || !strings.Contains(out.String(), "xwing tool list --session 42") {
		t.Fatalf("missing actionable guidance: %s", out.String())
	}
	if toolruntime.ExecutionSupported("bitwing", "bitwing") {
		if runtimeHint.Launcher != "x-bitwing-42" || !strings.Contains(out.String(), "After install: x-bitwing-42") {
			t.Fatalf("runtime guidance: %+v %s", runtimeHint, out.String())
		}
	} else if runtimeHint.Runtime != "unsupported" || runtimeHint.Install != nil || runtimeHint.Launcher != "" || !strings.Contains(out.String(), "Candidate warning: bitwing:") {
		t.Fatalf("unsupported platform advertised execution: %+v %s", runtimeHint, out.String())
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "must-not-print-default") {
		t.Fatal("declaration body leaked into discovery")
	}
}

func TestCandidateDiscoveryIsBoundedAndWarnsOnInvalidManifest(t *testing.T) {
	repo := t.TempDir()
	tools := map[string]projectenv.Tool{}
	for i := 0; i < 30; i++ {
		tools[fmt.Sprintf("tool%02d", i)] = projectenv.Tool{Install: []string{"make", "install"}}
	}
	writeInstallerFixture(t, repo, tools)
	s := env.Session{ID: "session-id", Number: 42, Repositories: []env.RepositoryState{{Name: "fixture", Path: repo}}}
	d := discoverCandidateInstallers(s)
	if len(d.Installers) != installerHintLimit || d.Omitted != 20 {
		t.Fatalf("unbounded hints: %+v", d)
	}
	var out bytes.Buffer
	printCandidateDiscovery(&out, &out, d)
	if strings.Count(out.String(), "\n") > 50 {
		t.Fatal("discovery exceeded normal output budget")
	}
	if err := os.WriteFile(filepath.Join(repo, projectenv.ManifestName), []byte("broken: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	d = discoverCandidateInstallers(s)
	if len(d.Installers) != 0 || len(d.Warnings) != 1 {
		t.Fatalf("invalid manifest was silently ignored: %+v", d)
	}
	if err := os.Remove(filepath.Join(repo, projectenv.ManifestName)); err != nil {
		t.Fatal(err)
	}
	d = discoverCandidateInstallers(s)
	if len(d.Installers) != 0 || len(d.Warnings) != 0 {
		t.Fatalf("absent manifest should be quiet: %+v", d)
	}
}

func TestCandidateDiscoveryDoesNotExposeParserValues(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, projectenv.ManifestName), []byte("project: fixture\nprofiles: DO_NOT_PRINT_TOKEN\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := discoverCandidateInstallers(env.Session{ID: "session-id", Number: 42, Repositories: []env.RepositoryState{{Name: "fixture", Path: repo}}})
	if len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0], "xwing config env inspect") {
		t.Fatalf("missing safe diagnostic action: %+v", d)
	}
	var out bytes.Buffer
	printCandidateDiscovery(&out, &out, d)
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String()+string(data), "DO_NOT_PRINT_TOKEN") {
		t.Fatal("automatic discovery exposed a parser value")
	}
}

func TestCandidateDiscoveryWarnsAboutRetiredManifest(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, projectenv.LegacyManifestName), []byte("DO_NOT_PRINT_TOKEN"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := discoverCandidateInstallers(env.Session{ID: "session-id", Number: 42, Repositories: []env.RepositoryState{{Name: "fixture", Path: repo}}})
	if len(d.Installers) != 0 || len(d.Warnings) != 1 || !strings.Contains(d.Warnings[0], "inspect") {
		t.Fatalf("retired declaration silently ignored: %+v", d)
	}
	if strings.Contains(strings.Join(d.Warnings, " "), "DO_NOT_PRINT_TOKEN") {
		t.Fatal("retired manifest content leaked")
	}
}

func TestCandidateDiscoveryDoesNotRecommendUnsupportedRuntimes(t *testing.T) {
	repo := t.TempDir()
	writeInstallerFixture(t, repo, map[string]projectenv.Tool{"bitwing": {Install: []string{"make", "install"}, Runtime: "sparkwing"}, "other": {Install: []string{"make", "install"}, Runtime: "unknown"}})
	d := discoverCandidateInstallers(env.Session{ID: "session-id", Number: 42, Repositories: []env.RepositoryState{{Name: "fixture", Path: repo}}})
	if len(d.Installers) != 2 {
		t.Fatalf("missing unsupported declarations: %+v", d)
	}
	for _, hint := range d.Installers {
		if hint.Runtime != "unsupported" || hint.Problem == "" || len(hint.Install) != 0 || len(hint.Run) != 0 || hint.Launcher != "" || len(hint.Inspect) == 0 {
			t.Fatalf("unsupported install or execution advertised: %+v", hint)
		}
	}
	var out, diagnostics bytes.Buffer
	printCandidateDiscovery(&out, &diagnostics, d)
	if strings.Contains(out.String(), "After install:") || strings.Contains(out.String(), "xwing tool install") || !strings.Contains(diagnostics.String(), "Candidate warning:") {
		t.Fatalf("misleading runtime guidance: %q %q", out.String(), diagnostics.String())
	}
}

func TestCandidateDiscoveryBoundsBytesAndUnsupportedRuntimeValues(t *testing.T) {
	repo := t.TempDir()
	writeInstallerFixture(t, repo, map[string]projectenv.Tool{strings.Repeat("a", 100000): {Install: []string{"make", "install"}}, "safe": {Install: []string{"make", "install"}, Runtime: "DO_NOT_PRINT_TOKEN"}})
	d := discoverCandidateInstallers(env.Session{ID: "session-id", Number: 42, Repositories: []env.RepositoryState{{Name: "fixture", Path: repo}}})
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > candidateDiscoveryBudget || strings.Contains(string(data), "DO_NOT_PRINT_TOKEN") || strings.Contains(string(data), strings.Repeat("a", 200)) {
		t.Fatalf("automatic metadata is unbounded or exposes unsupported values: %d bytes", len(data))
	}
	if d.Omitted != 1 || len(d.Warnings) == 0 || len(d.Installers) != 1 {
		t.Fatalf("oversized declaration omission unclear: %+v", d)
	}
}

func TestCandidateDiscoveryBudgetIncludesWarningsAndActions(t *testing.T) {
	d := candidateDiscovery{Installers: []candidateInstaller{}, Inspect: []string{"xwing", "tool", "list", "--session", "fixture"}}
	for i := 0; i < 20; i++ {
		d.warn(strings.Repeat("warning", 500))
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > candidateDiscoveryBudget || d.WarningsOmitted == 0 {
		t.Fatalf("warnings bypassed budget: %d bytes, %+v", len(data), d)
	}
	huge := env.Session{ID: strings.Repeat("identifier", 2000)}
	data, err = json.Marshal(discoverCandidateInstallers(huge))
	if err != nil {
		t.Fatal(err)
	}
	if len(data) > candidateDiscoveryBudget {
		t.Fatal("inspect action bypassed budget")
	}
}

func TestEntryAndContextAdvertiseInstallersWithoutRunningThem(t *testing.T) {
	bin := buildXwing(t)
	home := t.TempDir()
	repo := filepath.Join(home, "tool repo")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "init", "-b", "main")
	gitForEnvCLI(t, repo, "config", "user.email", "fixture@example.invalid")
	gitForEnvCLI(t, repo, "config", "user.name", "Fixture")
	// safety: a build-only declaration is advertised on every platform, including those that refuse candidate execution.
	writeInstallerFixture(t, repo, map[string]projectenv.Tool{"bitwing": {Install: []string{"sh", "install.sh"}}})
	if err := os.WriteFile(filepath.Join(repo, "install.sh"), []byte("touch installer-ran\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitForEnvCLI(t, repo, "add", ".")
	gitForEnvCLI(t, repo, "commit", "-m", "fixture")
	ambient := append(gitenv.Environ(), "HOME="+home, "XWING_HOME="+filepath.Join(home, ".xwing"), "XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XWING_SOURCE_DIR="+filepath.Join(home, "missing"))
	run := func(args ...string) (string, string) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = ambient
		var out, errs bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errs
		if err := cmd.Run(); err != nil {
			t.Fatalf("xwing %v: %v\n%s\n%s", args, err, out.String(), errs.String())
		}
		return out.String(), errs.String()
	}
	run("env", "create", "--name", "entry-fixture", "--freshness", "off", "-o", "json")
	added, _ := run("env", "add", "--session", "entry-fixture", "--repo", repo, "--branch", "fixture-work", "-o", "json")
	var result env.Result
	if err := json.Unmarshal([]byte(added), &result); err != nil {
		t.Fatal(err)
	}
	plain, diagnostic := run("env", "enter", "--session", "entry-fixture", "-o", "plain")
	if plain != result.Path+"\n" {
		t.Fatalf("entry stdout is not path-only: %q", plain)
	}
	if !strings.Contains(diagnostic, "Candidate installer bitwing") || !strings.Contains(diagnostic, "xwing tool install") {
		t.Fatalf("missing entry hint: %s", diagnostic)
	}
	for _, args := range [][]string{{"env", "enter", "--session", "entry-fixture", "-o", "json"}, {"env", "context", "--session", "entry-fixture", "-o", "json"}} {
		data, stderr := run(args...)
		var report struct {
			CandidateTools candidateDiscovery `json:"candidate_tools"`
			Candidates     []candidateView    `json:"candidates"`
		}
		if err := json.Unmarshal([]byte(data), &report); err != nil {
			t.Fatalf("JSON polluted: %v %s", err, data)
		}
		if len(report.CandidateTools.Installers) != 1 || len(report.Candidates) != 0 {
			t.Fatalf("declarations require installed candidate: %s", data)
		}
		if strings.Contains(stderr, "Candidate installer") {
			t.Fatal("JSON mode duplicated prose hints")
		}
	}
	classic, diagnostic := run("env", "open", "--session", "entry-fixture", "-o", "plain")
	if strings.Count(classic, "\n") != 1 || !strings.Contains(diagnostic, "Candidate installer bitwing") {
		t.Fatalf("classic entry contract: %q %q", classic, diagnostic)
	}
	if _, err := os.Stat(filepath.Join(result.Path, "installer-ran")); !os.IsNotExist(err) {
		t.Fatal("entry executed installer")
	}
	if err := os.WriteFile(filepath.Join(result.Path, projectenv.ManifestName), []byte("broken: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	plain, diagnostic = run("env", "enter", "--session", "entry-fixture", "-o", "plain")
	if plain != result.Path+"\n" || !strings.Contains(diagnostic, "Candidate warning:") {
		t.Fatalf("invalid declaration obscured entry: %q %q", plain, diagnostic)
	}
}
