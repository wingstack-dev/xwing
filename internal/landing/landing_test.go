package landing

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

type fixture struct {
	root, source, candidate, remote, before, after string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	f := fixture{root: t.TempDir()}
	f.source, f.candidate, f.remote = filepath.Join(f.root, "source"), filepath.Join(f.root, "candidate"), filepath.Join(f.root, "remote.git")
	gitTest(t, f.root, "init", "--bare", f.remote)
	gitTest(t, f.root, "init", "-b", "main", f.source)
	gitTest(t, f.source, "config", "user.name", "fixture")
	gitTest(t, f.source, "config", "user.email", "fixture@example.invalid")
	gitTest(t, f.source, "config", "commit.gpgsign", "false")
	gitTest(t, f.source, "config", "core.hooksPath", filepath.Join(f.root, "hooks"))
	write(t, filepath.Join(f.source, "file"), "before\n", 0o600)
	gitTest(t, f.source, "add", "file")
	gitTest(t, f.source, "commit", "-m", "initial")
	f.before = gitTest(t, f.source, "rev-parse", "HEAD")
	gitTest(t, f.source, "remote", "add", "origin", f.remote)
	gitTest(t, f.source, "push", "origin", "main")
	gitTest(t, f.source, "worktree", "add", "-b", "candidate", f.candidate)
	write(t, filepath.Join(f.candidate, "file"), "after\n", 0o600)
	gitTest(t, f.candidate, "commit", "-am", "candidate")
	f.after = gitTest(t, f.candidate, "rev-parse", "HEAD")
	return f
}

func (f fixture) request() Request {
	return Request{Source: f.source, Candidate: f.candidate, Branch: "main", CandidateBranch: "candidate", ExpectedTarget: f.before, Verify: func(context.Context) error { return nil }}
}

func gitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := gitenv.CommandContext(context.Background(), dir, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func TestRunFastForwardsVerifiedCommit(t *testing.T) {
	for _, push := range []bool{false, true} {
		t.Run(map[bool]string{false: "local", true: "push"}[push], func(t *testing.T) {
			f := newFixture(t)
			req := f.request()
			req.Push = push
			calls := 0
			req.Verify = func(context.Context) error { calls++; return nil }
			got, err := Run(context.Background(), req)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Verified || !got.Merged || got.Pushed != push || calls != 1 || got.Before != f.before || got.CandidateCommit != f.after {
				t.Fatalf("result = %+v, verify calls = %d", got, calls)
			}
			if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != f.after {
				t.Fatalf("local HEAD = %s", head)
			}
			want := f.before
			if push {
				want = f.after
			}
			if head := gitTest(t, f.remote, "rev-parse", "refs/heads/main"); head != want {
				t.Fatalf("remote HEAD = %s, want %s", head, want)
			}
		})
	}
}

func TestRunRejectsUnsafePreconditionsBeforeVerification(t *testing.T) {
	cases := map[string]func(*testing.T, fixture, *Request){
		"dirty source": func(t *testing.T, f fixture, _ *Request) { write(t, filepath.Join(f.source, "file"), "dirty", 0o600) },
		"untracked candidate": func(t *testing.T, f fixture, _ *Request) {
			write(t, filepath.Join(f.candidate, "untracked"), "local", 0o600)
		},
		"diverged": func(t *testing.T, f fixture, r *Request) {
			write(t, filepath.Join(f.source, "other"), "other", 0o600)
			gitTest(t, f.source, "add", "other")
			gitTest(t, f.source, "commit", "-m", "diverge")
			r.ExpectedTarget = gitTest(t, f.source, "rev-parse", "HEAD")
		},
		"stale policy head":  func(_ *testing.T, _ fixture, r *Request) { r.ExpectedTarget = "not-the-head" },
		"source branch":      func(_ *testing.T, _ fixture, r *Request) { r.Branch = "other" },
		"candidate branch":   func(_ *testing.T, _ fixture, r *Request) { r.CandidateBranch = "other" },
		"same checkout":      func(_ *testing.T, f fixture, r *Request) { r.Candidate = f.source; r.CandidateBranch = "main" },
		"foreign repository": func(t *testing.T, _ fixture, r *Request) { other := newFixture(t); r.Candidate = other.candidate },
		"detached candidate": func(t *testing.T, f fixture, _ *Request) { gitTest(t, f.candidate, "switch", "--detach") },
		"unfinished cherry-pick": func(t *testing.T, f fixture, _ *Request) {
			marker := gitTest(t, f.candidate, "rev-parse", "--path-format=absolute", "--git-path", "CHERRY_PICK_HEAD")
			write(t, marker, f.before, 0o600)
		},
	}
	for name, prepare := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			req := f.request()
			prepare(t, f, &req)
			before := gitTest(t, f.source, "rev-parse", "HEAD")
			req.Verify = func(context.Context) error { t.Error("verification ran with unsafe preconditions"); return nil }
			got, err := Run(context.Background(), req)
			if err == nil || got.Merged || got.Pushed {
				t.Fatalf("result=%+v err=%v", got, err)
			}
			if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != before {
				t.Fatal("source moved")
			}
		})
	}
}

