package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/ndjson"
	"github.com/wingstack-dev/xwing/internal/toolstore"
)

func cmdEnv(args []string) error {
	if len(args) == 0 || helpRequested(args[:1]) {
		envUsage(os.Stdout)
		return nil
	}
	sub := args[0]
	rest := args[1:]
	switch sub {
	case "set":
		return cmdSet(rest)
	case "adopt":
		return cmdAdopt(rest)
	case "show":
		return cmdShow(rest)
	case "current":
		return cmdCurrent(rest)
	case "rename":
		return cmdRename(rest)
	case "links":
		return cmdLinks(rest)
	case "handoff":
		return cmdHandoff(rest)
	case "evidence":
		return cmdEvidence(rest)
	case "scratch":
		return cmdScratch(rest)
	case "hold":
		return cmdEnvHold(rest)
	case "pin":
		return cmdEnvPin(rest)
	case "unpin":
		return cmdEnvUnpin(rest)
	case "bundle":
		return cmdEnvBundle(rest)
	case "branch":
		return cmdBranch(rest)
	case "activity":
		return cmdActivity(rest)
	case "health":
		return cmdHealth(rest)
	case "doctor":
		return cmdDoctor(rest)
	case "context":
		return cmdContext(rest)
	case "repair":
		return cmdRefresh(rest)
	case "edit":
		return cmdEdit(rest)
	case "copy":
		return cmdCopy(rest)
	case "archive":
		return cmdArchive(rest)
	case "delete":
		return cmdEnvDelete(args[1:])
	case "close":
		return cmdEnvClose(rest)
	case "restore":
		return cmdRestore(rest)
	case "attach":
		return cmdAdd(rest)
	case "open":
		return cmdEnter(rest)
	case "land":
		return cmdLand(rest)
	case "publish":
		return cmdPublish(rest)
	case "create":
		return cmdEnvCreate(rest)
	case "add":
		return cmdEnvAdd(rest)
	case "list":
		return cmdEnvList(rest)
	case "find":
		return cmdEnvFind(rest)
	case "status":
		return cmdEnvStatus(rest)
	case "refresh":
		return cmdEnvRefresh(rest)
	case "enter":
		return cmdEnvEnter(rest)
	case "exec":
		return cmdEnvExec(rest)
	case "policy":
		return cmdEnvPolicy(rest)
	case "migrate":
		return cmdEnvMigrate(rest)
	case "gc":
		return cmdEnvGC(rest)
	case "reclaim":
		return cmdEnvReclaim(rest)
	case "maintain":
		return cmdEnvMaintain(rest)
	case "prune":
		return cmdEnvPrune(rest)
	case "remove":
		return cmdEnvRemove(rest)
	default:
		envUsage(os.Stdout)
		return fmt.Errorf("unknown env command %q", sub)
	}
}

func envUsage(w io.Writer) {
	fmt.Fprint(w, `Create and manage git-worktree development environments.

Usage:
  xwing env <command> [flags]

Commands:
  set      Create or join an environment with searchable metadata
  adopt    Bring ticket branches or a pull request into an environment
  show     Inspect the current or selected environment
  current  Print the enclosing environment identity or path
  rename   Change an environment's display name
  open     Enter an environment root with optional hooks
  repair   Retry incomplete setup and refresh with optional hooks
  attach   Attach a configured repository to the current environment
  copy     Copy selected local files from the source checkout
  edit     Edit the current or selected environment manifest
  archive  Retain an environment outside the active set
  delete   Permanently delete a workspace or archive, preserving Git branches
  close    Stop owned apps and tools, then retain a restorable archive
  restore  Restore an archived environment
  land     Verify and fast-forward a source repository
  publish  Push member branches and deliver by each repository's policy
  links    Resolve an environment's ticket and pull-request links
  handoff  Exchange retained work artifacts
  evidence Print environment-owned or project evidence paths
  scratch  Print per-environment scratch paths
  hold     Keep an environment for work outside Xwing, such as agent threads
  pin      Pin an environment against automatic archiving and deletion
  unpin    Remove a user pin from an environment
  bundle   Assemble, update, inspect, and prune integration bundle environments
  branch   Rename a managed repository branch
  activity Inspect environment events
  health   Summarize environment health
  doctor   Diagnose environment problems
  context  Inspect environment, candidates, health, and agent sessions together
  create   Create an empty named session (repo+branch compatibility is supported)
  add      Add a repository worktree to a session
  list     List xwing-managed environments
  find     Find sessions containing a repository
  status   Show repository freshness and membership for a session
  refresh  Fetch or rebase a session according to its policy
  enter    Refresh a session and print a repository worktree path
  exec     Refresh a session, then run a command in one repository
  policy   Configure refresh and published-branch behavior
  migrate  Import legacy repo+branch environments without moving them
  gc       Archive inactive environments, delete safe old archives, reclaim interrupted creations
  reclaim  Recover disk from build output and installs a command rebuilds
  maintain Trim the Go build cache and worktree junk; report idle environments
  prune    Forget an environment whose checkout is already gone (idempotent)
  remove   Remove an environment (refuses if dirty unless --force)

New sessions use the canonical ~/.xwing/envs/<number> path. Their immutable
IDs remain in their manifests; names and optional tickets are mutable metadata.
Older ~/.xwing/envs/<id> and ~/.xwing/sessions/<id> sessions remain readable,
and existing ~/.xwing/worktrees/<repo>/<branch> environments migrate in place.

Use "xwing env <command> --help" for more information.
`)
}

