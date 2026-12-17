package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/projectenv"
	"github.com/wingstack-dev/xwing/internal/staleness"
)

const infoAbout = "xwing -- optional local development sessions for isolated or resumable work"

type infoEnv struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
	Secret  bool   `json:"secret"`
	Set     bool   `json:"set"`
}

type infoData struct {
	Env             []infoEnv  `json:"env"`
	About           string     `json:"about"`
	CapabilityEpoch int        `json:"capability_epoch"`
	Version         string     `json:"version"`
	Commit          string     `json:"commit,omitempty"`
	Binary          string     `json:"binary,omitempty"`
	Installed       string     `json:"installed"`
	Home            string     `json:"home"`
	Sessions        string     `json:"sessions"`
	Worktrees       string     `json:"worktrees"`
	State           string     `json:"state"`
	SessionCount    int        `json:"session_count"`
	Environments    int        `json:"environments"`
	SourceDir       string     `json:"source_dir"`
	Stale           bool       `json:"stale"`
	Staleness       string     `json:"staleness,omitempty"`
	NextSteps       []infoStep `json:"next_steps"`
	ForAgents       []string   `json:"for_agents"`
}

type infoStep struct {
	Command string `json:"command"`
	Purpose string `json:"purpose"`
}

const infoCapabilityEpoch = 17