func TestCandidateBehindTargetNamesTheMerge(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.source, "other"), "other", 0o600)
	gitTest(t, f.source, "add", "other")
	gitTest(t, f.source, "commit", "-m", "target moved")
	req := f.request()
	req.ExpectedTarget = gitTest(t, f.source, "rev-parse", "HEAD")
	_, err := Run(context.Background(), req)
	if err == nil || !strings.Contains(err.Error(), "merge the updated main into the candidate branch") {
		t.Fatalf("error = %v", err)
	}
}

func TestVerificationFailureLeavesTargetUnchanged(t *testing.T) {
	f := newFixture(t)
	req := f.request()
	failure := errors.New("verification failed")
	req.Verify = func(context.Context) error { return failure }
	got, err := Run(context.Background(), req)
	if !errors.Is(err, failure) || got.Verified || got.Merged {
		t.Fatalf("result=%+v err=%v", got, err)
	}
	if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != f.before {
		t.Fatal("source moved")
	}
}

func TestRunRechecksChangesDuringVerification(t *testing.T) {
	for _, which := range []string{"source commit", "candidate commit", "source branch", "candidate branch", "candidate dirty", "remote commit", "remote URL"} {
		t.Run(which, func(t *testing.T) {
			f := newFixture(t)
			req := f.request()
			req.Push = true
			req.Verify = func(context.Context) error {
				switch which {
				case "source commit":
					gitTest(t, f.source, "commit", "--allow-empty", "-m", "changed")
				case "candidate commit":
					gitTest(t, f.candidate, "commit", "--allow-empty", "-m", "changed")
				case "source branch":
					gitTest(t, f.source, "switch", "-c", "other")
				case "candidate branch":
					gitTest(t, f.candidate, "switch", "-c", "other")
				case "candidate dirty":
					write(t, filepath.Join(f.candidate, "file"), "changed", 0o600)
				case "remote commit":
					gitTest(t, f.candidate, "push", "origin", "HEAD:refs/heads/main")
				case "remote URL":
					gitTest(t, f.source, "remote", "set-url", "--push", "origin", filepath.Join(f.root, "other.git"))
				}
				return nil
			}
			got, err := Run(context.Background(), req)
			if err == nil || got.Merged || got.Pushed {
				t.Fatalf("result=%+v err=%v", got, err)
			}
			if which != "source commit" {
				if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != f.before {
					t.Fatal("source moved")
				}
			}
		})
	}
}

func TestDryRunDoesNotVerifyMergePushOrCreateLock(t *testing.T) {
	f := newFixture(t)
	req := f.request()
	req.DryRun = true
	req.Push = true
	req.Verify = func(context.Context) error { t.Fatal("dry run verified"); return nil }
	got, err := Run(context.Background(), req)
	if err != nil || got.Verified || got.Merged || got.Pushed || got.CandidateCommit != f.after {
		t.Fatalf("result=%+v err=%v", got, err)
	}
	if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != f.before {
		t.Fatal("source moved")
	}
	if head := gitTest(t, f.remote, "rev-parse", "refs/heads/main"); head != f.before {
		t.Fatal("remote moved")
	}
	if _, err := os.Stat(filepath.Join(f.source, ".git", "xwing-landing.lock")); !os.IsNotExist(err) {
		t.Fatalf("dry run created lock: %v", err)
	}
}

func TestPushFailureRetainsCompletedFastForward(t *testing.T) {
	f := newFixture(t)
	req := f.request()
	req.Push = true
	write(t, filepath.Join(f.remote, "hooks", "pre-receive"), "#!/bin/sh\nexit 1\n", 0o700)
	got, err := Run(context.Background(), req)
	if err == nil || !got.Verified || !got.Merged || got.Pushed {
		t.Fatalf("result=%+v err=%v", got, err)
	}
	if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != f.after {
		t.Fatal("local fast-forward rolled back")
	}
	if head := gitTest(t, f.remote, "rev-parse", "refs/heads/main"); head != f.before {
		t.Fatal("remote changed despite refusal")
	}
}

