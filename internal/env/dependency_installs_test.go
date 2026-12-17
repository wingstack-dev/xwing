package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// appInstallRepo attaches a pnpm workspace whose .xwing-env.yaml install command
// owns its dependencies, with node_modules and the install's marker in place.
func appInstallRepo(t *testing.T, manifest string, trackLockfile bool) (Session, RepositoryState) {
	t.Helper()
	repo := setupRepo(t)
	files := map[string]string{
		".gitignore":            "node_modules/\n.setup/\n",
		".xwing-env.yaml":       manifest,
		"setup.sh":              "pnpm install\n",
		"package.json":          "{}\n",
		"pnpm-workspace.yaml":   "packages: [apps/*]\n",
		"apps/web/package.json": "{}\n",
		"pnpm-lock.yaml":        "lockfileVersion: '9.0'\n",
	}
	for path, content := range files {
		writeTree(t, filepath.Join(repo, path), content)
	}
	mustGit(t, repo, "add", ".gitignore", ".xwing-env.yaml", "setup.sh", "package.json", "pnpm-workspace.yaml", "apps/web/package.json")
	if trackLockfile {
		mustGit(t, repo, "add", "pnpm-lock.yaml")
	}
	mustGit(t, repo, "commit", "-m", "declare app install")
	session, _, err := CreateSession("app-install", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepository(session.ID, repo, "app-install-work", "main")
	if err != nil {
		t.Fatal(err)
	}
	worktree := session.Repositories[0]
	if !trackLockfile {
		writeTree(t, filepath.Join(worktree.Path, "pnpm-lock.yaml"), "lockfileVersion: '9.0'\n")
	}
	writeTree(t, filepath.Join(worktree.Path, "node_modules", ".modules.yaml"), "layoutVersion: 5\n")
	writeTree(t, filepath.Join(worktree.Path, "node_modules", ".pnpm", "pkg", "index.js"), strings.Repeat("p", 4096))
	writeTree(t, filepath.Join(worktree.Path, "apps", "web", "node_modules", "pkg", "index.js"), "linked\n")
	writeTree(t, filepath.Join(worktree.Path, ".setup", "done"), "")
	return session, worktree
}

const appInstallManifest = "project: demo\ncommands:\n  install:\n    argv: [sh, setup.sh]\n    outputs: [.setup/done]\n"

func TestReclaimDependenciesFindsInstallsTheAppInstallCommandRebuilds(t *testing.T) {
	cases := []struct {
		name, manifest string
		trackLockfile  bool
		skipped        string
	}{
		{"install command with tracked lockfile", appInstallManifest, true, ""},
		{"untracked lockfile", appInstallManifest, false, "lockfile is untracked"},
		{"no install command", "project: demo\n", true, "no config.yaml dependency or .xwing-env.yaml install command"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			_, worktree := appInstallRepo(t, tc.manifest, tc.trackLockfile)
			modules := filepath.Join(worktree.Path, "node_modules")
			without, err := ReclaimableItems(ReclaimOptions{Now: time.Now()})
			if err != nil || len(without.Skipped) != 0 {
				t.Fatalf("pass without --dependencies = %+v, %v", without, err)
			}
			report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Dependencies: true})
			if err != nil {
				t.Fatal(err)
			}
			var found []string
			for _, item := range report.Items {
				if item.Kind == ReclaimDependencies {
					found = append(found, item.Path)
				}
			}
			if tc.skipped == "" {
				if len(found) != 1 || found[0] != modules || len(report.Skipped) != 0 {
					t.Fatalf("dependencies = %v, skipped %+v; want only %s", found, report.Skipped, modules)
				}
				return
			}
			if len(found) != 0 || len(report.Skipped) != 1 || report.Skipped[0].Path != modules ||
				!strings.Contains(report.Skipped[0].Reason, tc.skipped) || report.Skipped[0].Repo != worktree.Name {
				t.Fatalf("dependencies = %v, skipped %+v; want %s skipped because %q", found, report.Skipped, modules, tc.skipped)
			}
		})
	}
}

func TestArchiveDropsRebuildableInstallsAndKeepsSourceAndWork(t *testing.T) {
	for _, tracked := range []bool{true, false} {
		t.Run(map[bool]string{true: "rebuildable", false: "untracked lockfile"}[tracked], func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			session, worktree := appInstallRepo(t, appInstallManifest, tracked)
			writeTree(t, filepath.Join(worktree.Path, "notes.md"), "untracked work\n")
			archived, err := ArchiveSession(session.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !archived.Repositories[0].ArchiveSnapshot {
				t.Fatal("archive should use treeless snapshot")
			}
			restored, err := RestoreSession(session.ID)
			if err != nil {
				t.Fatal(err)
			}
			root := restored.Repositories[0].Path
			for _, kept := range []string{"package.json", "apps/web/package.json", "notes.md", "pnpm-lock.yaml"} {
				if _, err := os.Stat(filepath.Join(root, kept)); err != nil {
					t.Errorf("archive lost %s: %v", kept, err)
				}
			}
			for _, path := range []string{"node_modules", ".setup/done"} {
				_, err := os.Stat(filepath.Join(root, path))
				if !os.IsNotExist(err) {
					t.Errorf("archive kept rebuildable %s: %v", path, err)
				}
			}
		})
	}
}

