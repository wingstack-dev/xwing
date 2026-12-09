// Package toolstore keeps every installed revision of a tool side by side and lets
// a caller hold one of them for as long as it needs it.
//
//	<root>/<tool>/revs/<rev>/<tool>   the binary built at that commit
//	<root>/<tool>/revs/<rev>/refs/    one file per live pin holding the revision
//	<root>/<tool>/current             symlink to revs/<rev>, moved by a release
//
// Installing never rewrites a path an existing pin resolves. <rev> is the build
// commit each wing tool already reports from `version`.
package toolstore

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// ErrRevisionMissing reports a revision named by a pin or pointer but absent from
// the store. Callers surface it rather than substituting another revision.
var ErrRevisionMissing = errors.New("revision is not in the tool store")

// Root is where the store lives: $XWING_TOOLSTORE when set, else
// <XWING_HOME>/toolstore. One root holds every tool, because the collector and the
// pin index both have to see all of them at once to be correct.
func Root() string {
	if r := os.Getenv("XWING_TOOLSTORE"); r != "" {
		return r
	}
	return filepath.Join(home(), "toolstore")
}

// home mirrors env.Home without importing it, so the store stays independent of
// the worktree package.
func home() string {
	if h := os.Getenv("XWING_HOME"); h != "" {
		return h
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ".xwing"
	}
	return filepath.Join(h, ".xwing")
}

func ToolDir(tool string) string { return filepath.Join(Root(), tool) }

func RevDir(tool, rev string) string { return filepath.Join(ToolDir(tool), "revs", rev) }

func BinPath(tool, rev string) string { return filepath.Join(RevDir(tool, rev), tool) }

// refsDir holds one file per pin referencing the revision. Reference counting
// lives in the store so the collector never enumerates every possible worktree.
func refsDir(tool, rev string) string { return filepath.Join(RevDir(tool, rev), "refs") }

func currentLink(tool string) string { return filepath.Join(ToolDir(tool), "current") }

// markFile records when a revision was first observed with no references. GC
// deletes only a revision already marked and still unreferenced, so a pin taken
// between two sweeps clears the mark instead of racing the delete.
func markFile(tool, rev string) string { return filepath.Join(RevDir(tool, rev), ".unreferenced") }

type Revision struct {
	Tool    string   `json:"tool"`
	Rev     string   `json:"rev"`
	Path    string   `json:"path"`
	Current bool     `json:"current"`
	Refs    []string `json:"refs,omitempty"`
	// Unreferenced is when GC first saw this revision with no refs; zero when it is
	// referenced or unmarked.
	Unreferenced time.Time `json:"unreferenced,omitempty"`
}