func cmdInfo(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Read this machine's optional Xwing capability without changing it: the running build
(and whether it is stale against the source checkout, and where a second xwing sits
if this machine has one), where the xwing home
with its sessions and legacy roots lives, how many environments exist, and
what to run next. Info does not migrate legacy state or acquire a state lock.

Usage:
  xwing info [-o json]
  xwing info --for-agent

Flags:
  --for-agent  print current discovery context for one agent wake
               (same bytes on TTY and pipe)
  -o <fmt>     output format: pretty|json|plain (json when piped)
`)
		return nil
	}
	var out string
	var forAgent bool
	rest, err := extractFlags(args,
		map[string]*string{"o": &out},
		map[string]*bool{"for-agent": &forAgent})
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return fmt.Errorf("info takes no positional arguments, got %q: xwing info [--for-agent] [-o json]", rest[0])
	}
	if forAgent {
		fmt.Print(forAgentSnippet())
		return nil
	}
	data, err := buildInfo()
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(data)
	}
	infoHuman(os.Stdout, data)
	return nil
}

// buildInfo reads from the same sources the real commands use, so info can never
// disagree with the command it points at. It only reads: a fresh machine with no
// ~/.xwing gets a valid snapshot and no directories appear as a side effect.
func buildInfo() (infoData, error) {
	inventory, err := env.InspectInventory()
	if err != nil {
		return infoData{}, err
	}
	commit, _, dirty := buildVCS()
	msg := staleness.Check("xwing", env.SourceDir(), commit, dirty)
	running, installed := binaryPaths()
	repositoryPaths := map[string]bool{}
	for _, entry := range inventory.Entries {
		repositoryPaths[entry.Path] = true
	}
	return infoData{
		About:           infoAbout,
		Env:             []infoEnv{{Name: projectenv.StateName, Purpose: "Shell restoration state for project profiles; never log its value", Secret: true, Set: os.Getenv("XWING_PROJECT_ENV_STATE") != ""}, {Name: "GOBIN", Purpose: "Native CLI install directory; nonempty environment value wins", Set: os.Getenv("GOBIN") != ""}, {Name: "GOPATH", Purpose: "Go workspace roots; first root supplies bin when GOBIN is unset", Set: os.Getenv("GOPATH") != ""}, {Name: "GOENV", Purpose: "Go user configuration file, or off; read without running Go", Set: os.Getenv("GOENV") != ""}, {Name: "GOROOT", Purpose: "Known Go distribution for install-directory defaults", Set: os.Getenv("GOROOT") != ""}, {Name: "GIT_GRAFT_FILE", Purpose: "Custom Git grafts make source comparison unavailable", Set: os.Getenv("GIT_GRAFT_FILE") != ""}},
		CapabilityEpoch: infoCapabilityEpoch,
		Version:         Version,
		Commit:          short(commit),
		Binary:          running,
		Installed:       installed,
		Home:            env.Home(),
		Sessions:        env.SessionsRoot(),
		Worktrees:       env.WorktreesRoot(),
		State:           env.StateRoot(),
		SessionCount:    inventory.SessionCount,
		Environments:    len(repositoryPaths),
		SourceDir:       env.SourceDir(),
		Stale:           msg != "",
		Staleness:       msg,
		NextSteps:       nextSteps(env.Home()),
		ForAgents: []string{
			"xwing info -o json",
			"xwing env show -o json",
			"xwing env create --name <session-or-group> [--ticket <key>] -o json",
			"xwing env add --session <id|name|ticket> --repo <path-or-name> -o json",
			"xwing env find --repo <path-or-name> -o json",
			"xwing env list --sessions -o json",
			"xwing env gc -o json",
			"xwing env hold list -o json",
			"xwing env handoff list --session <ref> -o json",
			"xwing env evidence path --session <ref> -o json",
			"xwing info --for-agent",
		},
	}, nil
}

// nextSteps leads with `xwing init` on a machine that has no home yet and drops it
// once there is one, so the list always opens on the step this machine still owes.
func nextSteps(home string) []infoStep {
	steps := []infoStep{}
	if !dirExists(home) {
		steps = append(steps, infoStep{Command: "xwing init", Purpose: "prepare a fresh machine (state dirs + shell export)"})
	}
	return append(steps,
		infoStep{Command: "xwing env find --repo <path-or-name>", Purpose: "see whether an optional session already contains a repository"},
		infoStep{Command: "xwing env create --name <session-or-group> [--ticket <key>]", Purpose: "create an optional ticket-backed, group-backed, or ticketless session"},
		infoStep{Command: "xwing env add --session <id|name|ticket> --repo <path-or-name>", Purpose: "add a repository to a session"},
		infoStep{Command: "xwing env gc", Purpose: "list environments due for automatic archiving or deletion (--apply performs them)"},
		infoStep{Command: "xwing env reclaim", Purpose: "report build output, exchange scratch, Git-ignored node_modules and orphaned candidates (--apply removes them)"},
		infoStep{Command: "xwing env maintain --dry-run", Purpose: "report Go cache and environment storage trims, worktree junk, idle environments and leftover containers"},
		infoStep{Command: "xwing env adopt --branch <branch>", Purpose: "bring existing work into an isolated environment"},
		infoStep{Command: "xwing config env inspect", Purpose: "inspect project application profiles without exposing secrets"},
		infoStep{Command: "xwing env show -o json", Purpose: "inspect the enclosing environment"},
		infoStep{Command: "xwing env handoff path --session <ref>", Purpose: "discover the private session exchange"},
		infoStep{Command: "xwing env evidence path --session <ref>", Purpose: "discover the environment-owned evidence directory"},
		infoStep{Command: "xwing serve start", Purpose: "start the local environment dashboard"},
		infoStep{Command: "xwing update", Purpose: "rebuild and reinstall from source"},
	)
}

// binaryPaths returns the executable answering this call and the xwing this machine
// resolves as installed, which is empty when nothing resolves one. Version, commit
// and staleness all describe the running process, so binary has to name it too;
// the two differing is the report that a second build is on this machine.
func binaryPaths() (running, installed string) {
	self, _ := os.Executable()
	return realPath(self), realPath(installedBinary())
}

// realPath resolves symlinks so two names for one file compare equal, and keeps
// the original when it cannot; an empty path stays empty rather than becoming ".".
func realPath(path string) string {
	if path == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	return path
}

func infoHuman(w io.Writer, d infoData) {
	fmt.Fprintf(w, "%s\n\n", d.About)
	version := d.Version
	if d.Commit != "" {
		version += " (" + d.Commit + ")"
	}
	fmt.Fprintf(w, "  version       %s\n", version)
	if d.Binary != "" {
		fmt.Fprintf(w, "  binary        %s\n", d.Binary)
	}
	if d.Installed != "" && d.Installed != d.Binary {
		fmt.Fprintf(w, "  installed     %s  (a second xwing on this machine)\n", d.Installed)
	}
	fmt.Fprintf(w, "  home          %s\n", d.Home)
	fmt.Fprintf(w, "  session root  %s\n", d.Sessions)
	fmt.Fprintf(w, "  worktrees     %s\n", d.Worktrees)
	fmt.Fprintf(w, "  state         %s\n", d.State)
	fmt.Fprintf(w, "  sessions      %d\n", d.SessionCount)
	fmt.Fprintf(w, "  repositories  %d\n", d.Environments)
	fmt.Fprintf(w, "  source        %s\n", d.SourceDir)
	if d.Stale {
		fmt.Fprintf(w, "\n%s\n", d.Staleness)
	}

	fmt.Fprintf(w, "\nNext steps:\n")
	for _, s := range d.NextSteps {
		fmt.Fprintf(w, "  %-56s %s\n", s.Command, s.Purpose)
	}
	fmt.Fprintf(w, "\nFor AI agents: xwing info --for-agent\n")
}

// forAgentSnippet renders discovery context for one agent wake. Roots come from the
// live environment; TTY and piped output are equal.
func forAgentSnippet() string {
	session := filepath.Join(env.SessionsRoot(), "<number>")
	opaqueSession := filepath.Join(env.SessionsRoot(), "<id>")
	legacySession := filepath.Join(env.Home(), "sessions", "<id>")
	legacyWorktree := filepath.Join(env.WorktreesRoot(), "<repo>", "<branch>")
	legacyState := filepath.Join(env.StateRoot(), "<repo>", "<branch>")
	envEvidence := filepath.Join(env.EnvEvidenceRoot(), "<session-id>")
	projectEvidence := filepath.Join(env.ProjectEvidenceRoot(), "<project>", "<work>")
	envScratch := filepath.Join(session, env.EnvScratchDirName)

	return `<!-- Current xwing discovery context (capability epoch 17). Use for this agent wake only; do not persist it in instruction files. -->

## xwing

` + infoAbout + `.

A session has a stable identity and zero or more repository worktrees. It can
be ticket-backed, named for a group, or ticketless; Xwing can resolve configured ticket trackers and owner workflow rules. Other tools may discover sessions through this
CLI.

### Path contract
- New session: ` + session + ` -- canonical numbered user-facing path; immutable identity remains in the manifest.
- Older sessions at ` + opaqueSession + ` and ` + legacySession + ` remain readable in place.
- Legacy worktrees and state at ` + legacyWorktree + ` and ` + legacyState + ` migrate in place without losing caches or pins.
- Every session advertises a private ` + "`exchange_path`" + `, ` + "`evidence_path`" + `, and ` + "`scratch_path`" + ` in JSON. Use ` + "`xwing env handoff`" + ` for immutable envelopes and receipts.
- Evidence is consolidated under ` + env.EvidenceRoot() + `: per-environment evidence lives at ` + envEvidence + ` (symlinked into each environment at ` + "`.evidence`" + `, resolved via ` + "`xwing env evidence path`" + `), and cross-environment, release, benchmark (` + "`<project>/benchmarks/`" + `, exempt from pruning), and Sparkwing evidence lives at ` + projectEvidence + ` (` + "`xwing env evidence path --project <project> [--work <work>]`" + `).
- Per-environment scratch for one-off scripts, probes, and temp files lives directly inside each environment at ` + envScratch + ` (resolved via ` + "`xwing env scratch path`" + `). It survives archive and restore and is deleted only on permanent environment deletion or removal.
- Configured repository aliases may declare nested npm or pnpm dependency roots. Environments stay lightweight by default: create, add, set, attach, adopt, open, enter, and exec do not install dependencies unless you pass ` + "`--install`" + ` (or run ` + "`xwing env refresh`" + ` / ` + "`xwing env repair`" + ` for declared dependencies, or ` + "`xwing app install`" + ` for ` + "`.xwing-env.yaml`" + `). When installed, Xwing creates real worktree-local installs backed by the manager's shared cache or content-addressable store; status and doctor expose missing or stale lockfile/tool identities. ` + "`--install`" + ` preserves the Git environment and reports setup failures as dependency warnings; explicit refresh remains strict for automation.

### Implemented commands
- ` + "`xwing serve start|stop|restart|status|logs|run`" + ` -- manage the loopback environment dashboard; use start to print its URL
- ` + "`xwing config env init|list|inspect|link|adopt|exec|shell|audit`" + ` -- project application profiles, separate from repository-selection profiles
- ` + "`xwing env set --ticket <key> --new -o json`" + ` -- optionally attach ticket metadata while creating an opaque environment
- ` + "`xwing env adopt --ticket <key>` / `xwing env adopt --branch <branch>` / `xwing env adopt --pr <number|url>`" + ` -- bring existing work or a pull request into a lightweight environment (pass ` + "`--install`" + ` to install configured dependencies)
- ` + "`xwing env show`" + ` -- inspect searchable metadata and repository state
- ` + "`xwing env current -o json`" + ` -- script against the enclosing environment identity and root
- ` + "`xwing env rename [--session <environment>] --name <name>`" + ` -- change its mutable human alias
- ` + "`xwing config profile create --name <name> --from-current`" + ` -- capture a reusable repository profile
- ` + "`xwing env links -o json`" + ` -- resolve attached tickets and pull requests into URLs and titles; ` + "`--refresh --all`" + ` refetches titles
- ` + "`xwing env publish --session <ref>`" + ` -- push attached branches, then fast-forward or create/update checked pull requests by repository policy
- ` + "`xwing env handoff list --session <ref> -o json`" + ` -- inspect durable session handoffs and disposition receipts
- ` + "`xwing env evidence path [--session <ref>] | --project <name> [--work <subpath>]`" + ` -- print environment-owned (` + "`envs/<id>`" + `, symlinked at ` + "`.evidence`" + `) or project (` + "`projects/<project>[/<work>]`" + `) evidence paths
- ` + "`xwing env scratch path [--session <ref>]`" + ` -- print the per-environment scratch directory (` + "`<env>/.scratch`" + `)
- ` + "`xwing env branch rename [--session <environment>] --name <name> [--repo <repo>]`" + ` -- rename a local branch and synchronize the manifest
- ` + "`xwing env activity --since 2h`" + ` -- inspect append-only lifecycle events and the agent sessions behind them
- ` + "`xwing env health -o json`" + ` / ` + "`xwing env doctor`" + ` -- inspect compact and detailed environment health
- ` + "`xwing env context -o json`" + ` -- project identity, repositories, links, health, recent activity, and agent sessions
- ` + "`xwing switch [<#n|name|ticket>|-] [--repo <name>]`" + ` -- jump to an environment, or pick one most-recently-used first
- ` + "`xwing env repair`" + ` -- refresh and retry incomplete repository setup
- ` + "`xwing env attach [--session <environment>] --repo <repo>`" + ` -- add a configured local repository
- ` + "`xwing env open --session <id>`" + ` -- refresh and print an environment root
- ` + "`xwing env edit`" + ` -- edit and validate the current manifest
- ` + "`xwing env copy [--session <environment>] [--repo <repo>] --path .`" + ` -- copy configured local files from the primary checkout
- ` + "`xwing env close --session <id>`" + ` -- stop owned apps and candidate services, then archive work for reopening
- ` + "`xwing env delete --session <id> --dry-run`" + ` -- preview permanent workspace deletion; actual deletion requires immutable-ID confirmation
- ` + "`xwing env archive`" + ` / ` + "`xwing env restore --session <id>`" + ` -- retain environments outside the active set
- ` + "`xwing config shell-init --shell zsh|bash --output plain`" + ` -- emit shell navigation integration
- ` + "`xwing config show|edit`" + ` -- manage local repository aliases and profiles
- ` + "`xwing init`" + ` -- ensure state/shell setup and fence older managed candidate launchers (idempotent)
- ` + "`xwing env create --name <session-or-group> [--ticket <key>]`" + ` -- create an optional ticket-backed, group-backed, or ticketless session
- ` + "`xwing env add [--session <id|name|ticket>] --repo <path-or-name>`" + ` -- fetch and add a repository worktree, forked from ` + "`--base`" + ` (any ref; default: the repository default branch) on ` + "`--branch`" + ` (default: owner ticket pattern, otherwise session name); pass ` + "`--install`" + ` to install configured dependencies
- ` + "`xwing env find --repo <path-or-name>`" + ` -- discover sessions from any checkout
- ` + "`xwing env list --sessions -o json`" + ` -- list every active and archived environment, including empty ones, with tickets, pull requests, holds, pin state, and each repository's source, path and branch; read-only, zero Git calls
- ` + "`xwing env status|refresh|enter [--session <id|name|ticket>]`" + ` -- inspect or apply configured freshness before entry
- ` + "`xwing env exec [--session <id|name|ticket>] [--scratch] -- <command>`" + ` -- refresh before an expensive command
- ` + "`xwing env remove <path-or-id>`" + ` -- remove one (refuses a dirty worktree unless --force)
- ` + "`xwing env hold register|release|list --session <id> --owner <owner> --key <key>`" + ` -- keep an environment for external work such as agent threads; holds block automatic cleanup and explicit archive, close, delete and remove until released, and a registration that arrives during retirement waits for it
- ` + "`xwing env pin|unpin [--session <ref>] [--reason <text>]`" + ` -- pin or unpin an environment against automatic archiving, disk-pressure reaping, and deletion (user hold ` + "`user/pin`" + `)
- ` + "`xwing env gc`" + ` -- list environments inactive for maintenance.archive_after_days, default 14 (archived in place) and archives past maintenance.delete_archive_after_days, default 30, with no unsaved work (deleted); ` + "`--apply`" + ` performs them
- ` + "`xwing env reclaim`" + ` -- report ignored build output, foreign exchange scratch, Git-ignored node_modules (` + "`--dependencies`" + `) and orphaned candidate trees, keeping every environment and handoff; ` + "`--idle`" + ` and ` + "`--older-than`" + ` bound how stale the environment and the storage must be (durations accept ` + "`d`" + ` and ` + "`w`" + `), and ` + "`--apply`" + ` removes it
- ` + "`xwing env maintain`" + ` -- trim the shared Go build cache and reclaim environment storage to their configured limits (dehydrating oldest idle unheld environments in place under disk pressure), remove listed worktree junk, and list idle environments and leftover agent containers; commands that add disk run it in the background, ` + "`--dry-run`" + ` reports sizes, ` + "`--install-timer`" + ` installs a systemd user timer on Linux or a launchd agent on macOS
- ` + "`xwing env prune <path-or-id>`" + ` -- forget one whose checkout is already gone (idempotent; the retry half of remove)
- ` + "`xwing env remove --session <id|name|ticket>`" + ` -- remove a whole session, including one that holds no worktree yet
- ` + "`xwing tool install [--session <environment>] --repo <repository>`" + ` -- run the repository install hook and publish a private worktree candidate, keeping it and the generation it replaced
- ` + "`xwing tool list [--session <environment>]`" + ` -- inspect candidate provenance, stale/missing/last-failed state, runtime paths and shared resources
- ` + "`xwing tool resolve [--session <environment>] <tool>`" + ` -- inspect its x-<tool>-<number> launcher; use that launcher for isolated tests
- ` + "`xwing tool remove [--session <environment>] --tool <tool>`" + ` -- coordinate candidate lifecycle; removal clears scratch and preserves other runtime data
- ` + "`xwing tool install --repo <path-or-name>`" + ` -- build a commit into the tool store and move its current pointer
- ` + "`xwing tool list`" + ` -- show store revisions, which is current, and what pins each
- ` + "`xwing tool pin --env <worktree>`" + ` -- pin an environment to the store's current revisions
- ` + "`xwing tool resolve --env <worktree> <tool>`" + ` -- print the binary that environment resolves
- ` + "`xwing tool gc`" + ` -- reclaim revisions nothing references
- ` + "`xwing docs`" + ` -- read the embedded documentation (` + "`xwing docs <slug>`" + ` for one page, --web for a browser)
- ` + "`xwing config completion --shell zsh|bash`" + ` -- emit a shell completion script
- ` + "`xwing update`" + ` -- fast-forward the source checkout when safe, then rebuild and reinstall from it (a breaking range gates behind a prompt; --yes for scripts)
- ` + "`xwing version`" + ` -- print the installed build
- ` + "`xwing info`" + ` -- this orientation (-o json to script against it)

### Application commands

Run ` + "`xwing app commands`" + ` to discover commands declared in the nearest .xwing-env.yaml.
` + "`xwing app install`, `xwing app build`, `xwing app test`, and `xwing app run`" + ` invoke the matching
declaration; custom commands
use ` + "`xwing app run --command <name>`" + `. Select another checkout with --path, or an
environment with --session and --repo. Use --profile for application values and
pass application arguments after --. ` + "`xwing app run --help`" + ` explains output and previews.

### Managed application runs

With an app declaration, ` + "`xwing app run`" + ` manages the current repository's local
application; --all selects all apps in the environment. From an environment root,
or with --session and no --repo, it selects all apps. Stable ports and declared
cross-repository bindings supply local URLs; ` + "`xwing app list`" + ` reports them.
An occupied existing assignment is refused, and running does not imply readiness.

` + "`xwing app run --detach --name api`" + ` starts a declared command in its environment.
` + "`xwing app list`" + ` lists retained runs; ` + "`xwing app show|stop|logs --run <name-or-id>`" + `
inspects, stops, or reads one. Log filters include --since, --stream, --level and
--search, with --follow for live output. Stop active runs before environment
cleanup. Running records describe process startup, not application readiness.

### Landing and retirement

` + "`xwing env land --help`" + ` describes guarded fast-forward landing using committed source
policy. Landing leaves the environment active. Environment creation archives
environments in place after maintenance.archive_after_days (default 14) without activity, counting hold changes, and permanently deletes archives
after maintenance.delete_archive_after_days (default 30) when every worktree is clean and every commit is on a remote.
External holds (` + "`xwing env hold`" + `) and user pins (` + "`xwing env pin`" + `) block both and disk-pressure dehydration until released.
` + "`xwing env gc`" + ` previews both and explains what blocks them.
Archiving snapshots worktrees in place, drops ignored node_modules at any depth and known ignored build caches, and preserves other ignored data for restore. It preserves ` + "`.scratch`" + `, ` + "`.exchange`" + `, and the ` + "`.evidence`" + ` symlink, and caps environment-owned evidence (` + "`xwing env evidence path`" + `) at 250 MiB by pruning raw media and archive blobs oldest-first; permanent deletion removes the environment root (including ` + "`.scratch`" + `) and its evidence directory without following symlinks.

### Candidate install contract

Repositories declare tools.<name>.install (argv array) in .xwing-env.yaml.
Optional tools.<name>.runtime selects a tested profile; omission is build-only. Run ` + "`xwing docs pinned-tools`" + ` for the installer contract.
Use the namespaced launcher to run the candidate. Candidate binaries, configuration
and state are private. Sparkwing candidates expose serve start, stop, restart,
status, and logs.
Start preserves a running dashboard; restart replaces it. Tool removal
and automatic archival stop them. Build caches, network, host filesystem and CPU/memory remain shared.
Protected candidate execution and installer hooks currently require Linux.
Owners use process handles and child reaping to acknowledge cleanup; missing
ownership or incomplete cleanup is an error, never a numeric-group fallback.
After updating Xwing, run ` + "`xwing init`" + `, inspect any pending entries, then
reinstall candidates marked refresh_required. Existing artifacts and runtime
data are retained. macOS candidate execution/hooks refuse before spawn; artifact
inspection and ordinary environment/project operations remain separate.
` + "`xwing env context [--session <environment>] -o json`" + ` advertises that environment's candidates.

### Environment contract (XWING_*)
xwing persists policy in session manifests; these variables provide machine defaults:
- XWING_HOME -- state base (default ~/.xwing); sessions and legacy roots live under it
- XWING_FRESHNESS -- new-session default: off, fetch, rebase, or stash-rebase
- XWING_PUBLISHED -- new-session default for published branch rewrites: deny or allow
- XWING_SOURCE_DIR -- source checkout that update builds from and the staleness
  nudge compares against (default ~/code/xwing)
- XWING_TOOLSTORE -- versioned tool store an environment pins against
  (default ~/.xwing/toolstore)
- XWING_AGENT_HARNESS / XWING_AGENT_SESSION -- harness-agnostic agent
  attribution recorded on events and presence logs

### Orient
` + "`xwing info -o json`" + ` -- build, staleness, roots, environment count (start here).
`
}