func TestFullTreeArchiveDropsIgnoredInstallAndMarker(t *testing.T) {
	for _, tc := range []struct {
		name, ignore string
		markerKept   bool
	}{
		{name: "ignored marker", ignore: "node_modules/\n.setup/\n"},
		{name: "unignored marker", ignore: "node_modules/\n", markerKept: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			session, worktree := appInstallRepo(t, appInstallManifest, true)
			writeFile(t, filepath.Join(worktree.Path, ".gitignore"), tc.ignore)
			gitDir := strings.TrimSpace(mustGit(t, worktree.Path, "rev-parse", "--absolute-git-dir"))
			writeFile(t, filepath.Join(gitDir, "MERGE_HEAD"), mustGit(t, worktree.Path, "rev-parse", "HEAD"))

			archived, err := ArchiveSession(session.ID)
			if err != nil {
				t.Fatal(err)
			}
			repo := archived.Repositories[0]
			if repo.ArchiveSnapshot {
				t.Fatal("expected full-tree archive during merge")
			}
			if _, err := os.Lstat(filepath.Join(repo.Path, "node_modules")); !os.IsNotExist(err) {
				t.Errorf("archive retained install: %v", err)
			}
			_, err = os.Lstat(filepath.Join(repo.Path, ".setup/done"))
			if tc.markerKept && err != nil || !tc.markerKept && !os.IsNotExist(err) {
				t.Errorf("install marker kept = %v, want %v (stat: %v)", err == nil, tc.markerKept, err)
			}
		})
	}
}

func TestArchiveAndReclaimProtectTrackedInstallFiles(t *testing.T) {
	cases := map[string]func(t *testing.T, worktree string) string{
		"tracked file edited inside": func(t *testing.T, worktree string) string {
			vendored := filepath.Join(worktree, "node_modules", "vendored.js")
			writeTree(t, vendored, "original\n")
			mustGit(t, worktree, "add", "-f", "node_modules/vendored.js")
			mustGit(t, worktree, "commit", "-m", "vendor")
			writeTree(t, vendored, "unsaved edit\n")
			return vendored
		},
		"directory not ignored": func(t *testing.T, worktree string) string {
			writeTree(t, filepath.Join(worktree, ".gitignore"), ".setup/\n")
			authored := filepath.Join(worktree, "node_modules", "notes.md")
			writeTree(t, authored, "untracked work\n")
			return authored
		},
		"tracked file under another letter case": func(t *testing.T, worktree string) string {
			vendored := filepath.Join(worktree, "Node_Modules", "vendored.js")
			if err := os.Rename(filepath.Join(worktree, "node_modules"), filepath.Join(worktree, "Node_Modules")); err != nil {
				t.Fatal(err)
			}
			writeTree(t, vendored, "original\n")
			mustGit(t, worktree, "add", "-f", "Node_Modules/vendored.js")
			mustGit(t, worktree, "commit", "-m", "vendor")
			if err := os.Rename(filepath.Join(worktree, "Node_Modules"), filepath.Join(worktree, "node_modules")); err != nil {
				t.Fatal(err)
			}
			writeTree(t, filepath.Join(worktree, "node_modules", "vendored.js"), "unsaved edit\n")
			return filepath.Join(worktree, "node_modules", "vendored.js")
		},
		"nested repository": func(t *testing.T, worktree string) string {
			nested := filepath.Join(worktree, "node_modules", "local-pkg")
			writeTree(t, filepath.Join(nested, "index.js"), "work\n")
			mustGit(t, worktree, "-C", nested, "init", "-q")
			return filepath.Join(nested, "index.js")
		},
	}
	for name, author := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			session, worktree := appInstallRepo(t, appInstallManifest, true)
			authored := author(t, worktree.Path)
			report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Dependencies: true})
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range report.Items {
				if item.Kind == ReclaimDependencies {
					if err := Reclaim(item); err == nil {
						t.Fatalf("reclaim removed %s", item.Path)
					}
				}
			}
			if _, err := os.Stat(authored); err != nil {
				t.Fatalf("reclaim lost %s: %v", authored, err)
			}
			if _, err := ArchiveSession(session.ID); err != nil {
				t.Fatal(err)
			}
			restored, err := RestoreSession(session.ID)
			if err != nil {
				t.Fatal(err)
			}
			rel, _ := filepath.Rel(worktree.Path, authored)
			got, err := os.ReadFile(filepath.Join(restored.Repositories[0].Path, rel))
			if strings.HasPrefix(name, "tracked file") {
				if err != nil || string(got) != "unsaved edit\n" {
					t.Fatalf("restored tracked file %s = %q, %v", rel, got, err)
				}
			} else if name == "directory not ignored" {
				if err != nil || string(got) != "untracked work\n" {
					t.Fatalf("restored untracked file %s = %q, %v", rel, got, err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("archive kept disposable install file %s: %v", rel, err)
			}
		})
	}
}

