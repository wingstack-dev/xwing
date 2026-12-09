package projectenv

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCommandManifestValidation(t *testing.T) {
	for name, command := range map[string]Command{
		"test":        {Argv: []string{"go", "test", "./..."}},
		"check-types": {Argv: []string{"npm", "run", "typecheck"}, Dir: "./web", Description: "Check types"},
		"version":     {Argv: []string{"node", "--version"}, Dir: "."},
	} {
		if err := Validate(Manifest{Project: "demo", Commands: map[string]Command{name: command}}); err != nil {
			t.Errorf("valid command %s: %v", name, err)
		}
	}
	for _, name := range []string{"", "Bad", "-test", "test-", "two--words", "two_words", "../test", "two words"} {
		if err := Validate(Manifest{Project: "demo", Commands: map[string]Command{name: {Argv: []string{"go"}}}}); err == nil {
			t.Errorf("invalid command name accepted: %q", name)
		}
	}
	for _, argv := range [][]string{nil, {}, {""}, {" \t"}, {"go\x00"}, {"go", "bad\x00arg"}} {
		if err := Validate(Manifest{Project: "demo", Commands: map[string]Command{"test": {Argv: argv}}}); err == nil {
			t.Errorf("invalid argv accepted: %q", argv)
		}
	}
	for _, dir := range []string{"/tmp", "../outside", "web/../../outside", `C:\work`, `C:work`, `web\nested`, "bad\x00dir"} {
		if err := Validate(Manifest{Project: "demo", Commands: map[string]Command{"test": {Argv: []string{"go"}, Dir: dir}}}); err == nil {
			t.Errorf("invalid dir accepted: %q", dir)
		}
	}
	if err := Validate(Manifest{Project: "demo", Commands: map[string]Command{"build": {Argv: []string{"echo", "ready"}, Outputs: []string{"done"}}}}); err == nil {
		t.Error("outputs accepted on a non-install command")
	}
	for _, output := range []string{"done", ".setup/done", "web/state/ready"} {
		data := "project: demo\ncommands:\n  install:\n    argv: [echo, ready]\n    outputs: [" + output + "]\n"
		if _, err := OpenSnapshot(t.TempDir(), "", []byte(data)); err != nil {
			t.Errorf("valid install output %q: %v", output, err)
		}
	}
	for _, output := range []string{".", "..", "../done", "state/../done", "/done", "state/", "state/*", "state/?", "state/[a]", "state/{a,b}", "state/(a)", `C:\done`, `state\done`} {
		data := "project: demo\ncommands:\n  install:\n    argv: [echo, ready]\n    outputs: ['" + output + "']\n"
		if _, err := OpenSnapshot(t.TempDir(), "", []byte(data)); err == nil {
			t.Errorf("invalid install output accepted: %q", output)
		}
	}
}

func TestGeneratedManifestValidation(t *testing.T) {
	for _, output := range []string{"apps/mobile/.generated", "apps/desktop/dist-electron"} {
		data := "project: demo\ngenerated: ['" + output + "']\n"
		if _, err := OpenSnapshot(t.TempDir(), "", []byte(data)); err != nil {
			t.Errorf("valid generated directory %q: %v", output, err)
		}
	}
	for _, output := range []string{".", "..", "../done", "state/../done", "/done", "state/", "state/*", "state/?", "state/[a]", "state/{a,b}", "state/(a)", `C:\done`, `state\done`} {
		data := "project: demo\ngenerated: ['" + output + "']\n"
		if _, err := OpenSnapshot(t.TempDir(), "", []byte(data)); err == nil {
			t.Errorf("invalid generated directory accepted: %q", output)
		}
	}
}

func TestCommandResolvesDirectoryAndPreservesLiteralArguments(t *testing.T) {
	root := t.TempDir()
	web := filepath.Join(root, "web")
	if err := os.Mkdir(web, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, ManifestName), "project: demo\ncommands:\n  test:\n    argv: [npm, run, test]\n    dir: ./web\n  custom-name:\n    argv: [./script, '']\n")
	p, err := Open(root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	extra := []string{"--", "two words", "$HOME", "x; echo y", ""}
	dir, argv, err := p.Command("test", extra)
	want := append([]string{"npm", "run", "test"}, extra...)
	if err != nil || dir != web || !reflect.DeepEqual(argv, want) {
		t.Fatalf("resolved command = %q %q, %v", dir, argv, err)
	}
	argv[0] = "changed"
	argv[len(argv)-1] = "changed"
	if p.Manifest.Commands["test"].Argv[0] != "npm" || extra[len(extra)-1] != "" {
		t.Fatal("resolved argv aliases manifest or extra arguments")
	}
	if dir, argv, err = p.Command("custom-name", nil); err != nil || dir != root || !reflect.DeepEqual(argv, []string{"./script", ""}) {
		t.Fatalf("default directory = %q %q, %v", dir, argv, err)
	}
	if _, _, err = p.Command("missing", nil); err == nil || !strings.Contains(err.Error(), "no command") {
		t.Fatalf("missing command: %v", err)
	}
	if _, _, err = p.Command("test", []string{"bad\x00arg"}); err == nil {
		t.Fatal("NUL in extra args accepted")
	}
}