func Tools() ([]string, error) {
	entries, err := os.ReadDir(Root())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// Current reports the revision a tool's pointer resolves to. A tool with no
// pointer yet returns an empty revision and no error.
func Current(tool string) (string, error) {
	target, err := os.Readlink(currentLink(tool))
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	return filepath.Base(target), nil
}

// Revisions lists a tool's revisions, sorted by revision.
func Revisions(tool string) ([]Revision, error) {
	cur, err := Current(tool)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(ToolDir(tool), "revs"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Revision
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		rev := e.Name()
		refs, err := Refs(tool, rev)
		if err != nil {
			return nil, err
		}
		out = append(out, Revision{
			Tool:         tool,
			Rev:          rev,
			Path:         BinPath(tool, rev),
			Current:      rev == cur,
			Refs:         refs,
			Unreferenced: readMark(tool, rev),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rev < out[j].Rev })
	return out, nil
}

// Refs lists the worktree paths holding a pin on a revision, sorted.
func Refs(tool, rev string) ([]string, error) {
	entries, err := os.ReadDir(refsDir(tool, rev))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []string
	for _, e := range entries {
		body, err := os.ReadFile(filepath.Join(refsDir(tool, rev), e.Name()))
		if err != nil {
			return nil, err
		}
		out = append(out, strings.TrimSpace(string(body)))
	}
	sort.Strings(out)
	return out, nil
}

// Resolve returns the binary path for a tool revision, or ErrRevisionMissing. It
// never falls back to another revision.
func Resolve(tool, rev string) (string, error) {
	p := BinPath(tool, rev)
	if fi, err := os.Stat(p); err != nil || fi.IsDir() {
		return "", fmt.Errorf("%s@%s: %w (looked for %s)", tool, shortRev(rev), ErrRevisionMissing, p)
	}
	return p, nil
}

type InstallResult struct {
	Tool string `json:"tool"`
	Rev  string `json:"rev"`
	Path string `json:"path"`
	// Built is false when the revision was already in the store and the build was
	// skipped; the pointer may still have moved.
	Built    bool   `json:"built"`
	Promoted bool   `json:"promoted"`
	Previous string `json:"previous,omitempty"`
}

// Install builds a tool from a checkout into the store and, when promote is set,
// moves the tool's current pointer to it. It refuses a dirty checkout and a binary
// that does not report the commit it was asked for, which catches suppressed VCS
// stamping filing arbitrary code under a revision name. It never writes to $GOBIN.
func Install(checkout, ref, tool string, promote bool) (InstallResult, error) {
	moduleDir, err := moduleRoot(checkout)
	if err != nil {
		return InstallResult{}, err
	}
	if tool == "" {
		tool, err = toolName(moduleDir)
		if err != nil {
			return InstallResult{}, err
		}
	}
	if _, err := os.Stat(filepath.Join(moduleDir, "cmd", tool)); err != nil {
		return InstallResult{}, fmt.Errorf("no ./cmd/%s in %s: pass --tool with the command to build", tool, moduleDir)
	}
	if ref == "" {
		ref = "HEAD"
	}
	rev, err := gitOut(moduleDir, "rev-parse", ref)
	if err != nil {
		return InstallResult{}, fmt.Errorf("cannot resolve %q in %s: %w", ref, moduleDir, err)
	}
	if dirty, err := isDirty(moduleDir); err != nil {
		return InstallResult{}, err
	} else if dirty {
		return InstallResult{}, fmt.Errorf("%s has uncommitted changes: a build from a modified tree has no commit to file it under, so it cannot enter the store; commit first, or build it by hand and run it by path", moduleDir)
	}

	res := InstallResult{Tool: tool, Rev: rev, Path: BinPath(tool, rev)}
	if _, err := os.Stat(res.Path); err != nil {
		if err := build(moduleDir, tool, rev); err != nil {
			return InstallResult{}, err
		}
		res.Built = true
	}
	// safety: a newly referenced revision is no longer a collection candidate.
	_ = os.Remove(markFile(tool, rev))

	prev, err := Current(tool)
	if err != nil {
		return res, err
	}
	res.Previous = prev
	if promote && prev != rev {
		if err := promoteRev(tool, rev); err != nil {
			return res, err
		}
		res.Promoted = true
	}
	return res, nil
}

// build redirects GOBIN rather than adding an install path of its own, so the
// store reuses each tool's existing `go install ./cmd/<tool>` seam.
func build(moduleDir, tool, rev string) error {
	staging, err := os.MkdirTemp(filepath.Dir(Root()), "xwing-toolstore-")
	if err != nil {
		if mkErr := os.MkdirAll(filepath.Dir(Root()), 0o755); mkErr != nil {
			return mkErr
		}
		staging, err = os.MkdirTemp(filepath.Dir(Root()), "xwing-toolstore-")
		if err != nil {
			return err
		}
	}
	defer func() { _ = os.RemoveAll(staging) }()

	buildDir, err := revisionBuildDir(moduleDir, rev, staging)
	if err != nil {
		return err
	}
	cmd := exec.Command("go", "install", "./cmd/"+tool)
	cmd.Dir = buildDir
	// hack: the scrubbed environ keeps a hook-exported GIT_DIR from making the build stamp
	// another repository's commit, which verification below would then reject.
	cmd.Env = append(gitenv.Environ(), "GOBIN="+staging, "GOWORK=off")
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go install ./cmd/%s in %s: %w", tool, moduleDir, err)
	}

	built := filepath.Join(staging, tool)
	if err := verifyRevision(built, rev); err != nil {
		return err
	}
	dest := RevDir(tool, rev)
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	return os.Rename(built, filepath.Join(dest, tool))
}

// A real .git directory lets Go attest linked-worktree builds without trusting their output.
func revisionBuildDir(moduleDir, rev, staging string) (string, error) {
	root, err := gitOut(moduleDir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", err
	}
	head, err := gitOut(moduleDir, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	info, err := os.Stat(filepath.Join(root, ".git"))
	if err != nil {
		return "", err
	}
	if head == rev && info.IsDir() {
		return moduleDir, nil
	}
	relative, err := filepath.Rel(root, moduleDir)
	if err != nil {
		return "", err
	}
	checkout := filepath.Join(staging, "source")
	cmd := gitenv.Command("", "clone", "--quiet", "--shared", "--no-checkout", root, checkout)
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("clone build source: %w: %s", err, out)
	}
	if _, err := gitOut(checkout, "-c", "core.hooksPath=/dev/null", "checkout", "--quiet", "--detach", rev); err != nil {
		return "", err
	}
	return filepath.Join(checkout, relative), nil
}

// verifyRevision fails unless the build stamp is the requested commit from a clean
// tree. `go version -m` reads the stamp without executing the binary, so a broken
// build cannot pass its own admission check by lying about itself.
func verifyRevision(bin, want string) error {
	out, err := exec.Command("go", "version", "-m", bin).Output()
	if err != nil {
		return fmt.Errorf("cannot read the build stamp of %s: %w", bin, err)
	}
	got, modified := "", false
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "build" {
			continue
		}
		key, value, ok := strings.Cut(fields[len(fields)-1], "=")
		if !ok {
			continue
		}
		switch key {
		case "vcs.revision":
			got = value
		case "vcs.modified":
			modified = value == "true"
		}
	}
	switch {
	case got == "":
		return fmt.Errorf("the build of %s carries no vcs.revision, so nothing identifies it; refusing to file it as %s", filepath.Base(bin), shortRev(want))
	case got != want:
		return fmt.Errorf("the build of %s reports %s but was asked for %s; refusing to file one commit's code under another's name", filepath.Base(bin), shortRev(got), shortRev(want))
	case modified:
		return fmt.Errorf("the build of %s is stamped as modified, so %s does not describe it", filepath.Base(bin), shortRev(want))
	}
	return nil
}

