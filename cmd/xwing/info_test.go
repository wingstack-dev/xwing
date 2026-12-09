package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRootUsageMakesXwingAnOptionalHumanLedChoice(t *testing.T) {
	var out bytes.Buffer
	usage(&out)
	for _, want := range []string{
		"optional local development sessions",
		"human-led Claude or Codex session",
		"ordinary checkout",
		"ticket-backed",
		"named for a group",
		"ticketless",
		"zero or more repositories",
		"~/.xwing/envs/<number>",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("root usage missing %q:\n%s", want, out.String())
		}
	}
}

func TestEnvHelpNamesTheCanonicalCurrentSessionPath(t *testing.T) {
	bin := buildXwing(t)
	stdout, stderr, code := runXwing(t, bin, "env", "--help")
	if code != 0 || stderr != "" {
		t.Fatalf("env --help: stdout=%q stderr=%q code=%d", stdout, stderr, code)
	}
	if !strings.Contains(stdout, "New sessions use the canonical ~/.xwing/envs/<number> path") {
		t.Fatalf("env help omits canonical current path:\n%s", stdout)
	}
	for _, stale := range []string{
		"stable session under ~/.xwing/sessions/<id>",
		"Create an empty named session (legacy repo+branch",
	} {
		if strings.Contains(stdout, stale) {
			t.Errorf("env help still labels the current surface with stale guidance %q:\n%s", stale, stdout)
		}
	}
}

func TestBuildInfoOnAFreshMachineLeavesNoArtifacts(t *testing.T) {
	home := filepath.Join(t.TempDir(), "xw")
	t.Setenv("XWING_HOME", home)

	d, err := buildInfo()
	if err != nil {
		t.Fatal(err)
	}
	if d.Home != home {
		t.Errorf("home = %q, want %q", d.Home, home)
	}
	if d.Sessions != filepath.Join(home, "envs") || d.Worktrees != filepath.Join(home, "worktrees") || d.State != filepath.Join(home, "state") {
		t.Errorf("roots = %q %q, want them under %q", d.Worktrees, d.State, home)
	}
	if d.Environments != 0 {
		t.Errorf("environments = %d on a machine with no worktrees", d.Environments)
	}
	if d.SourceDir == "" {
		t.Error("source_dir missing; the staleness contract needs it")
	}
	if d.Version == "" || d.About == "" {
		t.Errorf("identity fields missing: version=%q about=%q", d.Version, d.About)
	}
	if len(d.NextSteps) == 0 {
		t.Error("next steps are the point of info; none reported")
	}
	// safety: orientation must not leave artifacts: no ~/.xwing appears as a side effect.
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		t.Errorf("info created %s as a side effect", home)
	}
}