func TestPushCanRetryAfterCompletedLocalFastForward(t *testing.T) {
	f := newFixture(t)
	hooks := filepath.Join(f.root, "hooks")
	if err := os.Mkdir(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	hook := filepath.Join(hooks, "pre-push")
	write(t, hook, "#!/bin/sh\nexit 1\n", 0o700)
	req := f.request()
	req.Push = true
	calls := 0
	req.Verify = func(context.Context) error { calls++; return nil }
	got, err := Run(context.Background(), req)
	if err == nil || !got.Merged || got.Pushed {
		t.Fatalf("first attempt=%+v err=%v", got, err)
	}
	if err := os.Remove(hook); err != nil {
		t.Fatal(err)
	}
	req.ExpectedTarget = f.after
	got, err = Run(context.Background(), req)
	if err != nil || !got.Verified || !got.Merged || !got.Pushed || calls != 2 {
		t.Fatalf("retry=%+v err=%v verification calls=%d", got, err, calls)
	}
	if head := gitTest(t, f.remote, "rev-parse", "refs/heads/main"); head != f.after {
		t.Fatal("retry did not publish the verified commit")
	}
}

func TestPushRejectsRemoteAheadOrDivergedBeforeVerification(t *testing.T) {
	for _, diverged := range []bool{false, true} {
		t.Run(map[bool]string{false: "ahead", true: "diverged"}[diverged], func(t *testing.T) {
			f := newFixture(t)
			gitTest(t, f.candidate, "push", "origin", "HEAD:refs/heads/main")
			req := f.request()
			req.Push = true
			if diverged {
				gitTest(t, f.source, "commit", "--allow-empty", "-m", "local-only")
				req.ExpectedTarget = gitTest(t, f.source, "rev-parse", "HEAD")
				gitTest(t, f.candidate, "merge", "--no-edit", "main")
			}
			req.Verify = func(context.Context) error {
				t.Error("verification ran before rejecting remote history")
				return nil
			}
			got, err := Run(context.Background(), req)
			if err == nil || !strings.Contains(err.Error(), "known ancestor") || got.Merged || got.Pushed {
				t.Fatalf("result=%+v err=%v", got, err)
			}
			if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != req.ExpectedTarget {
				t.Fatal("source moved after remote refusal")
			}
		})
	}
}

func TestPushRefusesUnknownRemoteCommitWithoutFetching(t *testing.T) {
	f := newFixture(t)
	tree := gitTest(t, f.remote, "rev-parse", "main^{tree}")
	remoteCommit := gitTest(t, f.remote, "-c", "user.name=remote", "-c", "user.email=remote@example.invalid", "commit-tree", tree, "-p", f.before, "-m", "remote-only")
	gitTest(t, f.remote, "update-ref", "refs/heads/main", remoteCommit, f.before)
	req := f.request()
	req.Push = true
	req.Verify = func(context.Context) error {
		t.Error("verification ran with unknown remote history")
		return nil
	}
	if got, err := Run(context.Background(), req); err == nil || got.Merged {
		t.Fatalf("result=%+v err=%v", got, err)
	}
	if _, err := git(context.Background(), f.source, "cat-file", "-e", remoteCommit); err == nil {
		t.Fatal("landing fetched unknown remote history")
	}
}

func TestCooperatingLandingsAreSerialized(t *testing.T) {
	f := newFixture(t)
	req := f.request()
	req.Verify = func(ctx context.Context) error {
		got, err := Run(ctx, f.request())
		if err == nil || !strings.Contains(err.Error(), "lock") || got.Merged {
			t.Fatalf("overlapping landing=%+v err=%v", got, err)
		}
		return nil
	}
	if _, err := Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	req = f.request()
	req.ExpectedTarget = f.after
	if _, err := Run(context.Background(), req); err != nil {
		t.Fatalf("lock not released: %v", err)
	}
}

func TestPushUsesOriginPushDestinationAndDoesNotFollowTags(t *testing.T) {
	f := newFixture(t)
	destination := filepath.Join(f.root, "push.git")
	gitTest(t, f.root, "init", "--bare", destination)
	gitTest(t, f.source, "push", destination, "main")
	gitTest(t, f.source, "remote", "set-url", "--push", "origin", destination)
	gitTest(t, f.source, "config", "push.followTags", "true")
	gitTest(t, f.candidate, "tag", "-a", "unpublished", "-m", "not part of landing")
	req := f.request()
	req.Push = true
	if _, err := Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if head := gitTest(t, destination, "rev-parse", "refs/heads/main"); head != f.after {
		t.Fatal("push destination did not advance")
	}
	if head := gitTest(t, f.remote, "rev-parse", "refs/heads/main"); head != f.before {
		t.Fatal("fetch destination was pushed")
	}
	if tags := gitTest(t, destination, "tag"); tags != "" {
		t.Fatalf("unrequested tags published: %s", tags)
	}
}

func TestLandingHonorsHooksButDryRunDoesNotRunThem(t *testing.T) {
	f := newFixture(t)
	hooks := filepath.Join(f.root, "hooks")
	if err := os.Mkdir(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(f.root, "hook-ran")
	for _, name := range []string{"post-merge", "pre-push", "fsmonitor"} {
		write(t, filepath.Join(hooks, name), fmt.Sprintf("#!/bin/sh\nprintf '%s\\n' >> '%s'\n", name, marker), 0o700)
	}
	gitTest(t, f.source, "config", "core.fsmonitor", filepath.Join(hooks, "fsmonitor"))
	req := f.request()
	req.Push, req.DryRun = true, true
	if _, err := Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("dry run executed a hook: %v", err)
	}
	req.DryRun = false
	if _, err := Run(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "post-merge\npre-push\n" {
		t.Fatalf("hooks = %q", body)
	}
}

func TestPostMergeChangesPreventPush(t *testing.T) {
	f := newFixture(t)
	hooks := filepath.Join(f.root, "hooks")
	if err := os.Mkdir(hooks, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(hooks, "post-merge"), "#!/bin/sh\nprintf 'hook edit\\n' > file\n", 0o700)
	req := f.request()
	req.Push = true
	got, err := Run(context.Background(), req)
	if err == nil || !got.Merged || got.Pushed {
		t.Fatalf("result=%+v err=%v", got, err)
	}
	if head := gitTest(t, f.remote, "rev-parse", "refs/heads/main"); head != f.before {
		t.Fatal("pushed after hook changed source")
	}
}

func TestLandingPreservesIgnoredSourceFiles(t *testing.T) {
	f := newFixture(t)
	write(t, filepath.Join(f.source, ".git", "info", "exclude"), "local-config\n", 0o600)
	write(t, filepath.Join(f.source, "local-config"), "valuable local data\n", 0o600)
	write(t, filepath.Join(f.candidate, "local-config"), "candidate replacement\n", 0o600)
	gitTest(t, f.candidate, "add", "-f", "local-config")
	gitTest(t, f.candidate, "commit", "-m", "track local config")
	req := f.request()
	req.Push = true
	result, err := Run(context.Background(), req)
	if err == nil || result.Merged || result.Pushed {
		t.Fatalf("ignored-file collision result=%+v err=%v", result, err)
	}
	if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != f.before {
		t.Fatal("source advanced over ignored data")
	}
	if head := gitTest(t, f.remote, "rev-parse", "refs/heads/main"); head != f.before {
		t.Fatal("collision was pushed")
	}
	if data, err := os.ReadFile(filepath.Join(f.source, "local-config")); err != nil || string(data) != "valuable local data\n" {
		t.Fatalf("ignored data changed: %q %v", data, err)
	}
}

func TestLandingRejectsTrackedFilesHiddenFromStatus(t *testing.T) {
	for _, flag := range []string{"--assume-unchanged", "--skip-worktree"} {
		for _, target := range []string{"source", "candidate"} {
			t.Run(flag+"/"+target, func(t *testing.T) {
				f := newFixture(t)
				path := f.source
				if target == "candidate" {
					path = f.candidate
				}
				gitTest(t, path, "update-index", flag, "file")
				write(t, filepath.Join(path, "file"), "uncommitted hidden change\n", 0o600)
				req := f.request()
				req.Verify = func(context.Context) error { t.Error("verification ran against a hidden local change"); return nil }
				result, err := Run(context.Background(), req)
				if err == nil || result.Verified || result.Merged {
					t.Fatalf("hidden tracked change result=%+v err=%v", result, err)
				}
				if head := gitTest(t, f.source, "rev-parse", "HEAD"); head != f.before {
					t.Fatal("source moved")
				}
				if data, err := os.ReadFile(filepath.Join(path, "file")); err != nil || string(data) != "uncommitted hidden change\n" {
					t.Fatalf("hidden data changed: %q %v", data, err)
				}
			})
		}
	}
}
