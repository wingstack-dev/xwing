package env

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

// dependencyScanDepth bounds how far below the repository root detection looks, so
// the walk stays cheap on a large checkout.
const dependencyScanDepth = 3

// DependencyRoot names a detected package root and the manager its lockfile
// implies, including whether a declared app installer owns setup.
type DependencyRoot struct {
	Path       string
	Manager    string
	AppInstall bool
}

// lockfileManagers inverts the adapter registry so detection recognizes every
// manager's lockfile without a second list to keep in step.
func lockfileManagers() map[string]string {
	managers := map[string]string{}
	for name, adapter := range packageManagers {
		managers[adapter.defaultLockfile] = name
	}
	return managers
}

// UnconfiguredDependencyRoots reports repository-relative directories that hold a
// recognized lockfile and that no configured dependency root covers, each paired
// with the manager its lockfile implies. A configured root and its subtree are
// skipped, as are node_modules and dot directories, and an unreadable directory
// yields nothing: the result is a hint, never a failure. A root holding more than
// one recognized lockfile reports the first by lockfile name. AppInstall marks
// roots covered by a valid commands.install working directory.
func UnconfiguredDependencyRoots(repoPath string, configured []DependencyState) []DependencyRoot {
	covered := map[string]bool{}
	for _, state := range configured {
		path := filepath.Clean(strings.TrimSpace(state.Path))
		if path == "" || path == "." {
			path = "."
		}
		covered[path] = true
	}
	installDir, _ := projectenv.InstallDirectory(repoPath)
	managers := lockfileManagers()
	var roots []DependencyRoot
	var scan func(dir, relative string, depth int)
	scan = func(dir, relative string, depth int) {
		if covered[relative] {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		var children []string
		var found []string
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() {
				if name != "node_modules" && !strings.HasPrefix(name, ".") {
					children = append(children, name)
				}
				continue
			}
			if _, ok := managers[name]; ok {
				found = append(found, name)
			}
		}
		if len(found) > 0 {
			sort.Strings(found)
			owned := false
			if installDir != "" {
				rel, err := filepath.Rel(installDir, dir)
				owned = err == nil && filepath.IsLocal(rel)
			}
			roots = append(roots, DependencyRoot{Path: relative, Manager: managers[found[0]], AppInstall: owned})
			return
		}
		if depth >= dependencyScanDepth {
			return
		}
		for _, child := range children {
			scan(filepath.Join(dir, child), filepath.Join(relative, child), depth+1)
		}
	}
	scan(repoPath, ".", 0)
	sort.Slice(roots, func(i, j int) bool { return roots[i].Path < roots[j].Path })
	return roots
}

// DependencyStanza renders the config.yaml lines that declare roots for a
// repository alias. The caller prints it for an operator to paste; Xwing never
// writes the config itself.
func DependencyStanza(repository string, roots []DependencyRoot) string {
	if len(roots) == 0 {
		return ""
	}
	var stanza strings.Builder
	fmt.Fprintf(&stanza, "repositories:\n  %s:\n    dependencies:\n", repository)
	for _, root := range roots {
		fmt.Fprintf(&stanza, "      - path: %s\n        manager: %s\n", root.Path, root.Manager)
	}
	return stanza.String()
}
