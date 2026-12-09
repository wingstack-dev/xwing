package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/wingstack-dev/xwing/internal/buildmeta"
	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
	"github.com/wingstack-dev/xwing/internal/staleness"
)

func cmdUpdate(args []string) error {
	options, err := parseUpdateOptions(args)
	if err != nil {
		return err
	}
	if options.Help {
		text := "xwing update [--check] [--dir <checkout>] [-o pretty|json|plain]\n" +
			"xwing update [--to <commit>] [--yes] [--dir <checkout>] [-o pretty|json|plain]\n\n" +
			"--check compares the native install target with the local source used by update.\nIt does not fetch, install, change the checkout, or start services. Status exits:\n0 current/ahead; 1 update_available; 2 unknown/diverged/error. Plain prints status.\n\n" +
			"Without --to, update fetches origin and fast-forwards the checkout when it is\nclean and on the default branch; otherwise it says why the checkout stays behind\nand builds its current HEAD. --to builds a selected commit in a temporary\nworktree and leaves the checkout alone. --yes accepts breaking changes without\nprompting. These flags cannot accompany --check. Progress is written to stderr.\n"
		if options.Output == "json" {
			return json.NewEncoder(os.Stdout).Encode(struct {
				Kind string `json:"kind"`
				Text string `json:"text"`
			}{"help", text})
		}
		_, err = fmt.Fprint(os.Stdout, text)
		return err
	}
	if options.Check {
		return runUpdateCheck(options)
	}
	dir := options.Dir
	to := options.To
	yes := options.Yes
	if !options.DirSet {
		dir = env.SourceDir()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(abs, "go.mod")); err != nil {
		return fmt.Errorf("no xwing checkout at %s: set $XWING_SOURCE_DIR or pass --dir <repo>", abs)
	}
	dir = abs

	if to == "" {
		syncSource(os.Stderr, dir)
	}

	destination, err := nativeUpdateDestination("xwing", dir)
	if err != nil {
		return err
	}
	before, _, beforeReason := readUpdateArtifact(destination)
	installed := before.Revision
	dirty := before.Dirty == nil || *before.Dirty

	targetRef := "HEAD"
	if to != "" {
		targetRef = to
	}
	target, err := gitOut(dir, "rev-parse", targetRef)
	if err != nil {
		return fmt.Errorf("cannot resolve %q in %s: %w", targetRef, dir, err)
	}

	if installed != "" && installed == target && !dirty {
		comparison := checkVersionSource(dir, installed, dirty)
		if comparison.State == "same_revision" && comparison.SourceDirty != nil && !*comparison.SourceDirty {
			fmt.Fprintf(os.Stderr, "xwing: already current (%s)\n", short(target))
			writeDashboardUpdateNotice(os.Stderr, destination)
			return writeUpdateResult(options.Output, "xwing", dir, "current", before, before, beforeReason)
		}
	}

	proceed, err := reviewRange(dir, installed, target, dirty, yes)
	if err != nil {
		return err
	}
	if !proceed {
		fmt.Fprintln(os.Stderr, "xwing: update declined")
		return writeUpdateResult(options.Output, "xwing", dir, "declined", before, before, beforeReason)
	}

	// hack: `go install` only builds the tree it runs in, so a target that is not the
	// checkout's HEAD is built in a throwaway detached worktree; the user's checkout
	// never moves.
	buildDir := dir
	if head, _ := gitOut(dir, "rev-parse", "HEAD"); head != target {
		wt, cleanup, err := addWorktree(dir, target)
		if err != nil {
			return err
		}
		defer cleanup()
		buildDir = wt
		fmt.Fprintf(os.Stderr, "xwing: building %s in a temporary worktree (checkout unchanged)\n", short(target))
	}

	fmt.Fprintf(os.Stderr, "xwing: installing from %s ...\n", buildDir)
	cmd, err := buildmeta.Command(buildDir, "install", "./cmd/xwing")
	if err != nil {
		return err
	}
	cmd.Env = append(cmd.Env, "GOBIN="+filepath.Dir(destination))
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go install failed: %w", err)
	}

	after, _, reason := readUpdateArtifact(destination)
	writeDashboardUpdateNotice(os.Stderr, destination)
	return writeUpdateResult(options.Output, "xwing", dir, "updated", before, after, reason)
}

