package env

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func lockfileRepo(t *testing.T, relative ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range relative {
		full := filepath.Join(root, filepath.FromSlash(dir))
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(full, "package-lock.json"), `{"lockfileVersion":3}`+"\n")
	}
	return root
}

func TestUnconfiguredDependencyRootsFindsLockfilesAndRendersTheStanza(t *testing.T) {
	repo := lockfileRepo(t, "web", "services/api")
	if err := os.MkdirAll(filepath.Join(repo, ".git", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, ".git", "package-lock.json"), "{}\n")
	if err := os.MkdirAll(filepath.Join(repo, "tools", "node_modules", "left-pad"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "tools", "node_modules", "left-pad", "package-lock.json"), "{}\n")
	if err := os.MkdirAll(filepath.Join(repo, "a", "b", "c", "d"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(repo, "a", "b", "c", "d", "package-lock.json"), "{}\n")

	roots := UnconfiguredDependencyRoots(repo, nil)
	want := []DependencyRoot{{Path: filepath.Join("services", "api"), Manager: "npm"}, {Path: "web", Manager: "npm"}}
	if !reflect.DeepEqual(roots, want) {
		t.Fatalf("roots = %v, want %v", roots, want)
	}

	stanza := DependencyStanza("app", roots)
	if !strings.Contains(stanza, "repositories:\n  app:\n    dependencies:\n") {
		t.Fatalf("stanza missing its header:\n%s", stanza)
	}
	if !strings.Contains(stanza, "      - path: web\n        manager: npm\n") {
		t.Fatalf("stanza missing the web root:\n%s", stanza)
	}
}

func TestUnconfiguredDependencyRootsSkipsConfiguredRootsAndTheirSubtrees(t *testing.T) {
	repo := lockfileRepo(t, "web", "web/packages/ui")
	configured, err := normalizeDependencySpecs([]DependencySpec{{Path: "web"}})
	if err != nil {
		t.Fatal(err)
	}

	if roots := UnconfiguredDependencyRoots(repo, configured); len(roots) != 0 {
		t.Fatalf("roots = %v, want none", roots)
	}
	if stanza := DependencyStanza("app", nil); stanza != "" {
		t.Fatalf("stanza = %q, want empty", stanza)
	}
}

func TestUnconfiguredDependencyRootsNamesTheManagerItsLockfileImplies(t *testing.T) {
	repo := t.TempDir()
	for dir, lockfile := range map[string]string{"api": "package-lock.json", "web": "pnpm-lock.yaml"} {
		full := filepath.Join(repo, dir)
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(full, lockfile), "\n")
	}
	roots := UnconfiguredDependencyRoots(repo, nil)
	want := []DependencyRoot{{Path: "api", Manager: "npm"}, {Path: "web", Manager: "pnpm"}}
	if !reflect.DeepEqual(roots, want) {
		t.Fatalf("roots = %v, want %v", roots, want)
	}
	stanza := DependencyStanza("app", roots)
	if !strings.Contains(stanza, "      - path: web\n        manager: pnpm\n") {
		t.Fatalf("stanza does not declare the pnpm root:\n%s", stanza)
	}
}

func TestUnconfiguredDependencyRootsReportsOneManagerMidMigration(t *testing.T) {
	repo := t.TempDir()
	web := filepath.Join(repo, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(web, "package-lock.json"), "{}\n")
	writeFile(t, filepath.Join(web, "pnpm-lock.yaml"), "\n")
	roots := UnconfiguredDependencyRoots(repo, nil)
	if len(roots) != 1 || roots[0].Path != "web" {
		t.Fatalf("roots = %v, want one entry for web", roots)
	}
}

func TestDependencyRootsRespectAppInstallDirectory(t *testing.T) {
	for _, tc := range []struct {
		name, manifest string
		owned          bool
	}{
		{"root install", "commands:\n  install:\n    argv: [vp, i]\n", true},
		{"nested install", "commands:\n  install:\n    argv: [npm, ci]\n    dir: web\n", true},
		{"other directory", "commands:\n  install:\n    argv: [npm, ci]\n    dir: api\n", false},
		{"no install", "commands:\n  build:\n    argv: [npm, run, build]\n", false},
		{"invalid install", "commands:\n  install:\n    argv: []\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := lockfileRepo(t, "web")
			if err := os.MkdirAll(filepath.Join(repo, "api"), 0o755); err != nil {
				t.Fatal(err)
			}
			writeFile(t, filepath.Join(repo, ".xwing-env.yaml"), "project: example\n"+tc.manifest)
			roots := UnconfiguredDependencyRoots(repo, nil)
			if len(roots) != 1 || roots[0].AppInstall != tc.owned {
				t.Fatalf("roots = %+v, owned = %v", roots, tc.owned)
			}
		})
	}
}
