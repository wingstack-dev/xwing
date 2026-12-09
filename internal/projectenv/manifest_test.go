package projectenv

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestYAMLManifestRejectsAmbiguousOrUnknownInput(t *testing.T) {
	cases := map[string]string{
		"unknown root":          "project: demo\nunknown: true\n",
		"unknown nested":        "project: demo\ntools:\n  demo:\n    install: [make, install]\n    unexpected: value\n",
		"unknown command":       "project: demo\ncommands:\n  test: {argv: [go, test], unexpected: value}\n",
		"scalar command argv":   "project: demo\ncommands:\n  test: {argv: go test}\n",
		"duplicate root":        "project: demo\nproject: other\n",
		"duplicate map":         "project: demo\ntools:\n  demo: {install: [make, install]}\n  demo: {install: [make, build]}\n",
		"duplicate nested":      "project: demo\nvariables:\n  PORT:\n    secret: false\n    secret: true\n",
		"second document":       "project: demo\n---\nproject: other\n",
		"empty second document": "project: demo\n---\n",
		"null root":             "null\n",
		"sequence root":         "- project: demo\n",
		"empty":                 "# no declaration\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, ManifestName), body)
			if _, err := Open(root, "", ""); err == nil {
				t.Fatal("invalid YAML accepted")
			}
		})
	}
}

func TestLegacyJSONPresenceRequiresMigration(t *testing.T) {
	for _, both := range []bool{false, true} {
		t.Run(map[bool]string{false: "old only", true: "both"}[both], func(t *testing.T) {
			root := t.TempDir()
			write(t, filepath.Join(root, LegacyManifestName), `{"project":"old"}`)
			if both {
				write(t, filepath.Join(root, ManifestName), "project: new\n")
			}
			_, err := Open(root, "", "")
			if err == nil || !strings.Contains(err.Error(), "convert it to "+ManifestName) {
				t.Fatalf("missing migration error: %v", err)
			}
		})
	}
	root := t.TempDir()
	if err := os.Symlink(filepath.Join(root, "absent"), filepath.Join(root, LegacyManifestName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, "", ""); err == nil {
		t.Fatal("dangling old manifest ignored")
	}
}

func TestYAMLCommentsAndDeclarationsSurviveInit(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	body := `# Local setup notes belong beside the declaration.
project: demo
profiles: [local] # Keep this profile first.
variables:
  PORT:
    secret: false
    default: "3000"
services:
  web:
    port_env: PORT
    audience: browser
tools:
  demo:
    install: [make, install] # The repository owns the recipe.
commands:
  check:
    argv: [go, test, ./...] # Keep arguments literal.
`
	write(t, filepath.Join(root, ManifestName), body)
	project, err := Open(root, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if project.Manifest.Services["web"].PortEnv != "PORT" || project.Manifest.Tools["demo"].Runtime != "build-only" {
		t.Fatalf("YAML fields lost: %+v", project.Manifest)
	}
	if len(project.Manifest.Commands["check"].Argv) != 3 {
		t.Fatalf("YAML command lost: %+v", project.Manifest.Commands)
	}
	for _, force := range []bool{false, true} {
		if _, err = project.Init(false, force); err != nil {
			t.Fatal(err)
		}
	}
	actual, err := os.ReadFile(filepath.Join(root, ManifestName))
	if err != nil || string(actual) != body {
		t.Fatalf("init rewrote comments or declarations: %v\n%s", err, actual)
	}
}

func TestInitGeneratesReadableYAML(t *testing.T) {
	project := fixture(t)
	project.Manifest.Tools = map[string]Tool{"demo": {Install: []string{"make", "install"}, Runtime: "build-only"}}
	if _, err := project.Init(false, false); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(filepath.Join(project.Path, ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(strings.TrimSpace(string(body)), "{") || !strings.Contains(string(body), "project: demo") {
		t.Fatalf("not readable YAML: %s", body)
	}
	loaded, err := Open(project.Path, "", "")
	if err != nil || len(loaded.Manifest.Tools["demo"].Install) != 2 {
		t.Fatalf("generated YAML does not load: %+v %v", loaded, err)
	}
	if _, err = os.Stat(filepath.Join(project.Path, LegacyManifestName)); !os.IsNotExist(err) {
		t.Fatal("init wrote an old JSON manifest")
	}
}

func TestManifestPresenceRejectsNonregularAndOversizedFiles(t *testing.T) {
	root := t.TempDir()
	if present, err := ManifestPresent(root); err != nil || present {
		t.Fatalf("absent manifest: %t %v", present, err)
	}
	if err := os.Mkdir(filepath.Join(root, ManifestName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ManifestPresent(root); err == nil {
		t.Fatal("directory accepted")
	}
	if err := os.Remove(filepath.Join(root, ManifestName)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, "source.yaml"), "project: demo\n")
	if err := os.Symlink(filepath.Join(root, "source.yaml"), filepath.Join(root, ManifestName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(root, "", ""); err == nil {
		t.Fatal("symlink accepted")
	}
	if err := os.Remove(filepath.Join(root, ManifestName)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(root, ManifestName), "#"+strings.Repeat("x", maxManifestBytes)+"\n")
	if _, err := Open(root, "", ""); err == nil || !strings.Contains(err.Error(), "1 MiB") {
		t.Fatalf("oversized file accepted: %v", err)
	}
}

func TestInitRefusesLegacyFileAddedAfterOpen(t *testing.T) {
	project := fixture(t)
	write(t, filepath.Join(project.Path, LegacyManifestName), `{"project":"old"}`)
	if _, err := project.Init(false, false); err == nil {
		t.Fatal("init ignored the old manifest")
	}
	if _, err := os.Stat(filepath.Join(project.Path, ManifestName)); !os.IsNotExist(err) {
		t.Fatal("init wrote YAML beside old JSON")
	}
}
