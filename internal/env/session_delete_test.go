package env

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func deleteFixture(t *testing.T) (Session, string) {
	t.Helper()
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	s, _, err := CreateSession("delete-fixture", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	s, _, err = AddRepository(s.ID, source, "delete-work", "")
	if err != nil {
		t.Fatal(err)
	}
	return s, source
}

func TestDeletePreservesSourceAndBranchesActiveAndArchived(t *testing.T) {
	for _, archive := range []bool{false, true} {
		t.Run(map[bool]string{false: "active", true: "archive"}[archive], func(t *testing.T) {
			s, source := deleteFixture(t)
			if archive {
				var err error
				s, err = ArchiveSession(s.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
			report, err := DeleteSession("id:"+s.ID, s.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			if !report.Deleted || len(report.RemovedWorktrees) != 1 {
				t.Fatalf("report %+v", report)
			}
			if _, err := os.Stat(report.Root); !os.IsNotExist(err) {
				t.Fatalf("root remains: %v", err)
			}
			mustGit(t, source, "show-ref", "--verify", "refs/heads/delete-work")
			if strings.Contains(mustGit(t, source, "worktree", "list", "--porcelain"), report.Root) {
				t.Fatal("worktree registration remains")
			}
			if _, err := InspectDeleteSession("id:" + s.ID); err == nil {
				t.Fatal("deleted record discoverable")
			}
		})
	}
}

func TestDeleteArchiveWithAnUndeclaredIgnoredInstall(t *testing.T) {
	for _, mode := range []string{"explicit", "expiry", "repository in dist"} {
		t.Run(mode, func(t *testing.T) {
			nestedRepo := mode == "repository in dist"
			s := ignoredDataFixture(t, "archived-install", "node_modules/\ndist/\n", nil, nil)
			s = archiveFullTreeForTest(t, s.ID)
			root := s.Repositories[0].Path
			if nestedRepo {
				nestedRepository(t, filepath.Join(root, "dist/tool"))
			} else {
				writeTree(t, filepath.Join(root, "apps/suite/packages/web/node_modules/pkg/index.js"), "ignored\n")
			}

			now := time.Now().Add(AutoDeleteAfter + time.Hour)
			lifecycle := AssessLifecycle(s, now)
			if nestedRepo {
				if lifecycle.Eligible() || !strings.Contains(strings.Join(lifecycle.Blockers, "\n"), "repository inside ignored data") {
					t.Errorf("automatic deletion must report the repository in dist: %+v", lifecycle)
				}
			} else if !lifecycle.Eligible() {
				t.Errorf("ignored install blocks automatic deletion: %+v", lifecycle)
			}
			if mode == "expiry" {
				if err := autoDelete(t, s, now); err != nil {
					t.Fatalf("automatic deletion refused ignored install: %v", err)
				}
				if _, err := os.Stat(s.Path); !os.IsNotExist(err) {
					t.Fatalf("automatic deletion left the archive root: %v", err)
				}
				return
			}
			report, err := DeleteSession("id:"+s.ID, s.ID, false)
			if nestedRepo {
				if err == nil || report.Deleted || !strings.Contains(err.Error(), "repository inside ignored data") {
					t.Fatalf("deletion must report the repository in dist: %+v, %v", report, err)
				}
			} else if err != nil || !report.Deleted {
				t.Fatalf("ignored install blocks deletion: %+v, %v", report, err)
			}
		})
	}
}

func TestDeleteGuardsWorkBeforeRemovingAnything(t *testing.T) {
	for _, kind := range []string{"untracked", "ignored", "hidden"} {
		t.Run(kind, func(t *testing.T) {
			s, _ := deleteFixture(t)
			path := s.Repositories[0].Path
			switch kind {
			case "untracked":
				if err := os.WriteFile(filepath.Join(path, "notes"), []byte("private"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "ignored":
				mustGit(t, path, "config", "core.excludesFile", filepath.Join(t.TempDir(), "ignore"))
				if err := os.WriteFile(filepath.Join(path, ".gitignore"), []byte("secret\n"), 0o600); err != nil {
					t.Fatal(err)
				}
				mustGit(t, path, "add", ".gitignore")
				mustGit(t, path, "commit", "-m", "ignore")
				if err := os.WriteFile(filepath.Join(path, "secret"), []byte("private"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "hidden":
				if err := os.WriteFile(filepath.Join(path, "hidden"), []byte("committed"), 0o600); err != nil {
					t.Fatal(err)
				}
				mustGit(t, path, "add", "hidden")
				mustGit(t, path, "commit", "-m", "hidden")
				mustGit(t, path, "update-index", "--assume-unchanged", "hidden")
				if err := os.WriteFile(filepath.Join(path, "hidden"), []byte("private"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil {
				t.Fatal("unsafe deletion accepted")
			}
			if _, err := os.Stat(path); err != nil {
				t.Fatal("work removed before preflight")
			}
			if _, err := DeleteSession("id:"+s.ID, "wrong", true); err == nil {
				t.Fatal("wrong confirmation accepted")
			}
			if _, err := DeleteSession("id:"+s.ID, s.ID, true); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDeleteGuardsExtraRootData(t *testing.T) {
	for _, tc := range []struct {
		name       string
		disposable bool
	}{
		{"standards.json", false},
		{"tmp/data", false},
		{"scratch/data", false},
		{".qa-go-cache/data", false},
		{".tmp/data", true},
		{".lint-cache/data", true},
		{".claude-scratch/data", true},
		{".golangci-cache/data", true},
		{".lintcache/data", true},
		{".next/data", false},
		{".build-state/data", false},
		{".terraform/data", false},
		{"build/data", false},
		{"coverage/data", false},
		{"dist/data", false},
		{"out/data", false},
		{"target/data", false},
		{"foo.tsbuildinfo", false},
		{".terraform.lock.hcl", false},
		{".tmp", false},
		{".state/c2.done", true},
		{".state/check-home/data", false},
		{".state/.tmp/data", true},
		{".state/next-out/data", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := deleteFixture(t)
			writeTree(t, filepath.Join(SessionPath(s.ID), tc.name), "root data\n")
			s, err := ArchiveSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			root := SessionStoragePath(s)
			if l := AssessLifecycle(s, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() != tc.disposable {
				t.Fatalf("root data deletion eligibility = %+v", l)
			}
			report, err := DeleteSession("id:"+s.ID, s.ID, false)
			if tc.disposable {
				if err != nil || !report.Deleted {
					t.Fatalf("disposable root deletion = %+v %v", report, err)
				}
				if _, err := os.Stat(root); !os.IsNotExist(err) {
					t.Fatalf("root including disposable data remains: %v", err)
				}
				return
			}
			if err == nil || report.Deleted || !strings.Contains(err.Error(), "preserve unrecognized environment data before deletion") {
				t.Fatalf("unknown root deletion = %+v %v", report, err)
			}
			if _, err := DeleteSession("id:"+s.ID, s.ID, true); err == nil {
				t.Fatal("discard work bypassed unknown root guard")
			}
			if data, err := os.ReadFile(filepath.Join(root, tc.name)); err != nil || string(data) != "root data\n" {
				t.Fatalf("unknown root data lost: %q %v", data, err)
			}
		})
	}
}

func TestDeleteAcceptsEmptyRootDirectories(t *testing.T) {
	for _, archive := range []bool{false, true} {
		t.Run(map[bool]string{false: "active", true: "archive"}[archive], func(t *testing.T) {
			s, _ := deleteFixture(t)
			for _, name := range []string{"empty", "state", ".state/empty"} {
				if err := os.MkdirAll(filepath.Join(SessionPath(s.ID), name), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			if archive {
				var err error
				s, err = ArchiveSession(s.ID)
				if err != nil {
					t.Fatal(err)
				}
			}
			report, err := DeleteSession("id:"+s.ID, s.ID, false)
			if err != nil || !report.Deleted {
				t.Fatalf("empty root directory deletion = %+v %v", report, err)
			}
			if _, err := os.Stat(report.Root); !os.IsNotExist(err) {
				t.Fatalf("root remains: %v", err)
			}
		})
	}
}

func TestDeleteRejectsTamperedPathsEvenWithDiscard(t *testing.T) {
	for _, kind := range []string{"outside", "symlink", "source", "state", "state-worktree", "state-extra-symlink", "root"} {
		t.Run(kind, func(t *testing.T) {
			s, source := deleteFixture(t)
			root := SessionPath(s.ID)
			switch kind {
			case "outside":
				s.Repositories[0].Path = source
			case "source":
				s.Repositories[0].Source = t.TempDir()
			case "state":
				s.Repositories[0].State = t.TempDir()
			case "state-worktree":
				s.Repositories[0].State = s.Repositories[0].Path
			case "state-extra-symlink":
				if err := os.Symlink(source, filepath.Join(root, ".state", "c2.done")); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				old := s.Repositories[0].Path
				link := filepath.Join(root, "linked")
				if err := os.Symlink(old, link); err != nil {
					t.Fatal(err)
				}
				s.Repositories[0].Path = link
			case "root":
				outside := filepath.Join(t.TempDir(), "moved")
				if err := os.Rename(root, outside); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, root); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeSessionManifest(s, root); err != nil {
				t.Fatal(err)
			}
			report, err := DeleteSession("id:"+s.ID, s.ID, true)
			if err == nil {
				t.Fatalf("unsafe deletion accepted: %+v", report)
			}
			mustGit(t, source, "status", "--porcelain")
		})
	}
}

func TestDeletePreviewIsReadOnlyAndMissingWorktreeRetryable(t *testing.T) {
	s, source := deleteFixture(t)
	root := SessionPath(s.ID)
	before, err := os.ReadFile(filepath.Join(root, ".xwing"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewDelete("id:"+s.ID, false); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(root, ".xwing"))
	if err != nil || string(before) != string(after) {
		t.Fatal("preview modified manifest")
	}
	mustGit(t, source, "worktree", "remove", s.Repositories[0].Path)
	report, err := DeleteSession("id:"+s.ID, s.ID, false)
	if err != nil || !report.Deleted {
		t.Fatalf("retry %+v %v", report, err)
	}
}

func TestDeleteRefusesDetachedMemberEvenWithDiscard(t *testing.T) {
	s, source := deleteFixture(t)
	path := s.Repositories[0].Path
	mustGit(t, path, "checkout", "--detach")
	if err := os.WriteFile(filepath.Join(path, "unique"), []byte("unique commit"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, path, "add", "unique")
	mustGit(t, path, "commit", "-m", "unique detached commit")
	head := mustGit(t, path, "rev-parse", "HEAD")
	for _, discard := range []bool{false, true} {
		report, err := DeleteSession("id:"+s.ID, s.ID, discard)
		if err == nil || report.Deleted || !strings.Contains(err.Error(), "detached HEAD") {
			t.Fatalf("detached deletion %+v %v", report, err)
		}
		if got := mustGit(t, path, "rev-parse", "HEAD"); got != head {
			t.Fatalf("HEAD changed %s", got)
		}
	}
	mustGit(t, path, "switch", "-c", "rescued-detached")
	if _, err := DeleteSession("id:"+s.ID, s.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, source, "rev-parse", "rescued-detached"); got != head {
		t.Fatalf("rescued commit changed %s", got)
	}
}

func TestDeleteRetainsManifestAfterPartialRootCleanup(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses permission failure fixture")
	}
	s, _ := deleteFixture(t)
	root := SessionPath(s.ID)
	blocked := filepath.Join(root, ".exchange", "blocked")
	if err := os.MkdirAll(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "payload"), []byte("retained"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0o700) })
	report, err := DeleteSession("id:"+s.ID, s.ID, false)
	if err == nil || report.Deleted || len(report.RemovedWorktrees) != 1 {
		t.Fatalf("partial %+v %v", report, err)
	}
	if _, err := InspectDeleteSession("id:" + s.ID); err != nil {
		t.Fatalf("partial environment undiscoverable: %v", err)
	}
	if err := os.Chmod(blocked, 0o700); err != nil {
		t.Fatal(err)
	}
	report, err = DeleteSession("id:"+s.ID, s.ID, false)
	if err != nil || !report.Deleted {
		t.Fatalf("retry %+v %v", report, err)
	}
}

func TestDeletePreviewDoesNotRefreshReferenceIndex(t *testing.T) {
	s, _, _ := referenceFixture(t)
	path := s.References[0].Path
	tracked := filepath.Join(path, "README.md")
	stale := time.Now().Add(-24 * time.Hour)
	if err := os.Chtimes(tracked, stale, stale); err != nil {
		t.Fatal(err)
	}
	index := mustGit(t, path, "rev-parse", "--path-format=absolute", "--git-path", "index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	report, err := PreviewDelete("id:"+s.ID, false)
	if err != nil || len(report.Blockers) > 0 {
		t.Fatalf("preview %+v %v", report, err)
	}
	after, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Fatal("preview refreshed reference Git index")
	}
	mustGit(t, path, "status", "--porcelain")
	refreshed, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(before, refreshed) {
		t.Fatal("fixture did not exercise an index refresh")
	}
}

func TestDeletePreservesRootDataArrivingDuringWorktreeRemoval(t *testing.T) {
	for _, recreated := range []bool{false, true} {
		t.Run(fmt.Sprint(recreated), func(t *testing.T) {
			s, _ := deleteFixture(t)
			root := SessionPath(s.ID)
			late := filepath.Join(root, "late-note")
			if recreated {
				late = filepath.Join(s.Repositories[0].Path, "late-note")
			}
			realGit, err := exec.LookPath("git")
			if err != nil {
				t.Fatal(err)
			}
			shim := t.TempDir()
			script := "#!/bin/sh\ncase \" $* \" in *' worktree remove '*) \"$XWING_DELETE_TEST_GIT\" \"$@\" || exit $?; mkdir -p \"$(dirname \"$XWING_DELETE_TEST_LATE\")\"; printf 'late data' > \"$XWING_DELETE_TEST_LATE\"; exit 0;; esac\nexec \"$XWING_DELETE_TEST_GIT\" \"$@\"\n"
			if err := os.WriteFile(filepath.Join(shim, "git"), []byte(script), 0o700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("XWING_DELETE_TEST_GIT", realGit)
			t.Setenv("XWING_DELETE_TEST_LATE", late)
			t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
			report, err := DeleteSession("id:"+s.ID, s.ID, false)
			if err == nil || report.Deleted || len(report.RemovedWorktrees) != 1 {
				t.Fatalf("late file deletion %+v %v", report, err)
			}
			if data, err := os.ReadFile(late); err != nil || string(data) != "late data" {
				t.Fatalf("late data lost: %q %v", data, err)
			}
			if _, err := InspectDeleteSession("id:" + s.ID); err != nil {
				t.Fatalf("manifest lost: %v", err)
			}
			if err := os.Remove(late); err != nil {
				t.Fatal(err)
			}
			if recreated {
				if err := os.Remove(s.Repositories[0].Path); err != nil {
					t.Fatal(err)
				}
			}
			report, err = DeleteSession("id:"+s.ID, s.ID, false)
			if err != nil || !report.Deleted {
				t.Fatalf("retry %+v %v", report, err)
			}
			if _, err := os.Lstat(filepath.Join(sessionIDsRoot(), s.ID)); !os.IsNotExist(err) {
				t.Fatalf("identity link retained: %v", err)
			}
		})
	}
}

func TestDeleteAppInstallGeneratedFiles(t *testing.T) {
	for _, tc := range []struct {
		name, blocker string
	}{
		{name: "workspace install"},
		{name: "ignored contents", blocker: "apps/web/node_modules/"},
		{name: "content-only user data", blocker: ".setup/dist/"},
		{name: "user data", blocker: ".setup/userdata/"},
		{name: "env file", blocker: ".env"},
		{name: "unknown ignored", blocker: "private/"},
		{name: "untracked", blocker: "notes.txt"},
		{name: "modules symlink", blocker: "apps/web/node_modules"},
		{name: "marker symlink", blocker: ".setup/done"},
		{name: "marker directory", blocker: ".setup/done/"},
		{name: "marker content", blocker: ".setup/done"},
		{name: "running install", blocker: ".setup/running"},
		{name: "no installer", blocker: ".setup/"},
		{name: "different installer"},
		{name: "undeclared marker", blocker: ".setup/"},
		{name: "parent traversal", blocker: ".setup/"},
		{name: "untracked manifest", blocker: ".setup/"},
		{name: "nested output"},
		{name: "nested output sibling", blocker: ".setup/private"},
		{name: "nested output contents"},
		{name: "nested output contents sibling", blocker: ".setup/nested/dist"},
		{name: "root output"},
		{name: "multiple outputs"},
		{name: "nonempty conventional output", blocker: "next-env.d.ts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := deleteFixture(t)
			repo := s.Repositories[0].Path
			files := map[string]string{
				".gitignore":                  "node_modules/\n.setup/\n.env\nprivate/\n",
				".xwing-env.yaml":             "project: demo\ncommands:\n  install:\n    argv: [sh, setup.sh]\n    outputs: [.setup/done]\n",
				"setup.sh":                    "// fixture installer\n",
				"pnpm-workspace.yaml":         "packages: [apps/*]\n",
				"tools/package.json":          "{}\n",
				"pnpm-lock.yaml":              "lockfileVersion: '9.0'\n",
				"package.json":                "{}\n",
				"apps/web/package.json":       "{}\n",
				".repos/fixture/package.json": "{}\n",
			}
			if tc.name == "no installer" {
				files[".xwing-env.yaml"] = "project: demo\n"
			}
			if tc.name == "different installer" {
				files[".xwing-env.yaml"] = "project: demo\ncommands:\n  install:\n    argv: [echo, ready]\n    outputs: [.setup/done]\n"
			}
			if tc.name == "undeclared marker" {
				files[".xwing-env.yaml"] = "project: demo\ncommands:\n  install:\n    argv: [sh, setup.sh]\n"
			}
			if tc.name == "parent traversal" {
				files[".xwing-env.yaml"] = "project: demo\ncommands:\n  install:\n    argv: [sh, setup.sh]\n    outputs: [.setup/../done]\n"
			}
			if strings.HasPrefix(tc.name, "nested output") {
				files[".xwing-env.yaml"] = "project: demo\ncommands:\n  install:\n    argv: [sh, setup.sh]\n    outputs: [.setup/nested/done]\n"
			}
			if tc.name == "root output" || tc.name == "nonempty conventional output" {
				output := "setup-ready"
				if tc.name == "nonempty conventional output" {
					output = "next-env.d.ts"
				}
				files[".gitignore"] += output + "\n"
				files[".xwing-env.yaml"] = "project: demo\ncommands:\n  install:\n    argv: [echo, ready]\n    outputs: [" + output + "]\n"
			}
			if tc.name == "multiple outputs" {
				files[".xwing-env.yaml"] = "project: demo\ncommands:\n  install:\n    argv: [echo, ready]\n    outputs: [.setup/done, .setup/other]\n"
			}
			if tc.name == "ignored contents" || tc.name == "content-only user data" {
				files[".gitignore"] = "**/node_modules/*\n.setup/*\n"
			}
			if strings.HasPrefix(tc.name, "nested output contents") {
				files[".gitignore"] = "node_modules/\n.setup/*\n"
			}
			for path, content := range files {
				writeTree(t, filepath.Join(repo, path), content)
			}
			mustGit(t, repo, "add", ".gitignore", "setup.sh", "package.json", "apps/web/package.json", ".repos/fixture/package.json", "pnpm-workspace.yaml", "tools/package.json", "pnpm-lock.yaml")
			if tc.name != "untracked manifest" {
				mustGit(t, repo, "add", ".xwing-env.yaml")
			}
			mustGit(t, repo, "commit", "-m", "declare app install")
			writeTree(t, filepath.Join(repo, "node_modules/.modules.yaml"), "installed\n")
			if tc.name == "modules symlink" {
				if err := os.Symlink(filepath.Join(repo, "node_modules"), filepath.Join(repo, "apps/web/node_modules")); err != nil {
					t.Fatal(err)
				}
			} else {
				writeTree(t, filepath.Join(repo, "apps/web/node_modules/pkg/index.js"), "installed\n")
			}
			marker := filepath.Join(repo, ".setup/done")
			if strings.HasPrefix(tc.name, "nested output") {
				marker = filepath.Join(repo, ".setup/nested/done")
			}
			if tc.name == "root output" {
				marker = filepath.Join(repo, "setup-ready")
			}
			if tc.name == "nonempty conventional output" {
				marker = filepath.Join(repo, "next-env.d.ts")
			}
			writeTree(t, marker, "")
			switch tc.name {
			case "marker symlink", "marker directory":
				if err := os.Remove(marker); err != nil {
					t.Fatal(err)
				}
				if tc.name == "marker symlink" {
					if err := os.Symlink(filepath.Join(repo, "README.md"), marker); err != nil {
						t.Fatal(err)
					}
				} else {
					writeTree(t, filepath.Join(marker, "note"), "private\n")
				}
			case "nested output sibling":
				writeTree(t, filepath.Join(repo, ".setup/private"), "private\n")
			case "nested output contents sibling":
				writeTree(t, filepath.Join(repo, ".setup/nested/dist/payload"), "private\n")
			case "multiple outputs":
				writeTree(t, filepath.Join(repo, ".setup/other"), "")
			case "marker content", "nonempty conventional output":
				writeFile(t, marker, "private\n")
			case "content-only user data":
				writeTree(t, filepath.Join(repo, ".setup/dist/payload"), "private\n")
			case "user data":
				writeTree(t, filepath.Join(repo, ".setup/userdata/statev2.sqlite"), "private\n")
			case "running install":
				writeTree(t, filepath.Join(repo, ".setup/running"), "123\n")
			case "env file":
				writeTree(t, filepath.Join(repo, ".env"), "private\n")
			case "unknown ignored", "untracked":
				writeTree(t, filepath.Join(repo, tc.blocker, "payload"), "private\n")
			}
			report, err := PreviewDelete("id:"+s.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			if tc.blocker != "" {
				if len(report.Blockers) == 0 {
					t.Fatal("protected data accepted for deletion")
				}
				if !strings.Contains(strings.Join(report.Blockers, "\n"), strings.TrimSuffix(tc.blocker, "/")) {
					t.Fatalf("blocker must identify protected path %q: %v", tc.blocker, report.Blockers)
				}
				if _, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil {
					t.Fatal("protected data deleted")
				}
				if _, err := os.Stat(repo); err != nil {
					t.Fatal(err)
				}
				return
			}
			if len(report.Blockers) != 0 {
				t.Fatalf("install-generated files block cleanup: %v", report.Blockers)
			}
			if _, err := os.Stat(marker); err != nil {
				t.Fatalf("preview removed marker: %v", err)
			}
			if report, err := DeleteSession("id:"+s.ID, s.ID, false); err != nil || !report.Deleted {
				t.Fatalf("delete: %+v %v", report, err)
			}
		})
	}
}

func TestDeleteRegenerablePaths(t *testing.T) {
	for _, tc := range []struct {
		name, output, generated, kind string
		blocked                       bool
		archiveDrops                  bool
	}{
		{name: "sparkwing pin", output: ".sparkwing/.resolved.sum", kind: "file"},
		{name: "sparkwing tools", output: ".sparkwing/.tools"},
		{name: "sparkwing cache", output: ".sparkwing/cache"},
		{name: "sparkwing jobs cache", output: ".sparkwing/jobs/.sparkwing/cache"},
		{name: "ignored sparkwing parent", output: ".sparkwing/cache", kind: "ignored parent"},
		{name: "other sparkwing data", output: ".sparkwing/private", blocked: true},
		{name: "other sparkwing build", output: ".sparkwing/dist", blocked: true, archiveDrops: true},
		{name: "sparkwing sibling", output: ".sparkwing/cache", kind: "sibling", blocked: true},
		{name: "nested sparkwing", output: "other/.sparkwing/cache", blocked: true},
		{name: "pin directory", output: ".sparkwing/.resolved.sum", blocked: true},
		{name: "cache file", output: ".sparkwing/cache", kind: "file", blocked: true},
		{name: "sparkwing symlink", output: ".sparkwing/cache", kind: "symlink", blocked: true},
		{name: "sparkwing nested symlink", output: ".sparkwing/.tools", kind: "nested symlink", blocked: true},
		{name: "sparkwing parent symlink", output: ".sparkwing/cache", kind: "parent symlink", blocked: true},
		{name: "sparkwing tracked contents", output: ".sparkwing/cache", kind: "tracked", blocked: true},
		{name: "generated directory", output: "apps/mobile/.generated", generated: "apps/mobile/.generated"},
		{name: "ignored generated parent", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "ignored parent"},
		{name: "generated sibling", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "sibling", blocked: true},
		{name: "undeclared directory", output: "apps/mobile/.generated", blocked: true},
		{name: "generated traversal", output: "apps/mobile/.generated", generated: "apps/mobile/../mobile/.generated", blocked: true},
		{name: "generated symlink", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "symlink", blocked: true},
		{name: "generated nested symlink", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "nested symlink", blocked: true},
		{name: "generated parent symlink", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "parent symlink", blocked: true},
		{name: "generated tracked contents", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "tracked", blocked: true},
		{name: "generated unignored", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "unignored", blocked: true},
		{name: "generated file", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "file", blocked: true},
		{name: "untracked declaration", output: "apps/mobile/.generated", generated: "apps/mobile/.generated", kind: "untracked manifest", blocked: true},
		{name: "dev state", output: ".t3/userdata", generated: "apps/mobile/.generated", blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := deleteFixture(t)
			repo := s.Repositories[0].Path
			ignore := tc.output + "\n"
			if tc.kind == "ignored parent" || tc.kind == "sibling" {
				ignore = strings.Split(tc.output, "/")[0] + "/\n"
			}
			if tc.kind == "unignored" {
				ignore = ""
			}
			writeTree(t, filepath.Join(repo, ".gitignore"), ignore)
			writeTree(t, filepath.Join(repo, ".xwing-env.yaml"), "project: demo\ngenerated: ['"+tc.generated+"']\n")
			if tc.generated == "" {
				writeTree(t, filepath.Join(repo, ".xwing-env.yaml"), "project: demo\n")
			}
			mustGit(t, repo, "add", ".gitignore")
			if tc.kind != "untracked manifest" {
				mustGit(t, repo, "add", ".xwing-env.yaml")
			}
			full := filepath.Join(repo, tc.output)
			switch tc.kind {
			case "file":
				writeTree(t, full, "generated\n")
			case "symlink":
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), full); err != nil {
					t.Fatal(err)
				}
			case "parent symlink":
				if err := os.MkdirAll(filepath.Dir(filepath.Dir(full)), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), filepath.Dir(full)); err != nil {
					t.Fatal(err)
				}
				writeTree(t, filepath.Join(full, "payload"), "generated\n")
			default:
				writeTree(t, filepath.Join(full, "payload"), "generated\n")
			}
			if tc.kind == "tracked" {
				mustGit(t, repo, "add", "-f", tc.output+"/payload")
			}
			mustGit(t, repo, "commit", "-m", "declare generated output")
			if tc.kind == "tracked" {
				writeTree(t, filepath.Join(full, "extra"), "generated\n")
			}
			if tc.kind == "nested symlink" {
				if err := os.Symlink(t.TempDir(), filepath.Join(full, "link")); err != nil {
					t.Fatal(err)
				}
			}
			if tc.kind == "sibling" {
				writeTree(t, filepath.Join(filepath.Dir(full), "private"), "keep\n")
			}
			mustGit(t, repo, "push", "origin", "HEAD")
			report, err := PreviewDelete("id:"+s.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			if (len(report.Blockers) > 0) != tc.blocked {
				t.Fatalf("preview blockers = %v, want blocked %v", report.Blockers, tc.blocked)
			}
			s, err = ArchiveSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			archiveBlocked := tc.blocked && !tc.archiveDrops
			if lifecycle := AssessLifecycle(s, time.Now().Add(AutoDeleteAfter+time.Hour)); lifecycle.Eligible() == archiveBlocked {
				t.Fatalf("gc eligibility = %+v, want blocked %v", lifecycle, archiveBlocked)
			}
			deleted, err := DeleteSession("id:"+s.ID, s.ID, false)
			if archiveBlocked {
				if err == nil || deleted.Deleted {
					t.Fatal("protected path deleted")
				}
				if s.Repositories[0].ArchiveSnapshot {
					restored, err := RestoreSession(s.ID)
					if err != nil {
						t.Fatal(err)
					}
					if _, err := os.Lstat(filepath.Join(restored.Repositories[0].Path, tc.output)); err != nil {
						t.Fatal(err)
					}
				} else if _, err := os.Lstat(filepath.Join(s.Repositories[0].Path, tc.output)); err != nil {
					t.Fatal(err)
				}
			} else if err != nil || !deleted.Deleted {
				t.Fatalf("generated output blocked deletion: %+v %v", deleted, err)
			}
		})
	}
}
