package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotCLIListsCommandsAndDropsFlagAliases(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "main.go")
	src := `package main
func main() {
	var cmd string
	switch cmd {
	case "env":
	case "update":
	case "version", "--version", "-v":
	case "help", "-h", "--help":
	}
}
`
	if err := os.WriteFile(main, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := snapshotCLI(main)
	if err != nil {
		t.Fatal(err)
	}
	got := bodyLines(out)
	want := []string{"env", "help", "update", "version"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("cli snapshot = %v, want %v", got, want)
	}
	if strings.Contains(out, "--version") || strings.Contains(out, "-v") {
		t.Errorf("flag aliases leaked into cli snapshot:\n%s", out)
	}
}

func TestSnapshotEnvCollectsXwingVars(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/wingstack-dev/xwing\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("internal/env/env.go", `package env

import "os"

func Home() string   { return os.Getenv("XWING_HOME") }
func Source() string { return os.Getenv("XWING_SOURCE_DIR") }
func Path() string   { return os.Getenv("PATH") } // non-XWING, ignored
`)
	// safety: a _test.go read must not leak into the contract.
	write("internal/env/env_test.go", `package env

import "os"

func other() string { return os.Getenv("XWING_TEST_ONLY") }
`)

	out, err := snapshotEnv(root)
	if err != nil {
		t.Fatal(err)
	}
	got := bodyLines(out)
	want := []string{"XWING_HOME", "XWING_SOURCE_DIR"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("env snapshot = %v, want %v", got, want)
	}
}

func TestSnapshotEnvIsDeterministic(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module github.com/wingstack-dev/xwing\n\ngo 1.25\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte(`package main

import "os"

func main() { _ = os.Getenv("XWING_SOURCE_DIR"); _ = os.Getenv("XWING_HOME") }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	first, err := snapshotEnv(root)
	if err != nil {
		t.Fatal(err)
	}
	second, err := snapshotEnv(root)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatal("snapshotEnv is not deterministic across runs")
	}
	if !isSorted(bodyLines(first)) {
		t.Error("env snapshot lines are not sorted")
	}
}

func bodyLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		out = append(out, l)
	}
	return out
}

func isSorted(ss []string) bool {
	for i := 1; i < len(ss); i++ {
		if ss[i-1] > ss[i] {
			return false
		}
	}
	return true
}
