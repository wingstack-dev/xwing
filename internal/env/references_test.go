package env

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func referenceFixture(t *testing.T) (Session, string, string) {
	t.Helper()
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, remote := setupRemoteRepo(t)
	s, _, err := CreateSession("references", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	s, err = AddReference(s.ID, source, "")
	if err != nil {
		t.Fatal(err)
	}
	return s, source, remote
}

func TestReferencePromotionKeepsUnpushedLocalDefaultCommits(t *testing.T) {
	s, source, _ := referenceFixture(t)
	localHead := commitLocal(t, source, "unpushed.txt")
	_, result, err := AddRepository(s.ID, source, "promoted-ahead", "main")
	if err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, result.Path, "rev-parse", "HEAD"); got != localHead {
		t.Fatalf("promoted head = %s, want local default tip %s", got, localHead)
	}
	if !strings.Contains(result.RefreshReason, "1 commit(s) not on origin/main") {
		t.Fatalf("refresh reason = %q, want the unpushed count", result.RefreshReason)
	}
}

func TestReferencePromotionRefusesDivergedDefaultBranch(t *testing.T) {
	s, source, remote := referenceFixture(t)
	commitLocal(t, source, "unpushed.txt")
	remoteHead := advanceRemote(t, remote, "fresh.txt")
	mustGit(t, source, "fetch", "origin")
	if _, _, err := AddRepository(s.ID, source, "promoted-diverged", ""); err == nil || !strings.Contains(err.Error(), "have diverged") {
		t.Fatalf("diverged promotion error = %v, want a refusal", err)
	}
	_, result, err := AddRepository(s.ID, source, "promoted-diverged", "origin/main")
	if err != nil {
		t.Fatalf("explicit remote base: %v", err)
	}
	if got := mustGit(t, result.Path, "merge-base", "--is-ancestor", "HEAD", remoteHead); got != "" {
		t.Fatalf("promoted head is outside the remote tip: %s", got)
	}
}