func TestReclaimSkipsADependencyReachedThroughASymlink(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	repo := setupRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	mustGit(t, repo, "add", ".gitignore")
	mustGit(t, repo, "commit", "-m", "ignore installs")
	session, _, err := CreateSession("symlinked-dependency", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepositoryWithDependencies(session.ID, repo, "symlinked-work", "main",
		[]DependencySpec{{Path: "linked", Manager: "npm", Runtime: "node"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	sibling := filepath.Join(SessionPath(session.ID), "sibling")
	writeTree(t, filepath.Join(sibling, "package-lock.json"), "{}\n")
	authored := filepath.Join(sibling, "node_modules", "authored.txt")
	writeTree(t, authored, "sibling work\n")
	if err := os.Symlink(sibling, filepath.Join(session.Repositories[0].Path, "linked")); err != nil {
		t.Fatal(err)
	}
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Dependencies: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range report.Items {
		if item.Kind == ReclaimDependencies {
			t.Fatalf("symlinked dependency reported as reclaimable: %+v", item)
		}
	}
	if len(report.Skipped) != 1 || !strings.Contains(report.Skipped[0].Reason, "symlink") {
		t.Fatalf("skipped = %+v, want the symlinked dependency named", report.Skipped)
	}
	if err := Reclaim(Reclaimable{SessionID: session.ID, Kind: ReclaimDependencies, Path: filepath.Join(session.Repositories[0].Path, "linked", "node_modules"), repo: session.Repositories[0]}); err == nil {
		t.Fatal("reclaim removed a dependency reached through a symlink")
	}
	if _, err := os.Stat(authored); err != nil {
		t.Fatalf("sibling work lost: %v", err)
	}
}

func TestReclaimSkipsADependencyInsideANestedRepository(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	repo := setupRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "inner/\n")
	mustGit(t, repo, "add", ".gitignore")
	mustGit(t, repo, "commit", "-m", "ignore inner")
	session, _, err := CreateSession("nested-dependency", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, _, err = AddRepositoryWithDependencies(session.ID, repo, "nested-work", "main",
		[]DependencySpec{{Path: "inner", Manager: "npm", Runtime: "node"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(session.Repositories[0].Path, "inner")
	writeTree(t, filepath.Join(inner, "package-lock.json"), "{}\n")
	staged := filepath.Join(inner, "node_modules", "staged.js")
	writeTree(t, staged, "staged work\n")
	mustGit(t, inner, "init", "-q")
	mustGit(t, inner, "add", "-f", "node_modules/staged.js")
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Dependencies: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range report.Items {
		if item.Kind == ReclaimDependencies {
			t.Fatalf("dependency inside a nested repository reported as reclaimable: %+v", item)
		}
	}
	if len(report.Skipped) != 1 || !strings.Contains(report.Skipped[0].Reason, "another repository") {
		t.Fatalf("skipped = %+v, want the nested repository named", report.Skipped)
	}
	if err := Reclaim(Reclaimable{SessionID: session.ID, Kind: ReclaimDependencies, Path: filepath.Join(inner, "node_modules"), repo: session.Repositories[0]}); err == nil {
		t.Fatal("reclaim removed a dependency inside a nested repository")
	}
	if _, err := os.Stat(staged); err != nil {
		t.Fatalf("staged work lost: %v", err)
	}
}

func TestReclaimRefusesAWorktreeRootReplacedAfterTheScan(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	_, worktree := appInstallRepo(t, appInstallManifest, true)
	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Dependencies: true})
	if err != nil {
		t.Fatal(err)
	}
	var item *Reclaimable
	for i := range report.Items {
		if report.Items[i].Kind == ReclaimDependencies {
			item = &report.Items[i]
		}
	}
	if item == nil {
		t.Fatalf("no dependency item; report = %+v", report)
	}
	moved := worktree.Path + "-real"
	if err := os.Rename(worktree.Path, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(moved, worktree.Path); err != nil {
		t.Fatal(err)
	}
	if err := Reclaim(*item); err == nil {
		t.Fatal("reclaim followed a worktree root replaced by a symlink")
	}
	if _, err := os.Stat(filepath.Join(moved, "node_modules", ".modules.yaml")); err != nil {
		t.Fatalf("install behind the symlink removed: %v", err)
	}
}