func TestCommandDirectoryMustResolveInsideProject(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "inside")
	if err := os.Mkdir(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "file"), "not a directory")
	for name, target := range map[string]string{"linked": inside, "escaped": t.TempDir(), "broken": filepath.Join(root, "missing")} {
		if err := os.Symlink(target, filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"linked", "escaped", "broken", "missing", "file"} {
		p := Project{Path: root, Manifest: Manifest{Project: "demo", Commands: map[string]Command{"test": {Argv: []string{"go"}, Dir: dir}}}}
		got, _, err := p.Command("test", nil)
		if dir == "linked" {
			if err != nil || got != inside {
				t.Errorf("internal symlink = %q, %v", got, err)
			}
		} else if err == nil {
			t.Errorf("invalid directory accepted: %q", dir)
		}
	}
	alias := filepath.Join(t.TempDir(), "project")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	p := Project{Path: alias, Manifest: Manifest{Project: "demo", Commands: map[string]Command{"test": {Argv: []string{"go"}, Dir: "linked"}}}}
	if got, _, err := p.Command("test", nil); err != nil || got != inside {
		t.Fatalf("symlinked project root = %q, %v", got, err)
	}
}

func TestCommandDeclarationsSurviveInit(t *testing.T) {
	p := fixture(t)
	p.Manifest.Commands = map[string]Command{"check": {Argv: []string{"go", "test", "./..."}, Dir: ".", Description: "Check packages"}}
	if _, err := p.Init(false, false); err != nil {
		t.Fatal(err)
	}
	loaded, err := Open(p.Path, "", "")
	if err != nil || !reflect.DeepEqual(loaded.Manifest.Commands, p.Manifest.Commands) {
		t.Fatalf("commands lost during init: %+v, %v", loaded.Manifest.Commands, err)
	}
	before, err := os.ReadFile(filepath.Join(p.Path, ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = loaded.Init(false, true); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(p.Path, ManifestName))
	if err != nil || string(before) != string(after) {
		t.Fatalf("init rewrote existing commands: %v", err)
	}
}

func TestDiscoverNearestManifestWithinGitBoundary(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, ManifestName), "project: outer\n")
	for _, kind := range []string{"directory", "file"} {
		repo := filepath.Join(root, kind)
		child := filepath.Join(repo, "nested", "src")
		if err := os.MkdirAll(child, 0o755); err != nil {
			t.Fatal(err)
		}
		if kind == "directory" {
			if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
				t.Fatal(err)
			}
		} else {
			write(t, filepath.Join(repo, ".git"), "gitdir: /unused\n")
		}
		if _, err := Discover(child); err == nil {
			t.Errorf("discovery crossed .git %s boundary", kind)
		}
		write(t, filepath.Join(repo, ManifestName), "project: root\n")
		if got, err := Discover(child); err != nil || got != repo {
			t.Errorf("root manifest = %q, %v", got, err)
		}
		nearest := filepath.Dir(child)
		write(t, filepath.Join(nearest, ManifestName), "project: nested\n")
		if got, err := Discover(child); err != nil || got != nearest {
			t.Errorf("nearest manifest = %q, %v", got, err)
		}
		alias := filepath.Join(t.TempDir(), "checkout")
		if err := os.Symlink(repo, alias); err != nil {
			t.Fatal(err)
		}
		if got, err := Discover(filepath.Join(alias, "nested", "src")); err != nil || got != nearest {
			t.Errorf("symlinked checkout discovery = %q, %v", got, err)
		}
	}
	if _, err := Discover(filepath.Join(root, "absent")); err == nil {
		t.Fatal("missing starting directory accepted")
	}
	t.Chdir(root)
	if got, err := Discover(""); err != nil || got != root {
		t.Fatalf("cwd discovery = %q, %v", got, err)
	}
}

func TestDiscoverReportsLegacyManifest(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, LegacyManifestName), "{}")
	if _, err := Discover(root); err == nil || !strings.Contains(err.Error(), "convert it") {
		t.Fatalf("legacy manifest must report migration: %v", err)
	}
}