func TestReferenceRefreshAndPromotionPreserveWork(t *testing.T) {
	s, source, remote := referenceFixture(t)
	ref := s.References[0]
	if len(s.Repositories) != 0 || currentBranch(ref.Path) != "" || ref.State != "" || len(ref.Dependencies) != 0 {
		t.Fatalf("reference = %+v", s)
	}
	tip := advanceRemote(t, remote, "next.txt")
	s, err := RefreshSession(s.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.References[0].HeadRevision != tip {
		t.Fatalf("reference did not advance: %+v", s.References[0])
	}
	writeFile(t, filepath.Join(ref.Path, "README.md"), "local edit\n")
	writeFile(t, filepath.Join(ref.Path, "untracked.txt"), "untracked\n")
	next := advanceRemote(t, remote, "other.txt")
	s, err = RefreshSession(s.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.References[0].HeadRevision == next || !s.References[0].Dirty || s.References[0].RefreshResult != "local-work" {
		t.Fatalf("dirty reference advanced: %+v", s.References[0])
	}
	for _, force := range []bool{false, true} {
		if _, _, err := RemoveSession(s.ID, force, true); err == nil {
			t.Fatal("removed dirty reference")
		}
	}
	if _, err := Remove(ref.Path, true, true); err == nil {
		t.Fatal("direct remove discarded dirty reference")
	}
	s, result, err := AddRepository(s.ID, source, "task", "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(s.References) != 0 || len(s.Repositories) != 1 || result.Path != ref.Path || currentBranch(result.Path) != "task" || mustGit(t, result.Path, "rev-parse", "HEAD") != tip {
		t.Fatalf("promotion = %+v, %+v", s, result)
	}
	for name, want := range map[string]string{"README.md": "local edit\n", "untracked.txt": "untracked\n"} {
		got, err := os.ReadFile(filepath.Join(result.Path, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s=%q %v", name, got, err)
		}
	}
}

func TestReferenceRefreshAndCleanupAcceptIgnoredOutput(t *testing.T) {
	s, source, remote := referenceFixture(t)
	ref := s.References[0]
	ignore := filepath.Join(t.TempDir(), "ignore")
	writeFile(t, ignore, ".next/\n*.tsbuildinfo\n.terraform.lock.hcl\n")
	mustGit(t, source, "config", "core.excludesFile", ignore)
	for _, name := range []string{"web/.next/output", "pkg/foo.tsbuildinfo", "terraform/.terraform.lock.hcl"} {
		writeTree(t, filepath.Join(ref.Path, name), "ignored data\n")
	}
	tip := advanceRemote(t, remote, "next.txt")
	s, err := RefreshSession(s.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.References[0].HeadRevision != tip || s.References[0].RefreshResult != "updated" {
		t.Fatalf("reference with ignored output did not advance: %+v", s.References[0])
	}
	if _, _, err := RemoveSession(s.ID, false, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ref.Path); !os.IsNotExist(err) {
		t.Fatalf("reference including ignored output remains: %v", err)
	}
}

func TestReferencePreservesDetachedCommitsAndHiddenFiles(t *testing.T) {
	for _, kind := range []string{"commit", "ignored", "skip-worktree", "assume-unchanged", "branch"} {
		t.Run(kind, func(t *testing.T) {
			s, _, remote := referenceFixture(t)
			ref := s.References[0]
			switch kind {
			case "commit":
				writeFile(t, filepath.Join(ref.Path, "local.txt"), "local\n")
				mustGit(t, ref.Path, "add", "local.txt")
				mustGit(t, ref.Path, "commit", "-m", "local")
			case "ignored":
				mustGit(t, ref.Path, "config", "core.excludesFile", filepath.Join(t.TempDir(), "ignore"))
				ignore := mustGit(t, ref.Path, "config", "core.excludesFile")
				writeFile(t, ignore, "secret\n")
				writeFile(t, filepath.Join(ref.Path, "secret"), "private\n")
			case "branch":
				mustGit(t, ref.Path, "checkout", "-b", "manual")
				writeFile(t, filepath.Join(ref.Path, "local.txt"), "local\n")
				mustGit(t, ref.Path, "add", "local.txt")
				mustGit(t, ref.Path, "commit", "-m", "local")
			default:
				mustGit(t, ref.Path, "update-index", "--"+kind, "README.md")
				writeFile(t, filepath.Join(ref.Path, "README.md"), "hidden\n")
			}
			head := mustGit(t, ref.Path, "rev-parse", "HEAD")
			advanceRemote(t, remote, "next.txt")
			status, err := StatusSession(s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !status.References[0].Dirty {
				t.Fatal("local reference work not diagnosed")
			}
			s, err = RefreshSession(s.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if mustGit(t, ref.Path, "rev-parse", "HEAD") != head || s.References[0].RefreshResult != "local-work" {
				t.Fatalf("local work changed: %+v", s.References[0])
			}
			if _, _, err := RemoveSession(s.ID, true, true); err == nil {
				t.Fatal("cleanup discarded local reference work")
			}
		})
	}
}

func TestReferenceArchiveRestoreAndCleanup(t *testing.T) {
	s, source, _ := referenceFixture(t)
	member, _ := setupRemoteRepo(t)
	s, _, err := AddRepository(s.ID, member, "finished", "")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(s.References[0].Path, "local"), "keep\n")
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if archived.Status != "archived" || archived.Path != SessionPath(s.ID) {
		t.Fatalf("reference environment not archived in place: status=%q path=%s", archived.Status, archived.Path)
	}
	if l := AssessLifecycle(archived, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() {
		t.Fatalf("dirty archived reference not protected: %+v", l)
	}
	s, err = RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(s.References[0].Path, "local")); err != nil || string(got) != "keep\n" {
		t.Fatalf("restored reference %q %v", got, err)
	}
	if err := os.Remove(filepath.Join(s.References[0].Path, "local")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := RemoveSession(s.ID, false, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(mustGit(t, source, "worktree", "list", "--porcelain"), s.References[0].Path) {
		t.Fatal("reference registration leaked")
	}
}

func TestReferenceRefreshRefusesRewrittenBase(t *testing.T) {
	s, source, remote := referenceFixture(t)
	advanceRemote(t, remote, "old.txt")
	s, err := RefreshSession(s.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	old := s.References[0].HeadRevision
	writeFile(t, filepath.Join(source, "replacement.txt"), "new history\n")
	mustGit(t, source, "add", "replacement.txt")
	mustGit(t, source, "commit", "-m", "replacement")
	mustGit(t, source, "push", "--force", "origin", "main")
	s, err = RefreshSession(s.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.References[0].HeadRevision != old || !strings.Contains(s.References[0].RefreshReason, "fast-forward") {
		t.Fatalf("rewritten base discarded reference: %+v", s.References[0])
	}
}

func TestDetachedStrayCleanupPreservesLocalWork(t *testing.T) {
	for _, kind := range []string{"clean", "untracked", "ignored", "commit"} {
		t.Run(kind, func(t *testing.T) {
			s, source, _ := referenceFixture(t)
			ref := s.References[0]
			s.References = nil
			if err := saveSession(s); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "untracked":
				writeFile(t, filepath.Join(ref.Path, "local"), "keep\n")
			case "ignored":
				ignore := filepath.Join(t.TempDir(), "ignore")
				writeFile(t, ignore, "local\n")
				mustGit(t, source, "config", "core.excludesFile", ignore)
				writeFile(t, filepath.Join(ref.Path, "local"), "keep\n")
			case "commit":
				writeFile(t, filepath.Join(ref.Path, "local"), "keep\n")
				mustGit(t, ref.Path, "add", "local")
				mustGit(t, ref.Path, "commit", "-m", "keep")
			}
			if kind != "clean" {
				if _, err := Remove(ref.Path, true, true); err == nil {
					t.Fatal("direct forced cleanup discarded detached stray work")
				}
			}
			_, _, err := RemoveSession(s.ID, true, true)
			if kind == "clean" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("forced cleanup discarded local detached stray work")
			}
			if got, err := os.ReadFile(filepath.Join(ref.Path, "local")); err != nil || string(got) != "keep\n" {
				t.Fatalf("stray work changed %q %v", got, err)
			}
		})
	}
}

func TestReferenceInspectionClearsResolvedLocalWork(t *testing.T) {
	s, _, _ := referenceFixture(t)
	path := filepath.Join(s.References[0].Path, "README.md")
	writeFile(t, path, "local\n")
	s, err := RefreshSession(s.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s.References[0].RefreshResult != "local-work" {
		t.Fatalf("local state=%+v", s.References[0])
	}
	writeFile(t, path, "initial\n")
	s, err = StatusSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.References[0].Dirty || s.References[0].RefreshReason != "" {
		t.Fatalf("obsolete local warning=%+v", s.References[0])
	}
}

func TestReferencePromotionAdoptsCompatibleBranches(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprint(existing), func(t *testing.T) {
			s, source, _ := referenceFixture(t)
			ref := s.References[0]
			mustGit(t, source, "checkout", "-b", "topic")
			writeFile(t, filepath.Join(source, "topic.txt"), "topic\n")
			mustGit(t, source, "add", "topic.txt")
			mustGit(t, source, "commit", "-m", "topic")
			tip := mustGit(t, source, "rev-parse", "HEAD")
			mustGit(t, source, "push", "origin", "topic")
			mustGit(t, source, "checkout", "main")
			if !existing {
				mustGit(t, source, "branch", "-D", "topic")
			}
			if existing {
				if _, _, err := AddRepository(s.ID, source, "topic", "main"); err == nil {
					t.Fatal("ordinary attach changed reference HEAD")
				}
			}
			writeFile(t, filepath.Join(ref.Path, "local.txt"), "keep\n")
			s, result, err := AddRepository(s.ID, source, "topic", "origin/topic")
			if err != nil {
				t.Fatal(err)
			}
			if len(s.References) != 0 || result.Path != ref.Path || mustGit(t, ref.Path, "rev-parse", "HEAD") != tip {
				t.Fatalf("adoption=%+v %+v", s, result)
			}
			if got, err := os.ReadFile(filepath.Join(ref.Path, "local.txt")); err != nil || string(got) != "keep\n" {
				t.Fatalf("local edit=%q %v", got, err)
			}
		})
	}
}

func TestReferencePromotionRefusesLosingDetachedCommits(t *testing.T) {
	s, source, _ := referenceFixture(t)
	ref := s.References[0]
	mustGit(t, source, "branch", "topic")
	writeFile(t, filepath.Join(ref.Path, "local.txt"), "local\n")
	mustGit(t, ref.Path, "add", "local.txt")
	mustGit(t, ref.Path, "commit", "-m", "local")
	head := mustGit(t, ref.Path, "rev-parse", "HEAD")
	if _, _, err := AddRepository(s.ID, source, "topic", ""); err == nil {
		t.Fatal("adoption discarded detached commits")
	}
	if mustGit(t, ref.Path, "rev-parse", "HEAD") != head || currentBranch(ref.Path) != "" {
		t.Fatal("failed adoption changed reference")
	}
	if _, _, err := AddRepository(s.ID, source, "keep-local", ""); err != nil {
		t.Fatal(err)
	}
}

func TestReferencePromotionPreservesIgnoredFiles(t *testing.T) {
	s, source, _ := referenceFixture(t)
	ref := s.References[0]
	ignore := filepath.Join(t.TempDir(), "ignore")
	writeFile(t, ignore, "private\n")
	mustGit(t, source, "config", "core.excludesFile", ignore)
	mustGit(t, source, "checkout", "-b", "topic")
	writeFile(t, filepath.Join(source, "private"), "tracked upstream\n")
	mustGit(t, source, "add", "--force", "private")
	mustGit(t, source, "commit", "-m", "track private")
	mustGit(t, source, "push", "origin", "topic")
	mustGit(t, source, "checkout", "main")
	writeFile(t, filepath.Join(ref.Path, "private"), "local private\n")
	if _, _, err := AddRepository(s.ID, source, "topic", "origin/topic"); err == nil {
		t.Fatal("promotion overwrote ignored local file")
	}
	got, err := os.ReadFile(filepath.Join(ref.Path, "private"))
	if err != nil || string(got) != "local private\n" {
		t.Fatalf("ignored file=%q %v", got, err)
	}
	if currentBranch(ref.Path) != "" {
		t.Fatal("failed promotion changed branch")
	}
}

func TestReferencePromotionPreservesHiddenIndexChanges(t *testing.T) {
	for _, flag := range []string{"assume-unchanged", "skip-worktree"} {
		t.Run(flag, func(t *testing.T) {
			s, source, _ := referenceFixture(t)
			ref := s.References[0]
			mustGit(t, source, "checkout", "-b", "topic")
			writeFile(t, filepath.Join(source, "README.md"), "topic\n")
			mustGit(t, source, "add", "README.md")
			mustGit(t, source, "commit", "-m", "topic")
			mustGit(t, source, "push", "origin", "topic")
			mustGit(t, source, "checkout", "main")
			mustGit(t, ref.Path, "update-index", "--"+flag, "README.md")
			writeFile(t, filepath.Join(ref.Path, "README.md"), "hidden local\n")
			if _, _, err := AddRepository(s.ID, source, "topic", "origin/topic"); err == nil {
				t.Fatal("promotion accepted hidden index changes")
			}
			got, err := os.ReadFile(filepath.Join(ref.Path, "README.md"))
			if err != nil || string(got) != "hidden local\n" {
				t.Fatalf("hidden file=%q %v", got, err)
			}
			if _, _, err := AddRepository(s.ID, source, "keep-hidden", ""); err != nil {
				t.Fatalf("same-HEAD promotion: %v", err)
			}
		})
	}
}

func TestArchivedReferenceDirectRemovalRequiresRestore(t *testing.T) {
	s, _, _ := referenceFixture(t)
	writeFile(t, filepath.Join(s.References[0].Path, "local"), "keep\n")
	archived, err := ArchiveSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := archived.References[0].Path
	if _, err := Remove(path, true, true); err == nil || !strings.Contains(err.Error(), "restore") {
		t.Fatalf("archived reference removal=%v", err)
	}
	restored, err := RestoreSession(s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(restored.References[0].Path, "local")); err != nil || string(got) != "keep\n" {
		t.Fatalf("archived reference lost local work: %q %v", got, err)
	}
}

func TestReferenceConfiguredDefaultUsesRemoteTip(t *testing.T) {
	for _, kind := range []string{"stale-local", "missing-local", "explicit-origin"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
			source, remote := setupRemoteRepo(t)
			initial := mustGit(t, source, "rev-parse", "HEAD")
			mustGit(t, source, "checkout", "-b", "develop")
			writeFile(t, filepath.Join(source, "develop.txt"), "first\n")
			mustGit(t, source, "add", "develop.txt")
			mustGit(t, source, "commit", "-m", "develop")
			mustGit(t, source, "push", "origin", "develop")
			tip := mustGit(t, source, "rev-parse", "HEAD")
			mustGit(t, source, "checkout", "main")
			base := "develop"
			if kind == "stale-local" {
				mustGit(t, source, "branch", "-f", "develop", initial)
			} else {
				mustGit(t, source, "branch", "-D", "develop")
			}
			if kind == "explicit-origin" {
				base = "origin/develop"
			}
			s, _, err := CreateSession("configured-default", "", FreshnessFetch, PublishedDeny)
			if err != nil {
				t.Fatal(err)
			}
			s, err = AddReference(s.ID, source, base)
			if err != nil {
				t.Fatal(err)
			}
			if s.References[0].HeadRevision != tip {
				t.Fatalf("created reference=%+v, want %s", s.References[0], tip)
			}
			writer := filepath.Join(t.TempDir(), "writer")
			mustGit(t, filepath.Dir(writer), "clone", remote, writer)
			mustGit(t, writer, "config", "user.email", "test@example.com")
			mustGit(t, writer, "config", "user.name", "Test")
			mustGit(t, writer, "config", "commit.gpgsign", "false")
			mustGit(t, writer, "checkout", "develop")
			writeFile(t, filepath.Join(writer, "develop.txt"), "second\n")
			mustGit(t, writer, "add", "develop.txt")
			mustGit(t, writer, "commit", "-m", "advance develop")
			mustGit(t, writer, "push", "origin", "develop")
			next := mustGit(t, writer, "rev-parse", "HEAD")
			s, err = RefreshSession(s.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if s.References[0].HeadRevision != next {
				t.Fatalf("refreshed reference=%+v, want %s", s.References[0], next)
			}
			if mustGit(t, source, "rev-parse", "main") != initial {
				t.Fatal("reference changed primary default branch")
			}
			mustGit(t, source, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "unavailable.git"))
			s, err = RefreshSession(s.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if s.References[0].HeadRevision != next || !s.References[0].Stale {
				t.Fatalf("offline reference=%+v", s.References[0])
			}
		})
	}
}

func TestReferenceConfiguredDefaultFallsBackToLocalBranch(t *testing.T) {
	t.Setenv("XWING_HOME", filepath.Join(t.TempDir(), "xwing"))
	source, _ := setupRemoteRepo(t)
	mustGit(t, source, "checkout", "-b", "develop")
	writeFile(t, filepath.Join(source, "develop.txt"), "local\n")
	mustGit(t, source, "add", "develop.txt")
	mustGit(t, source, "commit", "-m", "local develop")
	tip := mustGit(t, source, "rev-parse", "HEAD")
	mustGit(t, source, "checkout", "main")
	mustGit(t, source, "remote", "remove", "origin")
	s, _, err := CreateSession("offline-default", "", FreshnessFetch, PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	s, err = AddReference(s.ID, source, "develop")
	if err != nil {
		t.Fatal(err)
	}
	if s.References[0].HeadRevision != tip || !s.References[0].Stale {
		t.Fatalf("offline reference=%+v", s.References[0])
	}
}

func TestReferenceRemovalAfterManualBranchSwitch(t *testing.T) {
	for _, mode := range []string{"remove", "session", "delete"} {
		for _, state := range []string{"merged", "unmerged", "local-only", "dirty"} {
			t.Run(mode+"/"+state, func(t *testing.T) {
				s, source, _ := referenceFixture(t)
				ref := s.References[0]
				mustGit(t, ref.Path, "checkout", "-b", "manual")
				writeFile(t, filepath.Join(ref.Path, "manual.txt"), "keep\n")
				mustGit(t, ref.Path, "add", "manual.txt")
				mustGit(t, ref.Path, "commit", "-m", "manual")
				head := mustGit(t, ref.Path, "rev-parse", "HEAD")
				if state != "unmerged" {
					mustGit(t, source, "merge", "--ff-only", "manual")
					if state != "local-only" {
						mustGit(t, source, "push", "origin", "main")
					}
				}
				if state == "dirty" {
					writeFile(t, filepath.Join(ref.Path, "manual.txt"), "unsaved\n")
				}
				var err error
				switch mode {
				case "remove":
					_, err = Remove(ref.Path, true, true)
				case "session":
					_, _, err = RemoveSession(s.ID, true, true)
				case "delete":
					_, err = DeleteSession(s.ID, s.ID, false)
				}
				if state == "merged" {
					if err != nil {
						t.Fatal(err)
					}
					if _, err := os.Stat(ref.Path); !os.IsNotExist(err) {
						t.Fatalf("worktree remains: %v", err)
					}
					if got := mustGit(t, source, "rev-parse", "manual"); got != head {
						t.Fatalf("branch changed: %s", got)
					}
				} else {
					if err == nil {
						t.Fatal("removed work that is not safely merged and clean")
					}
					if got := mustGit(t, ref.Path, "rev-parse", "HEAD"); got != head {
						t.Fatalf("HEAD changed: %s", got)
					}
				}
			})
		}
	}
}