func cmdEnvCreate(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Create an empty named development session, optionally associated with a
ticket as metadata. A session receives repository worktrees through env add.
The compatible repo+branch form creates or joins the session named by the branch.
Choose a task branch; the repository default branch is reserved for its source
checkout and may still be used as --base.

Usage:
  xwing env create --name <name> [--ticket <key>] [--freshness <policy>] [-o json]
  xwing env create --repo <path-or-name> --branch <branch> [--base <ref>] [--install] [--pin] [-o json]

Flags:
  --name <name>          human-readable session name
  --ticket <key>         optional ticket association (metadata, not identity)
  --freshness <policy>   off, fetch, rebase, or stash-rebase (default: fetch)
  --published <policy>   deny or allow rewriting a published branch (default: deny)
  --repo <path-or-name>  optionally add this repository at creation
  --branch <branch>      branch to check out (created from --base if new)
  --base <ref>           ref a new branch forks from (default: repo default branch)
  --install              install configured repository dependencies after adding --repo
  --pin                  pin the environment to the tool store's current
                         revisions, so a release cannot swap a tool under it
  -o <fmt>               output format: pretty|json|plain (json when piped)

The repo+branch form remains compatible and joins or creates the session
named by the branch. New automation should create a session, then use env add.
Creation captures global copy rules. Adding a repository copies selected local
files, including .envrc, while honoring exclusions and preserving existing files.
Configured dependencies are not installed unless --install is passed; run
xwing env refresh or xwing app install later when you need them.
`)
		return nil
	}
	var repo, branch, base, out, name, ticket, freshness, published string
	var pin, install bool
	rest, err := extractFlags(args,
		map[string]*string{
			"repo": &repo, "branch": &branch, "base": &base, "o": &out, "name": &name,
			"ticket": &ticket, "freshness": &freshness, "published": &published,
		},
		map[string]*bool{"pin": &pin, "install": &install})
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("create", rest); err != nil {
		return err
	}
	if install && repo == "" {
		return fmt.Errorf("--install requires --repo")
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	var repoConfig config.Repository
	var configured bool
	if repo != "" {
		repo, repoConfig, configured, err = resolveRepositorySetup(cfg, repo)
		if err != nil {
			return err
		}
		if base == "" {
			base = repoConfig.DefaultBranch
		}
	}
	if repo != "" {
		taskBranch := branch
		if taskBranch == "" {
			taskBranch = name
		}
		if taskBranch == "" {
			taskBranch = ticket
		}
		if taskBranch != "" {
			if err := env.ValidateTaskBranch(repo, taskBranch); err != nil {
				return err
			}
		}
	}
	if name != "" || ticket != "" || repo == "" {
		if name == "" {
			name = ticket
		}
		session, created, err := env.CreateSession(name, ticket, env.FreshnessPolicy(freshness), env.PublishedPolicy(published))
		if err != nil {
			return err
		}
		session, err = captureSessionCopyPolicy(session, cfg)
		if err != nil {
			return err
		}
		if ticket != "" {
			session = syncNamedLinkTitles(session, []string{ticket}, nil)
		}
		if repo != "" {
			if branch == "" {
				branch = name
			}
			var result env.Result
			_, result, err = addRepositoryWithCopy(session.ID, repo, branch, base, cfg, repoConfig, configured, install)
			if err != nil {
				return err
			}
			if created {
				cleanupArchivedAfterCreate()
			}
			return printCreateResult(result, pin, out)
		}
		if created {
			cleanupArchivedAfterCreate()
		}
		if wantJSON(out) {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{"session": session, "created": created})
		}
		verb := "reused"
		if created {
			verb = "created"
		}
		fmt.Printf("%s #%03d %s at %s\n", verb, session.Number, session.Name, env.SessionPath(session.ID))
		return nil
	}
	if strings.TrimSpace(branch) == "" {
		return fmt.Errorf("branch is required")
	}
	session, created, err := env.CreateSession(branch, "", env.FreshnessPolicy(freshness), env.PublishedPolicy(published))
	if err != nil {
		return err
	}
	_, res, err := addRepositoryWithCopy(session.ID, repo, branch, base, cfg, repoConfig, configured, install)
	if err != nil {
		return err
	}
	if created {
		cleanupArchivedAfterCreate()
	}
	return printCreateResult(res, pin, out)
}

// printCreateResult reports a created environment. Pinning is opt-in while the
// tool store is a prototype: an environment created without --pin resolves
// tools from PATH as before.
func printCreateResult(res env.Result, pin bool, out string) error {
	out2 := createOutput{Result: res}
	if pin {
		m, err := toolstore.Pin(res.Path, res.State)
		if err != nil {
			return fmt.Errorf("environment created at %s but pinning failed: %w", res.Path, err)
		}
		out2.Pin = &m
	}
	printDependencyStanzaHint(res)
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(out2)
	}
	printDependencyWarnings(res.DependencyWarnings)
	verb := "reused"
	if res.Created {
		verb = "created"
	}
	if res.SessionID != "" {
		session, err := env.FindSession("id:" + res.SessionID)
		if err != nil {
			return err
		}
		fmt.Printf("%s #%03d %s [%s]\n", verb, session.Number, res.Path, res.Branch)
	} else {
		fmt.Printf("%s %s [%s]\n", verb, res.Path, res.Branch)
	}
	if len(res.Wired) > 0 {
		fmt.Printf("  wired: %s\n", strings.Join(res.Wired, ", "))
	}
	if res.State != "" {
		fmt.Printf("  state: %s\n", res.State)
	}
	if res.RefreshReason != "" {
		fmt.Printf("  note: %s\n", res.RefreshReason)
	}
	if out2.Pin != nil {
		printPin(*out2.Pin)
	}
	return nil
}

// printDependencyStanzaHint names package roots the configuration does not
// cover. It stays on stderr so JSON consumers keep a clean stdout, and it never
// changes the command's exit status or the configuration file.
func printDependencyStanzaHint(res env.Result) {
	roots := slices.DeleteFunc(env.UnconfiguredDependencyRoots(res.Path, res.Dependencies), func(root env.DependencyRoot) bool {
		return root.AppInstall
	})
	if len(roots) == 0 {
		return
	}
	names := make([]string, 0, len(roots))
	for _, root := range roots {
		names = append(names, root.Path)
	}
	fmt.Fprintf(os.Stderr, "dependency hint: %s has a lockfile that no dependencies entry covers; add to %s:\n%s",
		strings.Join(names, ", "), config.Path(), env.DependencyStanza(res.Repo, roots))
}

// createOutput embeds Result so a consumer that never asks for a pin sees the same
// flat object it always did.
type createOutput struct {
	env.Result
	Pin *toolstore.Manifest `json:"pin,omitempty"`
}

const envListHelp = `List the worktrees of Xwing sessions under ~/.xwing/envs/<number> and older
environments retained in place, or with --sessions every active and archived
environment.

Usage:
  xwing env list [--sessions] [-o json]

Flags:
  --sessions  list environments rather than worktrees, including empty and
              archived ones, without migrating or recording activity. JSON is
              one object per environment: kind "environment", id, number, name,
              ticket, tickets, pull_requests, pinned, holds, status (active or
              archived), path, created_at, updated_at, archived_at, and
              repositories with name, source, path and branch. Plain prints one
              ID per line.
  -o <fmt>    output format: pretty|json|plain (json when piped)
`

func cmdEnvList(args []string) error {
	var out string
	var sessions, help bool
	rest, err := extractFlags(args, map[string]*string{"o": &out}, map[string]*bool{"sessions": &sessions, "help": &help, "h": &help})
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("list", rest); err != nil {
		return err
	}
	if help {
		if wantJSON(out) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": envListHelp})
		}
		fmt.Print(envListHelp)
		return nil
	}
	if sessions {
		return printSessionCatalog(out)
	}
	entries, err := env.List()
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return ndjson.Write(os.Stdout, entries)
	}
	if len(entries) == 0 {
		fmt.Println("no environments")
		return nil
	}
	for _, e := range entries {
		fmt.Printf("%s\t%s\t%s\n", e.Repo, e.Branch, e.Path)
	}
	return nil
}

// sessionCatalogInvocation reports `env list --sessions`, which observes
// environments and must not record activity or notice state.
func sessionCatalogInvocation(cmd string, args []string) bool {
	return cmd == "env" && len(args) > 0 && args[0] == "list" && slices.Contains(args[1:], "--sessions")
}

type catalogEnvironment struct {
	Kind         string              `json:"kind"`
	ID           string              `json:"id"`
	Number       int                 `json:"number"`
	Name         string              `json:"name"`
	Ticket       string              `json:"ticket,omitempty"`
	Tickets      []env.Annotation    `json:"tickets,omitempty"`
	PullRequests []env.Annotation    `json:"pull_requests,omitempty"`
	Pinned       bool                `json:"pinned,omitempty"`
	Holds        []env.Hold          `json:"holds,omitempty"`
	Status       string              `json:"status"`
	Path         string              `json:"path"`
	CreatedAt    string              `json:"created_at"`
	UpdatedAt    string              `json:"updated_at"`
	ArchivedAt   string              `json:"archived_at,omitempty"`
	Repositories []catalogRepository `json:"repositories"`
}

type catalogRepository struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Path   string `json:"path"`
	Branch string `json:"branch"`
}

func catalogTickets(s env.Session) []env.Annotation {
	tickets := append([]env.Annotation(nil), s.Tickets...)
	if s.Ticket != "" {
		present := false
		for _, t := range tickets {
			if strings.EqualFold(t.Value, s.Ticket) {
				present = true
				break
			}
		}
		if !present {
			tickets = append(tickets, env.Annotation{Value: s.Ticket, CreatedAt: s.CreatedAt})
		}
	}
	return tickets
}

func printSessionCatalog(out string) error {
	active, archived, err := env.InspectAllSessions()
	if err != nil {
		return err
	}
	allHolds, err := env.ListHolds()
	if err != nil {
		return err
	}
	holdsBySession := make(map[string][]env.Hold, len(allHolds))
	for _, h := range allHolds {
		holdsBySession[h.SessionID] = append(holdsBySession[h.SessionID], h)
	}
	records := make([]catalogEnvironment, 0, len(active)+len(archived))
	for _, s := range append(active, archived...) {
		path := s.Path
		if path == "" {
			path = env.SessionStoragePath(s)
		}
		r := catalogEnvironment{
			Kind:         "environment",
			ID:           s.ID,
			Number:       s.Number,
			Name:         s.Name,
			Ticket:       s.Ticket,
			Tickets:      catalogTickets(s),
			PullRequests: append([]env.Annotation(nil), s.PullRequests...),
			Status:       "active",
			Path:         path,
			CreatedAt:    s.CreatedAt,
			UpdatedAt:    s.UpdatedAt,
			ArchivedAt:   s.ArchivedAt,
			Repositories: make([]catalogRepository, 0, len(s.Repositories)),
		}
		if s.Status == "archived" {
			r.Status = "archived"
		}
		if sessionHolds := holdsBySession[s.ID]; len(sessionHolds) > 0 {
			r.Holds = append([]env.Hold(nil), sessionHolds...)
			for _, h := range sessionHolds {
				if h.Owner == pinHoldOwner && h.Key == pinHoldKey {
					r.Pinned = true
					break
				}
			}
		}
		for _, repo := range s.Repositories {
			r.Repositories = append(r.Repositories, catalogRepository{Name: repo.Name, Source: repo.Source, Path: repo.Path, Branch: repo.Branch})
		}
		records = append(records, r)
	}
	sort.Slice(records, func(i, j int) bool {
		if records[i].Number != records[j].Number {
			return records[i].Number < records[j].Number
		}
		return records[i].ID < records[j].ID
	})
	switch outMode(out) {
	case "json":
		return ndjson.Write(os.Stdout, records)
	case "plain":
		for _, r := range records {
			fmt.Println(r.ID)
		}
		return nil
	}
	if len(records) == 0 {
		fmt.Println("no environments")
	}
	for _, r := range records {
		fmt.Printf("#%03d\t%s\t%s\t%d repositories\t%s\n", r.Number, r.Status, r.Name, len(r.Repositories), r.Path)
	}
	return nil
}

func cmdEnvPrune(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Reclaim the record of a worktree whose checkout is already gone: forget it in
the session manifest that still lists it, and prune the source repository's
worktree registration.

This is the retry half of remove. A removal interrupted between deleting the
checkout and updating the manifest leaves a session describing a repository
nothing can enter, and remove refuses that state ("no environment at <path>")
because there is genuinely nothing left to remove. Prune finishes the job.

It is idempotent: a path no session records is a success that reports
pruned=false, so a caller retrying after a crash never has to know whether it
was the one that cleaned up. A checkout that still exists is refused -- use
remove, which takes the uncommitted-work guard with it.

Usage:
  xwing env prune [--session environment] [--repo name] [-o json]
  xwing env prune <path-or-id> [-o json]

Arguments:
  <path-or-id>   a worktree path; an environment number (498 or #498), the
                 <number> in ~/.xwing/envs/<number> and the "number" field of
                 "env list -o json", when that session holds exactly one
                 worktree; or a "<repo>/<branch>" id under ~/.xwing/worktrees

Flags:
  -o <fmt>   output format: pretty|json|plain (json when piped)
`)
		return nil
	}
	var out, session, repo string
	rest, err := extractFlags(args, map[string]*string{"o": &out, "session": &session, "repo": &repo}, nil)
	if err != nil {
		return err
	}
	if session != "" || repo != "" || len(rest) == 0 {
		ref, err := resolveSessionReference("prune", session, rest)
		if err != nil {
			return err
		}
		selected, err := env.FindSession(ref)
		if err != nil {
			return err
		}
		member, err := selectSessionRepo(selected, repo)
		if err != nil {
			return err
		}
		rest = []string{member.Path}
	}
	if len(rest) == 0 {
		return fmt.Errorf("prune needs a target: xwing env prune <path-or-id>")
	}
	if len(rest) > 1 {
		return fmt.Errorf("prune takes one target, got %d", len(rest))
	}
	entry, pruned, err := env.Prune(rest[0])
	if err != nil {
		return err
	}
	// safety: an environment that was already forgotten has no pins left to release, and Unpin
	// is a no-op there.
	unpinned, err := toolstore.Unpin(entry.Path)
	if err != nil {
		return fmt.Errorf("pruned %s but could not release its tool pins: %w", entry.Path, err)
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"path":     entry.Path,
			"repo":     entry.Repo,
			"branch":   entry.Branch,
			"session":  entry.SessionID,
			"pruned":   pruned,
			"unpinned": unpinned,
		})
	}
	if !pruned {
		fmt.Printf("nothing recorded for %s\n", entry.Path)
		return nil
	}
	fmt.Printf("pruned %s\n", entry.Path)
	if unpinned > 0 {
		fmt.Printf("  released %d tool pin(s)\n", unpinned)
	}
	return nil
}

