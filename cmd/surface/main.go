// surface emits a deterministic text snapshot of xwing's covered surface, one file
// per surface under the output directory. bin/check-surface.sh diffs a fresh
// snapshot against the checked-in .apisnapshot/ tree.
//
//	go run ./cmd/surface <out-dir>
//
// cli.txt holds the top-level command names main.go dispatches; env.txt holds the
// XWING_* variables read via os.Getenv, which is xwing's whole external
// configuration surface. Regenerate with bash bin/gen-surface.sh.
package main

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: surface <out-dir>")
		os.Exit(2)
	}
	outDir := os.Args[1]
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		die("mkdir %s: %v", outDir, err)
	}

	root, err := repoRoot()
	if err != nil {
		die("locate repo root: %v", err)
	}

	cli, err := snapshotCLI(filepath.Join(root, "cmd", "xwing", "main.go"))
	if err != nil {
		die("snapshot cli: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "cli.txt"), []byte(cli), 0o644); err != nil {
		die("write cli.txt: %v", err)
	}

	envSnap, err := snapshotEnv(root)
	if err != nil {
		die("snapshot env: %v", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, "env.txt"), []byte(envSnap), 0o644); err != nil {
		die("write env.txt: %v", err)
	}
}

func die(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "surface: "+format+"\n", args...)
	os.Exit(1)
}

// snapshotCLI returns the sorted top-level command names from the `switch cmd`
// dispatch. Flag-style aliases (a case value beginning with "-") are dropped.
func snapshotCLI(mainGo string) (string, error) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, mainGo, nil, parser.SkipObjectResolution)
	if err != nil {
		return "", fmt.Errorf("parse %s: %w", mainGo, err)
	}

	var names []string
	seen := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		if id, ok := sw.Tag.(*ast.Ident); !ok || id.Name != "cmd" {
			return true
		}
		for _, stmt := range sw.Body.List {
			cc, ok := stmt.(*ast.CaseClause)
			if !ok {
				continue
			}
			for _, e := range cc.List {
				lit, ok := e.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				v, err := strconv.Unquote(lit.Value)
				if err != nil || strings.HasPrefix(v, "-") || seen[v] {
					continue
				}
				seen[v] = true
				names = append(names, v)
			}
		}
		return false
	})
	if len(names) == 0 {
		return "", fmt.Errorf("no `switch cmd` case values found in %s", mainGo)
	}
	sort.Strings(names)

	var b bytes.Buffer
	b.WriteString("# top-level commands (main.go switch cmd)\n\n")
	for _, n := range names {
		b.WriteString(n)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// snapshotEnv skips tests and this generator. Renaming or dropping a variable is a
// breaking change.
func snapshotEnv(root string) (string, error) {
	names := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		collectGetenv(path, names)
		return nil
	})
	if err != nil {
		return "", err
	}

	var sorted []string
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)

	var b bytes.Buffer
	b.WriteString("# environment variables (os.Getenv XWING_*)\n\n")
	for _, n := range sorted {
		b.WriteString(n)
		b.WriteByte('\n')
	}
	return b.String(), nil
}

// collectGetenv skips a file that fails to parse rather than failing -- the
// snapshot is best-effort over the tree.
func collectGetenv(path string, names map[string]bool) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return
	}
	ast.Inspect(f, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Getenv" {
			return true
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "os" {
			return true
		}
		lit, ok := call.Args[0].(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		v, err := strconv.Unquote(lit.Value)
		if err != nil || !strings.HasPrefix(v, "XWING_") {
			return true
		}
		names[v] = true
		return true
	})
}

// repoRoot makes the tool insensitive to where `go run` is invoked from.
func repoRoot() (string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return "", err
	}
	dir := cwd
	for {
		if body, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
			if bytes.Contains(body, []byte("module github.com/wingstack-dev/xwing\n")) {
				return dir, nil
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("not inside the xwing module (started at %s)", cwd)
		}
		dir = parent
	}
}