func TestBuildInfoCountsEnvironmentsAcrossRepos(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XWING_HOME", home)
	// hack: a linked worktree is recognized by the `.git` file at its root; fabricate the
	// layout without real repositories.
	for _, slot := range []string{"repoA/bw-1", "repoA/bw-2", "repoB/main"} {
		dir := filepath.Join(home, "worktrees", filepath.FromSlash(slot))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: elsewhere\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	d, err := buildInfo()
	if err != nil {
		t.Fatal(err)
	}
	if d.Environments != 3 {
		t.Errorf("environments = %d, want 3", d.Environments)
	}
}

func TestBuildInfoReadsLegacyInventoryWithoutMigratingOrLocking(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XWING_HOME", home)
	legacy := filepath.Join(home, "worktrees", "repo", "group-session")
	if err := os.MkdirAll(legacy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, ".git"), []byte("gitdir: elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// safety: locks is a regular file, not a directory, so any attempt to acquire a state lock
	// fails. A read-only info path must never inspect or replace it.
	lockSentinel := filepath.Join(home, "locks")
	if err := os.WriteFile(lockSentinel, []byte("read-only sentinel\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	d, err := buildInfo()
	if err != nil {
		t.Fatalf("read-only info touched the migration lock: %v", err)
	}
	if d.SessionCount != 1 || d.Environments != 1 {
		t.Fatalf("legacy inventory = %d sessions, %d repositories; want 1, 1", d.SessionCount, d.Environments)
	}
	if _, err := os.Stat(filepath.Join(home, "envs")); !os.IsNotExist(err) {
		t.Fatalf("info migrated legacy state into envs: %v", err)
	}
	if body, err := os.ReadFile(lockSentinel); err != nil || string(body) != "read-only sentinel\n" {
		t.Fatalf("info changed the lock sentinel: body=%q err=%v", body, err)
	}
}

func TestInfoJSONCarriesTheKeysAgentsScriptAgainst(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xw"))
	d, err := buildInfo()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		`"about"`, `"capability_epoch"`, `"version"`, `"home"`, `"sessions"`, `"worktrees"`, `"state"`,
		`"session_count"`, `"environments"`, `"source_dir"`, `"stale"`,
		`"next_steps"`, `"command"`, `"purpose"`, `"for_agents"`,
	} {
		if !bytes.Contains(raw, []byte(key)) {
			t.Errorf("info JSON missing %s:\n%s", key, raw)
		}
	}
	if !bytes.Contains(raw, []byte("xwing info --for-agent")) {
		t.Errorf("for_agents must point at the snippet:\n%s", raw)
	}
}

func TestForAgentSnippetIsEphemeralDiscoveryContext(t *testing.T) {
	home := filepath.Join(t.TempDir(), "xw")
	t.Setenv("XWING_HOME", home)
	s := forAgentSnippet()

	if !strings.HasPrefix(s, "<!--") {
		t.Errorf("snippet must open with the HTML comment header:\n%s", s)
	}
	for _, want := range []string{
		"Use for this agent wake only",
		"## xwing",
		"### Path contract",
		"### Implemented commands",
		"### Environment contract (XWING_*)",
		"### Orient",
		filepath.Join(home, "envs", "<number>"),
		filepath.Join(home, "envs", "<id>"),
		filepath.Join(home, "sessions", "<id>"),
		filepath.Join(home, "worktrees", "<repo>", "<branch>"),
		filepath.Join(home, "state", "<repo>", "<branch>"),
		"XWING_HOME", "XWING_FRESHNESS", "XWING_PUBLISHED", "XWING_SOURCE_DIR",
		"`xwing info -o json`",
		"ticket-backed", "group-backed", "ticketless",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("snippet missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(strings.ToLower(s), "paste") || strings.Contains(s, "CLAUDE.md") || strings.Contains(s, "AGENTS.md") {
		t.Fatalf("discovery context contains durable-copy guidance:\n%s", s)
	}
}

func TestForAgentSnippetMatchesTheCommandSurface(t *testing.T) {
	s := forAgentSnippet()
	for _, cmd := range []string{
		"`xwing init`",
		"`xwing env create --name <session-or-group> [--ticket <key>]`",
		"`xwing env add [--session <id|name|ticket>] --repo <path-or-name>`",
		"`xwing env find --repo <path-or-name>`",
		"`xwing env remove <path-or-id>`",
		"`xwing config completion --shell zsh|bash`",
		"`xwing update`",
		"`xwing version`",
		"`xwing info`",
	} {
		if !strings.Contains(s, cmd) {
			t.Errorf("snippet missing implemented command %s", cmd)
		}
	}
	if strings.Contains(s, "declared but not implemented yet") {
		t.Error("snippet advertises removed placeholders")
	}
}

// The snippet is hand-maintained prose; deriving both lists from usage() makes
// drift fail here.
func TestForAgentSnippetStaysInSyncWithUsage(t *testing.T) {
	var buf bytes.Buffer
	usage(&buf)
	implemented := usageCommands(buf.String(), "Commands:")
	planned := usageCommands(buf.String(), "Planned (not yet implemented):")
	if len(implemented) == 0 || len(planned) != 0 {
		t.Fatalf("could not parse usage; implemented=%v planned=%v", implemented, planned)
	}

	s := forAgentSnippet()
	for _, cmd := range implemented {
		if !strings.Contains(s, "`xwing "+cmd) {
			t.Errorf("usage lists %q but the snippet never documents it", cmd)
		}
	}
}

func usageCommands(usage, heading string) []string {
	lines := strings.Split(usage, "\n")
	var out []string
	for i, line := range lines {
		if strings.TrimSpace(line) != heading {
			continue
		}
		for _, entry := range lines[i+1:] {
			if strings.TrimSpace(entry) == "" {
				return out
			}
			out = append(out, strings.Fields(entry)[0])
		}
	}
	return out
}

func TestInfoHumanRenderEndsWithNextStepsAndAgentPointer(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xw"))
	d, err := buildInfo()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	infoHuman(&buf, d)
	out := buf.String()
	for _, want := range []string{
		infoAbout,
		"version", "home", "session root", "worktrees", "state",
		"sessions      0", "repositories  0",
		"source",
		"Next steps:",
		"For AI agents: xwing info --for-agent",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("human output missing %q:\n%s", want, out)
		}
	}
}

func TestInfoHumanSurfacesTheStalenessNudge(t *testing.T) {
	d := infoData{
		About:     infoAbout,
		Stale:     true,
		Staleness: "xwing: binary is 2 commits behind /src (aaa → bbb) - run: xwing update",
	}
	var buf bytes.Buffer
	infoHuman(&buf, d)
	if !strings.Contains(buf.String(), d.Staleness) {
		t.Errorf("stale build not surfaced:\n%s", buf.String())
	}
}

func TestInfoRejectsUnknownFlagsAndPositionals(t *testing.T) {
	if err := cmdInfo([]string{"--nope"}); err == nil {
		t.Error("unknown flag must error")
	}
	if err := cmdInfo([]string{"extra"}); err == nil || !strings.Contains(err.Error(), "positional") {
		t.Errorf("positional must error naming the problem, got: %v", err)
	}
}

func TestNextStepsLeadWithInitOnlyOnAFreshMachine(t *testing.T) {
	fresh := nextSteps(filepath.Join(t.TempDir(), "absent"))
	if len(fresh) == 0 || fresh[0].Command != "xwing init" {
		t.Fatalf("fresh machine leads with %+v, want xwing init", fresh)
	}
	for _, step := range nextSteps(t.TempDir()) {
		if step.Command == "xwing init" {
			t.Error("an initialized machine still lists xwing init")
		}
	}
}

func TestBuildInfoNamesTheRunningBinary(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xw"))
	// safety: no Go toolchain on PATH must still leave the running binary named.
	t.Setenv("PATH", "")

	d, err := buildInfo()
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		self = resolved
	}
	if d.Binary != self {
		t.Errorf("binary = %q, want the running executable %q", d.Binary, self)
	}
	if d.Installed != "" {
		t.Errorf("installed = %q, want empty with no toolchain to resolve one", d.Installed)
	}
}

func TestInfoHumanOmitsTheSecondBinaryRowWhenThereIsOne(t *testing.T) {
	var one, two bytes.Buffer
	infoHuman(&one, infoData{Binary: "/bin/xwing", Installed: "/bin/xwing"})
	infoHuman(&two, infoData{Binary: "/bin/xwing", Installed: "/other/xwing"})

	if strings.Contains(one.String(), "installed") {
		t.Errorf("one build rendered a second row:\n%s", one.String())
	}
	if !strings.Contains(two.String(), "/other/xwing") {
		t.Errorf("a second build was not rendered:\n%s", two.String())
	}
}

func TestBuildInfoReportsAShadowedInstallSeparately(t *testing.T) {
	gobin := t.TempDir()
	other := filepath.Join(gobin, "xwing")
	if err := os.WriteFile(other, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xw"))
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	t.Setenv("GOBIN", gobin)

	d, err := buildInfo()
	if err != nil {
		t.Fatal(err)
	}
	if d.Installed != other {
		t.Errorf("installed = %q, want the shadowed build at %q", d.Installed, other)
	}
	if d.Binary == d.Installed {
		t.Error("binary and installed name the same file; the second row should be omitted")
	}
}
