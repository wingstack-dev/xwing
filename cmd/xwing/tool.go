package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/ndjson"
	"github.com/wingstack-dev/xwing/internal/toolstore"
)

// defaultGrace is long enough that an environment created between two daily sweeps
// re-references the revision before the second one deletes it.
const defaultGrace = 24 * time.Hour

func cmdTool(args []string) error {
	if len(args) == 0 {
		toolUsage(os.Stdout)
		return nil
	}
	sub := args[0]
	rest := args[1:]
	if candidateArgs(rest) || currentSessionCandidateCommand(sub, rest) || sub == "run" || sub == "remove" {
		switch sub {
		case "install", "list", "resolve", "run", "remove":
			return cmdToolCandidate(sub, rest)
		default:
			return fmt.Errorf("unknown session tool command %q", sub)
		}
	}
	if sub == "--help" || sub == "-h" {
		toolUsage(os.Stdout)
		return nil
	}
	switch sub {
	case "install":
		return cmdToolInstall(rest)
	case "list", "ls":
		return cmdToolList(rest)
	case "pin":
		return cmdToolPin(rest)
	case "resolve":
		return cmdToolResolve(rest)
	case "gc":
		return cmdToolGC(rest)
	default:
		toolUsage(os.Stdout)
		return fmt.Errorf("unknown tool command %q", sub)
	}
}

func currentSessionCandidateCommand(sub string, args []string) bool {
	if sub != "install" && sub != "list" && sub != "resolve" {
		return false
	}
	for _, arg := range args {
		if arg == "--env" || strings.HasPrefix(arg, "--env=") {
			return false
		}
	}
	_, err := env.SessionForPath(".")
	return err == nil
}

func toolUsage(w io.Writer) {
	fmt.Fprint(w, `Keep every installed revision of a tool side by side so an environment can
hold one for its whole life.

Usage:
  xwing tool <command> [flags]

Commands:
  install   Run a session install hook, or build a stable commit into the store
  list      Inspect session candidates or stable store revisions
  pin       Pin an existing environment to the store's current revisions
  resolve   Inspect a session candidate or resolve an environment pin
  run       Run a session candidate through its private runtime profile
  remove    Unpublish a session candidate; preserve runtime data
  gc        Reclaim stable revisions nothing references

The store lives at $XWING_TOOLSTORE, else ~/.xwing/toolstore, as
<tool>/revs/<commit>/<tool> with a <tool>/current symlink. Installing writes a
new revision and moves the pointer; it never rewrites a path a pin resolves,
and it never writes to $GOBIN, so the binary on PATH is untouched.

Session candidates use repository-owned .xwing-env.yaml install hooks:
  xwing tool install [--session <environment>] --repo <repository>
  xwing tool list [--session <environment>]
  xwing tool resolve [--session <environment>] <tool>
A candidate command without --session uses the enclosing environment.
A candidate launcher x-<tool>-<environment-number> selects its configured runtime.
An installer without a runtime profile builds an artifact and refuses execution.
Stable pins remain separate from work-in-progress candidates.

Use "xwing tool <command> --help" for more information.
`)
}

