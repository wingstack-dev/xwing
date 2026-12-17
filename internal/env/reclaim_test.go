package env

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReclaimReportsExchangeScratchAndKeepsHandoffs(t *testing.T) {
	for _, kind := range []string{"directory", "file", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("XWING_HOME", t.TempDir())
			session, _, err := CreateSession("scratch", "", FreshnessOff, PublishedDeny)
			if err != nil {
				t.Fatal(err)
			}
			root := SessionExchangePath(session.ID)
			for _, name := range []string{"envelopes", "receipts", "artifacts"} {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(path, 0o700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(path, "keep"), "handoff")
			}
			scratch := filepath.Join(root, "private-home")
			wantBytes := int64(-1)
			outside := filepath.Join(t.TempDir(), "keep")
			switch kind {
			case "directory":
				if err := os.Mkdir(scratch, 0o700); err != nil {
					t.Fatal(err)
				}
				writeFile(t, filepath.Join(scratch, "cache"), strings.Repeat("x", 1024))
			case "file":
				writeFile(t, scratch, strings.Repeat("x", 1024))
			case "symlink":
				writeFile(t, outside, "keep")
				if err := os.Symlink(outside, scratch); err != nil {
					t.Fatal(err)
				}
				wantBytes = 0
			}
			if wantBytes < 0 {
				measured := scratch
				if kind == "directory" {
					measured = filepath.Join(scratch, "cache")
				}
				wantBytes = allocated(t, measured)
			}
			now := time.Now()
			recent, err := ReclaimableItems(ReclaimOptions{Now: now, Idle: time.Hour})
			if err != nil || len(recent.Items) != 0 {
				t.Fatalf("recent environment = %+v, %v", recent, err)
			}
			report, err := ReclaimableItems(ReclaimOptions{Now: now})
			if err != nil {
				t.Fatal(err)
			}
			if len(report.Items) != 1 {
				t.Fatalf("items = %+v, want only scratch", report.Items)
			}
			item := report.Items[0]
			if item.Kind != ReclaimScratch || item.Path != scratch || item.Bytes != wantBytes || item.Modified == "" {
				t.Fatalf("scratch = %+v", item)
			}
			if err := Reclaim(item); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Lstat(scratch); !os.IsNotExist(err) {
				t.Fatalf("scratch survived: %v", err)
			}
			for _, name := range []string{"envelopes", "receipts", "artifacts"} {
				if _, err := os.Stat(filepath.Join(root, name, "keep")); err != nil {
					t.Fatalf("handoff %s removed: %v", name, err)
				}
			}
			if kind == "symlink" {
				if _, err := os.Stat(outside); err != nil {
					t.Fatalf("symlink target removed: %v", err)
				}
			}
		})
	}
}

func TestReclaimKeepsRecentExchangeScratch(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("scratch-age", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	root := SessionExchangePath(session.ID)
	fresh := filepath.Join(root, "fresh")
	stale := filepath.Join(root, "stale")
	writeFile(t, fresh, "fresh")
	if err := os.Mkdir(stale, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(stale, "cache"), "stale")
	now := time.Now()
	old := now.Add(-30 * 24 * time.Hour)
	for _, path := range []string{stale, filepath.Join(stale, "cache")} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}
	report, err := ReclaimableItems(ReclaimOptions{Now: now, OlderThan: 7 * 24 * time.Hour})
	if err != nil || len(report.Items) != 1 || report.Items[0].Path != stale {
		t.Fatalf("age-filtered scratch = %+v, %v", report.Items, err)
	}
	if err := Reclaim(report.Items[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatalf("fresh scratch removed: %v", err)
	}
}

func TestReclaimScratchRefusesHandoffsOutsidePathsAndUncleanPaths(t *testing.T) {
	t.Setenv("XWING_HOME", t.TempDir())
	session, _, err := CreateSession("scratch-guard", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	root := SessionExchangePath(session.ID)
	artifact := filepath.Join(root, "artifacts", "keep")
	writeTree(t, artifact, "handoff")
	outside := filepath.Join(SessionPath(session.ID), "outside")
	writeFile(t, outside, "keep")
	scratch := filepath.Join(root, "scratch")
	writeFile(t, scratch, "keep")
	for _, path := range []string{
		filepath.Join(root, "artifacts"), outside,
		root + "/.", root + "/..", root + "//scratch", root + "/scratch/../scratch",
	} {
		err := Reclaim(Reclaimable{SessionID: session.ID, Kind: ReclaimScratch, Path: path})
		if err == nil || !strings.Contains(err.Error(), "outside the storage") {
			t.Errorf("reclaim %s = %v, want refusal", path, err)
		}
	}
	for _, path := range []string{artifact, outside, scratch} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("refused path removed: %v", err)
		}
	}
}