// reviewRange gates a breaking change behind a [y/N] prompt on a TTY, honors
// --yes, and refuses a breaking update when it cannot ask. An unknown, dirty, or
// unreadable installed commit leaves no range to reason about, so it proceeds.
func reviewRange(dir, installed, target string, dirty, yes bool) (bool, error) {
	if installed == "" {
		fmt.Fprintln(os.Stderr, "xwing: binary has no build commit; installing without a change summary")
		return true, nil
	}
	if dirty {
		fmt.Fprintln(os.Stderr, "xwing: binary built from a modified tree; installing without a change summary")
		return true, nil
	}

	changes, err := staleness.Changes(dir, installed, target)
	if err != nil {
		fmt.Fprintf(os.Stderr, "xwing: cannot read %s..%s (%v); installing anyway\n", short(installed), short(target), err)
		return true, nil
	}
	downgrade := false
	from, dest := installed, target
	if len(changes) == 0 {
		if rev, rerr := staleness.Changes(dir, target, installed); rerr == nil && len(rev) > 0 {
			changes, downgrade, from, dest = rev, true, target, installed
		}
	}
	if len(changes) == 0 {
		fmt.Fprintf(os.Stderr, "xwing: %s and %s share no linear range; installing anyway\n", short(installed), short(target))
		return true, nil
	}

	var breaking []staleness.Change
	feats, fixes := 0, 0
	for _, c := range changes {
		if c.Breaking {
			breaking = append(breaking, c)
		}
		switch c.Type {
		case "feat":
			feats++
		case "fix":
			fixes++
		}
	}

	verb := "updating"
	if downgrade {
		verb = "rolling back"
	}

	if len(breaking) == 0 {
		fmt.Fprintf(os.Stderr, "xwing: %s %d commit%s: %d features, %d fixes\n",
			verb, len(changes), plural(len(changes)), feats, fixes)
		return true, nil
	}

	printBreaking(os.Stderr, dir, from, dest, breaking, downgrade)

	refuse := fmt.Errorf("%s includes %d breaking change%s; re-run with --yes to apply unattended",
		verb, len(breaking), plural(len(breaking)))
	switch updateGate(true, yes, isTerminal(os.Stdin)) {
	case actionProceed:
		return true, nil
	case actionPrompt:
		// safety: EOF at the prompt (closed or /dev/null stdin) is an unattended run.
		answer, asked := prompt("Proceed? [y/N] ")
		if !asked {
			return false, refuse
		}
		return answer, nil
	default:
		return false, refuse
	}
}

type updateAction int

const (
	actionProceed updateAction = iota
	actionPrompt
	actionRefuse
)

// updateGate proceeds on a clean range; a breaking range needs an explicit --yes
// or an interactive prompt, and is never applied unattended.
func updateGate(hasBreaking, yes, tty bool) updateAction {
	switch {
	case !hasBreaking, yes:
		return actionProceed
	case tty:
		return actionPrompt
	default:
		return actionRefuse
	}
}

func printBreaking(w *os.File, dir, from, dest string, breaking []staleness.Change, downgrade bool) {
	head := fmt.Sprintf("xwing: %d breaking change%s", len(breaking), plural(len(breaking)))
	if downgrade {
		head += " would be rolled back"
	}
	fmt.Fprintln(w, head+":")
	for _, c := range breaking {
		fmt.Fprintf(w, "  %s %s\n", short(c.Hash), c.Subject)
		if c.BreakingBody != "" {
			fmt.Fprintf(w, "      BREAKING CHANGE: %s\n", c.BreakingBody)
		}
	}
	if lines := changelogBreakingLines(dir); len(lines) > 0 {
		fmt.Fprintln(w, "CHANGELOG.md [Unreleased]:")
		for _, l := range lines {
			fmt.Fprintf(w, "  %s\n", l)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "docs", "migrations")); err == nil {
		fmt.Fprintln(w, "Migration guides: docs/migrations/")
	}
	if url := staleness.CompareURL(dir, from, dest); url != "" {
		fmt.Fprintln(w, "Compare: "+url)
	}
}