func cmdEnvRemove(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Remove an environment. Refuses a worktree with uncommitted changes unless
--force is passed, and refuses any worktree or session that external work holds
(xwing env hold list), even with --force. A checkout whose source repository has been deleted or
moved is an orphan: git cannot open it, so the uncommitted-work guard cannot
run and --force is required to delete it outright.

Removal also deletes the local branch when the repository's merge target
already contains it, and reports what became of each branch.

Usage:
  xwing env remove <path-or-id> [--force] [--keep-branch] [-o json]
  xwing env remove [--session <id|name|ticket>] [--repo name] [--force] [--keep-branch] [-o json]

Arguments:
  <path-or-id>   a worktree path; an environment number (498 or #498), the
                 <number> in ~/.xwing/envs/<number> and the "number" field of
                 "env list -o json", when that session holds exactly one
                 worktree; or a "<repo>/<branch>" id under ~/.xwing/worktrees

Flags:
  --session  remove a whole session: every repository worktree it holds, its
             manifest, and its directory (a session that owns no worktree yet
             has no path to name, so only this form can reclaim it)
  --repo     remove only the selected repository from the environment
  --force    remove even if the worktree has uncommitted changes, delete
             an orphaned checkout whose repository is gone, and unregister a
             worktree git left locked "initializing" by an interrupted add
  --keep-branch
             keep every local branch; removal otherwise deletes one the
             repository's merge target already contains, judged from the last
             fetch, and always keeps one holding unmerged commits
  -o <fmt>   output format: pretty|json|plain (json when piped)
`)
		return nil
	}
	var out, session, repo string
	var force, keepBranch bool
	rest, err := extractFlags(args,
		map[string]*string{"o": &out, "session": &session, "repo": &repo},
		map[string]*bool{"force": &force, "f": &force, "keep-branch": &keepBranch})
	if err != nil {
		return err
	}
	if repo != "" {
		ref, err := resolveSessionReference("remove", session, rest)
		if err != nil {
			return err
		}
		selected, err := env.FindSession(ref)
		if err != nil {
			return err
		}
		member, err := selectSessionRepo(selected, repo)
		if err != nil {
			return err
		}
		rest, session = []string{member.Path}, ""
	}
	if session != "" {
		if len(rest) > 0 {
			return fmt.Errorf("remove takes a session or a worktree target, not both")
		}
		return removeWholeSession(session, force, keepBranch, out)
	}
	if len(rest) == 0 {
		session, err = resolveSessionReference("remove", session, rest)
		if err != nil {
			return fmt.Errorf("remove needs a target or an enclosing environment: xwing env remove <path-or-id>")
		}
		return removeWholeSession(session, force, keepBranch, out)
	}
	if len(rest) > 1 {
		return fmt.Errorf("remove takes one target, got %d", len(rest))
	}
	entry, err := env.Remove(rest[0], force, keepBranch)
	if err != nil {
		return err
	}
	// safety: dropping the pin here is the fast path, not the only one: the collector also
	// drops references whose worktree is gone.
	unpinned, err := toolstore.Unpin(entry.Path)
	if err != nil {
		return fmt.Errorf("removed %s but could not release its tool pins: %w", entry.Path, err)
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"path":        entry.Path,
			"repo":        entry.Repo,
			"branch":      entry.Branch,
			"removed":     true,
			"unpinned":    unpinned,
			"branch_fate": entry.BranchFate,
		})
	}
	fmt.Printf("removed %s\n", entry.Path)
	fmt.Printf("  %s\n", branchDisposition(entry))
	if unpinned > 0 {
		fmt.Printf("  released %d tool pin(s)\n", unpinned)
	}
	return nil
}

// branchDisposition says what became of a removed worktree's branch, so a
// deletion is never silent and a surviving branch names itself and its reason
// for hand cleanup.
func branchDisposition(entry env.Entry) string {
	switch entry.BranchFate {
	case env.BranchDeleted:
		return fmt.Sprintf("deleted branch %s (already merged)", entry.Branch)
	case env.BranchUnmerged:
		return fmt.Sprintf("kept branch %s (holds commits the merge target does not)", entry.Branch)
	case env.BranchKept:
		return fmt.Sprintf("kept branch %s (--keep-branch)", entry.Branch)
	case env.BranchIsDefault:
		return fmt.Sprintf("kept branch %s (the repository's default branch)", entry.Branch)
	case env.BranchDeleteFailed:
		return fmt.Sprintf("kept branch %s (git refused to delete it)", entry.Branch)
	default:
		return "no branch to release"
	}
}

func removeWholeSession(ref string, force, keepBranch bool, out string) error {
	session, removed, err := env.RemoveSession(ref, force, keepBranch)
	if err != nil {
		return err
	}
	unpinned := 0
	for _, entry := range removed {
		released, unpinErr := toolstore.Unpin(entry.Path)
		if unpinErr != nil {
			return fmt.Errorf("removed session %s but could not release the tool pins of %s: %w", session.ID, entry.Path, unpinErr)
		}
		unpinned += released
	}
	if wantJSON(out) {
		worktrees := make([]string, 0, len(removed))
		branches := make([]string, 0, len(removed))
		for _, entry := range removed {
			worktrees = append(worktrees, entry.Path)
			if entry.BranchFate == env.BranchDeleted {
				branches = append(branches, entry.Branch)
			}
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"session":          session.ID,
			"name":             session.Name,
			"ticket":           session.Ticket,
			"path":             env.SessionPath(session.ID),
			"worktrees":        worktrees,
			"removed":          true,
			"unpinned":         unpinned,
			"branches_deleted": branches,
		})
	}
	fmt.Printf("removed session %s (%s)\n", session.ID, session.Name)
	for _, entry := range removed {
		fmt.Printf("  removed %s\n", entry.Path)
		fmt.Printf("    %s\n", branchDisposition(entry))
	}
	if unpinned > 0 {
		fmt.Printf("  released %d tool pin(s)\n", unpinned)
	}
	return nil
}