// reclaimRepo builds a repository whose .gitignore covers only web's generated
// directories, so tools/dist shares a generated name while staying authored
// content that a reclaim pass must never report.
func reclaimRepo(t *testing.T) (string, Session, Result) {
	t.Helper()
	repo := setupRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n/web/dist/\n/web/.next/\n/web/.build-state/\n/web/.lint-cache/\n/web/.tmp/\n/web/.claude-scratch/\n")
	web := filepath.Join(repo, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(web, "package.json"), `{"name":"fixture","private":true}`+"\n")
	writeFile(t, filepath.Join(web, "package-lock.json"), `{"lockfileVersion":3,"packages":{}}`+"\n")
	tracked := filepath.Join(repo, "tools", "dist")
	if err := os.MkdirAll(tracked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(tracked, "keep.txt"), "authored\n")
	mustGit(t, repo, "add", ".gitignore", "web/package.json", "web/package-lock.json", "tools/dist/keep.txt")
	mustGit(t, repo, "commit", "-m", "fixture")
	session, _, err := CreateSession("reclaim", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	session, result, err := AddRepository(session.ID, repo, "reclaim-work", "main")
	if err != nil {
		t.Fatal(err)
	}
	return repo, session, result
}

func TestReclaimReportsIgnoredBuildOutputAndSparesTrackedDirectories(t *testing.T) {
	_, _, result := reclaimRepo(t)
	generated := filepath.Join(result.Path, "web", "dist")
	if err := os.MkdirAll(generated, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(generated, "bundle.js"), strings.Repeat("x", 4096))
	outputs := []string{".build-state", ".lint-cache", ".tmp", ".claude-scratch"}
	for _, name := range outputs {
		writeTree(t, filepath.Join(result.Path, "web", name, "data"), "output")
	}

	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Idle: 0})
	if err != nil {
		t.Fatal(err)
	}
	var found *Reclaimable
	reported := map[string]bool{}
	for i := range report.Items {
		reported[report.Items[i].Path] = true
		if report.Items[i].Path == generated {
			found = &report.Items[i]
		}
		if strings.Contains(report.Items[i].Path, filepath.Join("tools", "dist")) {
			t.Fatalf("tracked directory reported as reclaimable: %+v", report.Items[i])
		}
	}
	for _, name := range outputs {
		if !reported[filepath.Join(result.Path, "web", name)] {
			t.Errorf("%s build output was not reported", name)
		}
	}
	if found == nil {
		t.Fatalf("ignored build output was not reported; items = %+v", report.Items)
	}
	if found.Kind != ReclaimBuildOutput || found.Bytes < 4096 {
		t.Fatalf("item = %+v, want build-output of at least 4096 bytes", *found)
	}
	if err := Reclaim(*found); err != nil {
		t.Fatalf("reclaim: %v", err)
	}
	if _, err := os.Stat(generated); !os.IsNotExist(err) {
		t.Fatalf("build output survived reclaim: %v", err)
	}
	if _, err := os.Stat(filepath.Join(result.Path, "tools", "dist", "keep.txt")); err != nil {
		t.Fatalf("tracked file was removed: %v", err)
	}
}