// changelogBreakingLines returns the `(Breaking)` bullets from [Unreleased] in
// dir/CHANGELOG.md. Only list items count: prose and fenced code that merely
// mention the marker are not entries.
func changelogBreakingLines(dir string) []string {
	data, err := os.ReadFile(filepath.Join(dir, "CHANGELOG.md"))
	if err != nil {
		return nil
	}
	var lines []string
	inUnreleased := false
	inFence := false
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		if strings.HasPrefix(line, "## ") {
			inUnreleased = strings.Contains(strings.ToLower(line), "[unreleased]")
			continue
		}
		if inUnreleased && isBullet(trimmed) && strings.Contains(trimmed, "(Breaking)") {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

func isBullet(trimmed string) bool {
	return strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ")
}

// syncSource fetches origin and fast-forwards the checkout to origin's default
// branch only when that cannot touch local work: a clean tree, on that branch,
// with no commits of its own. Otherwise it says how far behind the checkout is
// and why it stays there, and update builds the current HEAD. Update never
// force-moves a checkout.
func syncSource(w io.Writer, dir string) {
	if _, err := gitOut(dir, "remote", "get-url", "origin"); err != nil {
		fmt.Fprintf(w, "xwing: %s has no origin remote; building its current HEAD\n", dir)
		return
	}
	if out, err := gitenv.Command(dir, "fetch", "--quiet", "origin").CombinedOutput(); err != nil {
		fmt.Fprintf(w, "xwing: cannot fetch origin in %s (%v: %s); building its current HEAD\n", dir, err, strings.TrimSpace(string(out)))
		return
	}
	branch := "main"
	if ref, err := gitOut(dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		branch = strings.TrimPrefix(ref, "origin/")
	}
	upstream := "origin/" + branch
	behind, err := gitOut(dir, "rev-list", "--count", "HEAD.."+upstream)
	if err != nil {
		fmt.Fprintf(w, "xwing: cannot compare %s with %s; building its current HEAD\n", dir, upstream)
		return
	}
	if behind == "0" {
		return
	}
	var reason string
	if current, _ := gitOut(dir, "branch", "--show-current"); current != branch {
		reason = fmt.Sprintf("it is on %q, not %s", current, branch)
		if current == "" {
			reason = "its HEAD is detached, not on " + branch
		}
	} else if status, err := gitOut(dir, "status", "--porcelain", "--untracked-files=normal"); err != nil || status != "" {
		reason = "it has uncommitted or untracked changes"
	} else if ahead, _ := gitOut(dir, "rev-list", "--count", upstream+"..HEAD"); ahead != "0" {
		reason = fmt.Sprintf("it has %s commit%s not on %s, so a fast-forward is impossible", ahead, plural(atoi(ahead)), upstream)
	} else if out, err := gitenv.Command(dir, "merge", "--ff-only", "--no-overwrite-ignore", "--quiet", upstream).CombinedOutput(); err != nil {
		reason = fmt.Sprintf("the fast-forward failed: %s", strings.TrimSpace(string(out)))
	} else {
		fmt.Fprintf(w, "xwing: fast-forwarded %s by %s commit%s to %s\n", dir, behind, plural(atoi(behind)), upstream)
		return
	}
	fmt.Fprintf(w, "xwing: %s is %s commit%s behind %s and was not updated because %s; building its current HEAD\n", dir, behind, plural(atoi(behind)), upstream, reason)
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// addWorktree checks rev out into a detached worktree under a fresh temp dir and
// returns its path plus a best-effort cleanup, leaving the source checkout and its
// HEAD untouched.
func addWorktree(dir, rev string) (string, func(), error) {
	tmp, err := os.MkdirTemp("", "xwing-build-")
	if err != nil {
		return "", nil, err
	}
	// hack: git worktree add wants a path it can create.
	wt := filepath.Join(tmp, "src")
	if err := gitRun(dir, "worktree", "add", "--detach", "--quiet", wt, rev); err != nil {
		_ = os.RemoveAll(tmp)
		return "", nil, fmt.Errorf("git worktree add %s: %w", short(rev), err)
	}
	cleanup := func() {
		_ = gitRun(dir, "worktree", "remove", "--force", wt)
		_ = os.RemoveAll(tmp)
	}
	return wt, cleanup, nil
}

func gitRun(dir string, args ...string) error {
	cmd := gitenv.Command(dir, args...)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := gitenv.Command(dir, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// prompt reads one line from stdin. asked is false when nothing could be read
// (EOF on a closed or /dev/null stdin), distinguishing a real "no" from an
// unattended run.
func prompt(msg string) (answer, asked bool) {
	fmt.Fprint(os.Stderr, msg)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return false, false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, true
	}
	return false, true
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func installedBinary() string {
	for _, key := range []string{"GOBIN", "GOPATH"} {
		out, err := exec.Command("go", "env", key).Output()
		if err != nil {
			continue
		}
		p := strings.TrimSpace(string(out))
		if p == "" {
			continue
		}
		cand := filepath.Join(p, "xwing")
		if key == "GOPATH" {
			cand = filepath.Join(p, "bin", "xwing")
		}
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	if p, err := exec.LookPath("xwing"); err == nil {
		return p
	}
	return ""
}