func cmdToolInstall(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Build a checkout's commit into the tool store and move the tool's current
pointer to it. Environments already holding a pin keep the revision they
pinned; environments created afterward pick up the new one.

Usage:
  xwing tool install [--session <environment>] --repo <attached-repository> [--tool <name>] [-o json]
  xwing tool install --repo <path-or-name> [--rev <ref>] [--tool <name>] [--no-promote] [-o json]

Flags:
  --session <reference> run the attached repository install hook, including WIP; defaults to the enclosing environment
  --repo <path-or-name>  repository path, or a name resolved under ~/code
  --rev <ref>            commit to build (default: the checkout's HEAD)
  --tool <name>          command under ./cmd to build (default: the module name)
  --no-promote           write the revision without moving the current pointer
  -o <fmt>               output format: pretty|json|plain (json when piped)

Without --session, it refuses uncommitted changes and a build whose
recorded commit is not the one requested -- a revision nothing identifies is
worse than no revision.
`)
		return nil
	}
	var repo, rev, tool, out string
	var noPromote bool
	if _, err := extractFlags(args,
		map[string]*string{"repo": &repo, "rev": &rev, "tool": &tool, "o": &out},
		map[string]*bool{"no-promote": &noPromote}); err != nil {
		return err
	}
	path, _, err := env.ResolveRepo(repo)
	if err != nil {
		return err
	}
	res, err := toolstore.Install(path, rev, tool, !noPromote)
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	verb := "reused"
	if res.Built {
		verb = "built"
	}
	fmt.Printf("%s %s@%s\n  %s\n", verb, res.Tool, short(res.Rev), res.Path)
	switch {
	case res.Promoted && res.Previous != "":
		fmt.Printf("  current: %s → %s\n", short(res.Previous), short(res.Rev))
	case res.Promoted:
		fmt.Printf("  current: %s\n", short(res.Rev))
	default:
		fmt.Printf("  current unchanged: %s\n", short(res.Previous))
	}
	return nil
}

func cmdToolList(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Show the tool store: every revision, which one the current pointer resolves,
and which environments pin it.

Usage:
  xwing tool list [--session <environment>] [--tool <name>] [-o json]

Flags:
  --session <reference> inspect worktree candidates and private runtime paths
  --tool <name>  show one tool instead of all of them
  -o <fmt>       output format: pretty|json|plain (json when piped)
`)
		return nil
	}
	var only, out string
	if _, err := extractFlags(args, map[string]*string{"tool": &only, "o": &out}, nil); err != nil {
		return err
	}
	tools, err := toolstore.Tools()
	if err != nil {
		return err
	}
	revs := []toolstore.Revision{}
	for _, t := range tools {
		if only != "" && t != only {
			continue
		}
		rs, err := toolstore.Revisions(t)
		if err != nil {
			return err
		}
		revs = append(revs, rs...)
	}
	if wantJSON(out) {
		return ndjson.Write(os.Stdout, revs)
	}
	if len(revs) == 0 {
		fmt.Printf("no revisions in %s\n", toolstore.Root())
		return nil
	}
	for _, r := range revs {
		marker := " "
		if r.Current {
			marker = "*"
		}
		fmt.Printf("%s %s@%s  pins=%d\n", marker, r.Tool, short(r.Rev), len(r.Refs))
		for _, ref := range r.Refs {
			fmt.Printf("      %s\n", ref)
		}
	}
	fmt.Printf("(* = current)\n")
	return nil
}