func TestReclaimArchivedOutputAndScratchKeepsHandoffs(t *testing.T) {
	_, session, _ := reclaimRepo(t)
	exchange := SessionExchangePath(session.ID)
	writeTree(t, filepath.Join(exchange, "foreign", "cache"), strings.Repeat("s", 1024))
	for _, name := range SessionExchangeDirectories() {
		writeTree(t, filepath.Join(exchange, name, "keep"), "handoff")
	}
	archived := archiveFullTreeForTest(t, session.ID)
	writeTree(t, filepath.Join(archived.Repositories[0].Path, "web", ".next", "bundle.js"), strings.Repeat("b", 4096))
	candidate := filepath.Join(Home(), "candidates", archived.ID, "keep")
	writeTree(t, candidate, "candidate")
	activity := LastActivity(archived)
	recent, err := ReclaimableItems(ReclaimOptions{Now: activity.Add(time.Hour), Idle: 2 * time.Hour})
	if err != nil || recent.Scanned != 1 || len(recent.Items) != 0 {
		t.Fatalf("recent archive = %+v, %v", recent, err)
	}
	report, err := ReclaimableItems(ReclaimOptions{Now: activity.Add(DefaultReclaimIdle), Idle: DefaultReclaimIdle})
	wantBytes := allocated(t, filepath.Join(archived.Repositories[0].Path, "web", ".next", "bundle.js"), filepath.Join(archived.ExchangePath, "foreign", "cache"))
	if err != nil || report.Scanned != 1 || len(report.Items) != 2 || report.Bytes != wantBytes {
		t.Fatalf("archived reclaim = %+v, %v", report, err)
	}
	want := map[string]string{
		filepath.Join(archived.Repositories[0].Path, "web", ".next"): ReclaimBuildOutput,
		filepath.Join(archived.ExchangePath, "foreign"):              ReclaimScratch,
	}
	for _, item := range report.Items {
		if want[item.Path] != item.Kind || item.SessionID != archived.ID || item.IdleDays != 7 {
			t.Fatalf("archived item = %+v", item)
		}
		if err := Reclaim(item); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(item.Path); !os.IsNotExist(err) {
			t.Fatalf("%s survived reclaim: %v", item.Path, err)
		}
	}
	for _, name := range SessionExchangeDirectories() {
		if data, err := os.ReadFile(filepath.Join(archived.ExchangePath, name, "keep")); err != nil || string(data) != "handoff" {
			t.Fatalf("handoff %s lost: %q, %v", name, data, err)
		}
	}
	for _, path := range []string{candidate, filepath.Join(archived.Path, ".xwing"), filepath.Join(archived.Repositories[0].Path, "README.md")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("retained %s removed: %v", path, err)
		}
	}
}

func TestReclaimReportsDependenciesOnlyWhenAsked(t *testing.T) {
	repo := setupRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n")
	web := filepath.Join(repo, "web")
	if err := os.MkdirAll(web, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(web, "package.json"), `{"name":"fixture","private":true}`+"\n")
	writeFile(t, filepath.Join(web, "package-lock.json"), `{"lockfileVersion":3,"packages":{}}`+"\n")
	mustGit(t, repo, "add", ".gitignore", "web/package.json", "web/package-lock.json")
	mustGit(t, repo, "commit", "-m", "fixture")
	session, _, err := CreateSession("reclaim-deps", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := AddRepositoryWithDependencies(session.ID, repo, "deps-work", "main",
		[]DependencySpec{{Path: "web", Manager: "npm", Runtime: "node"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	modules := filepath.Join(result.Path, "web", "node_modules")
	if err := os.MkdirAll(modules, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(modules, "installed.js"), strings.Repeat("y", 2048))

	plain, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Idle: 0})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range plain.Items {
		if item.Path == modules {
			t.Fatalf("dependencies reported without --dependencies: %+v", item)
		}
	}
	withDeps, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Idle: 0, Dependencies: true})
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, item := range withDeps.Items {
		if item.Path == modules && item.Kind == ReclaimDependencies {
			found = true
		}
	}
	if !found {
		t.Fatalf("dependencies not reported with --dependencies; items = %+v", withDeps.Items)
	}
	for _, kind := range []string{"file", "symlink"} {
		if err := os.RemoveAll(modules); err != nil {
			t.Fatal(err)
		}
		if kind == "file" {
			writeFile(t, modules, "keep")
		} else if err := os.Symlink(t.TempDir(), modules); err != nil {
			t.Fatal(err)
		}
		report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Dependencies: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range report.Items {
			if item.Path == modules {
				t.Errorf("%s install reported as reclaimable: %+v", kind, item)
			}
		}
	}
}

