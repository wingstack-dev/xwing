package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// gitenvSource is the one file allowed to name the git binary: it is where the
// scrub lives, so exempting it is what makes the rule expressible.
var gitenvSource = filepath.Join("internal", "gitenv", "gitenv.go")

// TestGitRunsOnlyThroughGitenv fails when a non-test file hands "git" to os/exec
// directly. An inherited GIT_DIR overrides `git -C`, so a process launched from a
// hook would run against the hook's repository; taking every command from
// gitenv makes the scrub structural rather than a convention applied by hand.
func TestGitRunsOnlyThroughGitenv(t *testing.T) {
	root := filepath.Join("..", "..")
	sawGitenv := false

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if path != root && (strings.HasPrefix(entry.Name(), ".") || entry.Name() == "testdata") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		lines, err := gitExecLines(path)
		if err != nil {
			return err
		}
		if rel == gitenvSource {
			sawGitenv = len(lines) > 0
			return nil
		}
		if len(lines) > 0 {
			t.Errorf("%s:%v launches git through os/exec; use gitenv.Command so an inherited GIT_DIR cannot override its -C", rel, lines)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if !sawGitenv {
		t.Fatalf("the scan never found the git command in %s, so it is not reading the tree", gitenvSource)
	}
}

// gitExecLines returns the lines where path calls exec.Command or
// exec.CommandContext with "git" as the program.
func gitExecLines(path string) ([]int, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		return nil, err
	}
	var lines []int
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg, ok := selector.X.(*ast.Ident)
		if !ok || pkg.Name != "exec" {
			return true
		}
		program := 0
		switch selector.Sel.Name {
		case "Command":
		case "CommandContext":
			program = 1
		default:
			return true
		}
		if len(call.Args) > program && isStringLiteral(call.Args[program], "git") {
			lines = append(lines, fset.Position(call.Pos()).Line)
		}
		return true
	})
	return lines, nil
}

func isStringLiteral(expr ast.Expr, want string) bool {
	literal, ok := expr.(*ast.BasicLit)
	return ok && literal.Kind == token.STRING && literal.Value == `"`+want+`"`
}