// promoteRev creates the symlink beside its destination and renames it over, so a
// reader never observes a missing pointer; the target is relative so the whole
// store can be moved.
func promoteRev(tool, rev string) error {
	if _, err := Resolve(tool, rev); err != nil {
		return err
	}
	link := currentLink(tool)
	file, err := os.CreateTemp(filepath.Dir(link), ".promote-*")
	if err != nil {
		return err
	}
	tmp := file.Name()
	defer func() { _ = os.Remove(tmp) }()
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Remove(tmp); err != nil {
		return err
	}
	if err := os.Symlink(filepath.Join("revs", rev), tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
}

// Promote moves a tool's current pointer to an existing revision. It refuses a
// revision the store does not hold.
func Promote(tool, rev string) error { return promoteRev(tool, rev) }

// moduleRoot finds the directory holding go.mod: the checkout itself, or its
// backend/ subdirectory, which is where one repo in the family keeps its module.
func moduleRoot(checkout string) (string, error) {
	abs, err := filepath.Abs(checkout)
	if err != nil {
		return "", err
	}
	for _, sub := range []string{"", "backend"} {
		dir := filepath.Join(abs, sub)
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
	}
	return "", fmt.Errorf("no go.mod in %s or %s/backend", abs, abs)
}

// toolName derives the command from the module path's last element. A repo whose
// command is named differently passes --tool.
func toolName(moduleDir string) (string, error) {
	body, err := os.ReadFile(filepath.Join(moduleDir, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(body), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return filepath.Base(strings.TrimSpace(rest)), nil
		}
	}
	return "", fmt.Errorf("no module line in %s/go.mod", moduleDir)
}

func isDirty(dir string) (bool, error) {
	out, err := gitOut(dir, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return false, err
	}
	return out != "", nil
}

func gitOut(dir string, args ...string) (string, error) {
	cmd := gitenv.Command(dir, args...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// refID hashes the worktree path so re-pinning the same worktree overwrites its
// own reference rather than accumulating one per call.
func refID(worktree string) string {
	sum := sha256.Sum256([]byte(worktree))
	return hex.EncodeToString(sum[:])[:16]
}

func readMark(tool, rev string) time.Time {
	body, err := os.ReadFile(markFile(tool, rev))
	if err != nil {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(string(body)))
	if err != nil {
		return time.Time{}
	}
	return t
}

func shortRev(rev string) string {
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}