func TestReclaimSkipsRecentEnvironmentsAndRefusesOutsidePaths(t *testing.T) {
	_, _, result := reclaimRepo(t)
	generated := filepath.Join(result.Path, "web", ".next")
	if err := os.MkdirAll(generated, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(generated, "chunk.js"), strings.Repeat("z", 1024))

	recent, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Idle: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range recent.Items {
		if item.Kind == ReclaimBuildOutput {
			t.Fatalf("a just-created environment was reported as idle: %+v", item)
		}
	}
	outside := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	err = Reclaim(Reclaimable{SessionID: "unknown", Kind: ReclaimBuildOutput, Path: outside})
	if err == nil || !strings.Contains(err.Error(), "outside the storage") {
		t.Fatalf("reclaim of an outside path = %v, want refusal", err)
	}
	if _, statErr := os.Stat(outside); statErr != nil {
		t.Fatalf("refused path was removed: %v", statErr)
	}
}

func TestReclaimKeepsStorageHeldAfterTheReport(t *testing.T) {
	_, session, repo := reclaimRepo(t)
	paths := []string{
		filepath.Join(repo.Path, "web", "dist", "output.js"),
		filepath.Join(repo.Path, "web", "node_modules", "package.js"),
		filepath.Join(SessionExchangePath(session.ID), "scratch", "data"),
	}
	for _, path := range paths {
		writeTree(t, path, "keep\n")
	}
	var items []Reclaimable
	for _, path := range paths {
		items = append(items, reclaimItemAt(t, filepath.Dir(path)))
	}
	if _, _, err := RegisterHold("id:"+session.ID, "fixture", "reclaim", "Keep environment", ""); err != nil {
		t.Fatal(err)
	}
	for i, item := range items {
		if err := Reclaim(item); err == nil || !strings.Contains(err.Error(), "held by fixture reclaim") {
			t.Errorf("reclaim %s after hold registration = %v", item.Path, err)
		}
		if _, err := os.Stat(paths[i]); err != nil {
			t.Errorf("protected storage %s was removed: %v", paths[i], err)
		}
	}
}