func cmdToolPin(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Pin an existing environment to the store's current revisions: record the
manifest, write a shim directory, and register the environment against each
revision so the collector cannot reclaim it.

Usage:
  xwing tool pin --env <worktree-path> [-o json]

Flags:
  --env <path>  the environment's worktree (under ~/.xwing/worktrees)
  -o <fmt>      output format: pretty|json|plain (json when piped)

Put the printed bin directory ahead of ~/.go/bin on PATH for work in that
environment. The pin lives and dies with the worktree.
`)
		return nil
	}
	var worktree, out string
	if _, err := extractFlags(args, map[string]*string{"env": &worktree, "o": &out}, nil); err != nil {
		return err
	}
	if strings.TrimSpace(worktree) == "" {
		return fmt.Errorf("pin needs an environment: xwing tool pin --env <worktree-path>")
	}
	abs, err := filepath.Abs(worktree)
	if err != nil {
		return err
	}
	state, err := env.StateForWorktree(abs)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(state, 0o755); err != nil {
		return err
	}
	m, err := toolstore.Pin(abs, state)
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(m)
	}
	printPin(m)
	return nil
}

func printPin(m toolstore.Manifest) {
	fmt.Printf("pinned %s\n", m.Worktree)
	names := make([]string, 0, len(m.Tools))
	for t := range m.Tools {
		names = append(names, t)
	}
	sort.Strings(names)
	for _, t := range names {
		fmt.Printf("  %s@%s\n", t, short(m.Tools[t]))
	}
	if len(m.Tools) == 0 {
		fmt.Printf("  (the store holds no tool with a current pointer yet)\n")
	}
	fmt.Printf("  bin: %s\n", m.Bin)
	fmt.Printf("  export PATH=%q:$PATH\n", m.Bin)
}

func cmdToolResolve(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Print the binary an environment resolves for a tool, straight from its pin.
This is the check that answers "what will this environment actually run" without
trusting anything but the store.

Usage:
  xwing tool resolve [--session <environment>] <tool> [-o json]
  xwing tool resolve --env <worktree-path> <tool> [-o json]

Flags:
  --env <path>  the environment's worktree
  -o <fmt>      output format: pretty|json|plain (json when piped)

It fails when the pinned revision is gone rather than naming the current one.
An unpinned environment is reported as unpinned, not silently resolved.
`)
		return nil
	}
	var worktree, out string
	rest, err := extractFlags(args, map[string]*string{"env": &worktree, "o": &out}, nil)
	if err != nil {
		return err
	}
	if len(rest) != 1 {
		return fmt.Errorf("resolve needs one tool name: xwing tool resolve --env <worktree-path> <tool>")
	}
	tool := rest[0]
	abs, err := filepath.Abs(worktree)
	if err != nil {
		return err
	}
	state, err := env.StateForWorktree(abs)
	if err != nil {
		return err
	}
	m, ok, err := toolstore.Load(state)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%s holds no pin: create it with --pin, or run `xwing tool pin --env %s`", abs, abs)
	}
	rev, pinned := m.Tools[tool]
	if !pinned {
		return fmt.Errorf("%s pins no revision of %q; its pin covers: %s", abs, tool, strings.Join(sortedKeys(m.Tools), ", "))
	}
	path, err := toolstore.Resolve(tool, rev)
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{
			"worktree": abs, "tool": tool, "rev": rev, "path": path,
		})
	}
	fmt.Println(path)
	return nil
}

func cmdToolGC(args []string) error {
	if helpRequested(args) {
		fmt.Print(`Reclaim revisions nothing references.

Usage:
  xwing tool gc [--grace <duration>] [-o json]

Flags:
  --grace <duration>  how long an unreferenced revision waits before deletion
                      (default: 24h)
  -o <fmt>            output format: pretty|json|plain (json when piped)

A revision the current pointer resolves, or that any live environment pins, is
never deleted. Deletion takes two passes: the first marks an unreferenced
revision, a later one removes it if it is still unreferenced and the mark has
aged past --grace. An environment that pins a revision in between clears the
mark, so the window where a new pin could race a delete does not exist.

References whose worktree is gone are dropped first, which is what keeps the
store from growing forever as environments come and go.
`)
		return nil
	}
	var graceArg, out string
	if _, err := extractFlags(args, map[string]*string{"grace": &graceArg, "o": &out}, nil); err != nil {
		return err
	}
	grace := defaultGrace
	if graceArg != "" {
		d, err := time.ParseDuration(graceArg)
		if err != nil {
			return fmt.Errorf("--grace %q is not a duration (try 24h, 30m, 0): %w", graceArg, err)
		}
		if d < 0 {
			return fmt.Errorf("--grace must not be negative, got %s", d)
		}
		grace = d
	}
	res, err := toolstore.GC(grace, time.Now())
	if err != nil {
		return err
	}
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(res)
	}
	for _, s := range res.StaleRefs {
		fmt.Printf("dropped stale pin  %s\n", s)
	}
	for _, s := range res.Held {
		fmt.Printf("held               %s\n", s)
	}
	for _, s := range res.Marked {
		fmt.Printf("marked unreferenced %s\n", s)
	}
	for _, s := range res.Deleted {
		fmt.Printf("deleted            %s\n", s)
	}
	fmt.Printf("freed %d bytes\n", res.Freed)
	return nil
}

func short(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