func TestReclaimIgnoredInstallKeepsOutsideSymlinkTarget(t *testing.T) {
	_, _, repo := reclaimRepo(t)
	outside := filepath.Join(t.TempDir(), "outside")
	writeTree(t, filepath.Join(outside, "keep"), "outside\n")
	modules := filepath.Join(repo.Path, "web", "node_modules")
	writeTree(t, filepath.Join(modules, "installed.js"), "ignored\n")
	if err := os.Symlink(outside, filepath.Join(modules, "linked-package")); err != nil {
		t.Fatal(err)
	}
	if err := Reclaim(reclaimItemAt(t, modules)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(modules); !os.IsNotExist(err) {
		t.Fatalf("install remains: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(got) != "outside\n" {
		t.Fatalf("outside target = %q, %v", got, err)
	}
}

func TestReclaimRefusesInstallReplacedBySymlink(t *testing.T) {
	_, _, repo := reclaimRepo(t)
	outside := filepath.Join(t.TempDir(), "outside")
	writeTree(t, filepath.Join(outside, "keep"), "outside\n")
	replacement := filepath.Join(repo.Path, "web", "replacement")
	if err := os.Symlink(outside, replacement); err != nil {
		t.Fatal(err)
	}
	parent := filepath.Join("web", "node_modules", "mixed")
	tracked := filepath.Join(parent, "tracked.js")
	writeTree(t, filepath.Join(repo.Path, tracked), "tracked\n")
	mustGit(t, repo.Path, "add", "-f", tracked)
	modules := filepath.Join(repo.Path, parent, "node_modules")
	writeTree(t, filepath.Join(modules, "installed.js"), "ignored\n")
	item := reclaimItemAt(t, modules)
	if err := os.Rename(modules, modules+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, modules); err != nil {
		t.Fatal(err)
	}
	if err := Reclaim(item); err == nil || !strings.Contains(err.Error(), "no longer a plain directory") {
		t.Fatalf("reclaim replaced install = %v", err)
	}
	if target, err := os.Readlink(modules); err != nil || target != outside {
		t.Fatalf("replacement symlink target = %q, %v", target, err)
	}
	if got, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(got) != "outside\n" {
		t.Fatalf("outside target = %q, %v", got, err)
	}
}

func TestReclaimKeepsStorageNewerThanTheRequestedAge(t *testing.T) {
	_, _, result := reclaimRepo(t)
	stale := filepath.Join(result.Path, "web", "dist")
	fresh := filepath.Join(result.Path, "web", ".next")
	for _, dir := range []string{stale, fresh} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(dir, "bundle.js"), strings.Repeat("x", 2048))
	}
	old := time.Now().Add(-30 * 24 * time.Hour)
	for _, path := range []string{filepath.Join(stale, "bundle.js"), stale} {
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
	}

	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Idle: 0, OlderThan: 7 * 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	var sawStale bool
	for _, item := range report.Items {
		if item.Path == fresh {
			t.Fatalf("storage a build just touched was reported: %+v", item)
		}
		if item.Path == stale {
			sawStale = true
			if item.Modified == "" {
				t.Errorf("item carries no modification time: %+v", item)
			}
		}
	}
	if !sawStale {
		t.Fatalf("stale build output was not reported; items = %+v", report.Items)
	}

	all, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Idle: 0})
	if err != nil {
		t.Fatal(err)
	}
	var count int
	for _, item := range all.Items {
		if item.Path == stale || item.Path == fresh {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("no age window reported %d of the two directories, want both", count)
	}
}

func TestReclaimReportsADependencyInsideBuildOutputOnlyOnce(t *testing.T) {
	repo := setupRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\n/web/dist/\n")
	mustGit(t, repo, "add", ".gitignore")
	mustGit(t, repo, "commit", "-m", "fixture")
	session, _, err := CreateSession("reclaim-nested", "", FreshnessOff, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	_, result, err := AddRepositoryWithDependencies(session.ID, repo, "nested-work", "main",
		[]DependencySpec{{Path: "web/dist", Manager: "npm", Runtime: "node"}}, false)
	if err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(result.Path, "web", "dist")
	modules := filepath.Join(dist, "node_modules")
	if err := os.MkdirAll(modules, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dist, "package-lock.json"), `{"lockfileVersion":3,"packages":{}}`+"\n")
	writeFile(t, filepath.Join(dist, "bundle.js"), strings.Repeat("x", 4096))
	writeFile(t, filepath.Join(modules, "lib.js"), strings.Repeat("y", 1024))

	report, err := ReclaimableItems(ReclaimOptions{Now: time.Now(), Idle: 0, Dependencies: true})
	if err != nil {
		t.Fatal(err)
	}
	var sawDist bool
	for _, item := range report.Items {
		if item.Path == modules {
			t.Errorf("dependency inside reported build output was reported separately: %+v", item)
		}
		if item.Path == dist {
			sawDist = true
		}
	}
	if !sawDist {
		t.Fatalf("build output holding the dependency was not reported; items = %+v", report.Items)
	}
	if want := allocated(t, filepath.Join(dist, "package-lock.json"), filepath.Join(dist, "bundle.js"), filepath.Join(modules, "lib.js")); report.Bytes != want {
		t.Fatalf("report bytes = %d, want %d; items = %+v", report.Bytes, want, report.Items)
	}
}
