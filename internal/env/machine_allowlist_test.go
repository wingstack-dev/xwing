package env

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func useMachineConfig(t *testing.T, body string) {
	t.Helper()
	cfg := filepath.Join(t.TempDir(), "config.yaml")
	writeFile(t, cfg, body)
	t.Setenv("XWING_CONFIG", cfg)
}

func TestDeletionDiscardsMachineAllowlistedIgnoredDirectories(t *testing.T) {
	cases := map[string]struct {
		ignore string
		files  map[string]string
	}{
		"under a wholly ignored parent": {
			ignore: ".weave/\n.t3/\n",
			files:  map[string]string{".weave/caches/a.json": "{}\n", ".t3/caches/codex.json": "{}\n"},
		},
		"ignored directly": {
			ignore: ".weave/caches\n.t3/caches/\n",
			files:  map[string]string{".weave/caches/a.json": "{}\n", ".t3/caches/deep/codex.json": "{}\n"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			useMachineConfig(t, "maintenance:\n  disposable_ignored: [.weave/caches, ./.t3/caches/]\n")
			s := ignoredDataFixture(t, "allowlisted", tc.ignore, nil, tc.files)
			s = archiveFullTreeForTest(t, s.ID)
			if l := AssessLifecycle(s, time.Now().Add(AutoDeleteAfter+time.Hour)); !l.Eligible() {
				t.Fatalf("lifecycle = %+v, want deletion eligible", l)
			}
			if report, err := DeleteSession("id:"+s.ID, s.ID, false); err != nil || !report.Deleted {
				t.Fatalf("delete = %+v %v", report, err)
			}
		})
	}
}

func TestDeletionKeepsWhatTheMachineAllowlistDoesNotCover(t *testing.T) {
	allowlist := "maintenance:\n  disposable_ignored: [.t3/caches]\n"
	cases := map[string]struct {
		ignore  string
		tracked map[string]string
		files   map[string]string
		machine string
		kept    string
		prepare func(t *testing.T, worktree string)
	}{
		"no allowlist": {
			ignore: ".t3/\n",
			files:  map[string]string{".t3/caches/a.json": "{}\n"},
			kept:   ".t3/caches/a.json",
		},
		"unlisted sibling of an allowlisted cache": {
			ignore:  ".t3/\n",
			files:   map[string]string{".t3/caches/a.json": "{}\n", ".t3/userdata/secrets/key": "secret\n"},
			machine: allowlist,
			kept:    ".t3/userdata/secrets/key",
		},
		"allowlisted cache that is not ignored": {
			files:   map[string]string{".t3/caches/a.json": "{}\n"},
			machine: allowlist,
			kept:    ".t3/caches/a.json",
		},
		"allowlisted cache holding a file tracked under another letter case": {
			ignore:  ".t3/\n",
			tracked: map[string]string{".t3/Caches/keep.json": "authored\n"},
			files:   map[string]string{".t3/caches/a.json": "{}\n"},
			machine: allowlist,
			kept:    ".t3/caches/a.json",
		},
		"allowlisted cache holding a symlink": {
			ignore:  ".t3/\n",
			files:   map[string]string{".t3/caches/a.json": "{}\n"},
			machine: allowlist,
			kept:    ".t3/caches/a.json",
			prepare: func(t *testing.T, worktree string) {
				if err := os.Symlink(filepath.Join(worktree, ".gitignore"), filepath.Join(worktree, ".t3", "caches", "link")); err != nil {
					t.Fatal(err)
				}
			},
		},
		"allowlisted cache holding a repository": {
			ignore:  ".t3/\n",
			machine: allowlist,
			kept:    ".t3/caches/tool/work.txt",
			prepare: func(t *testing.T, worktree string) {
				nestedRepository(t, filepath.Join(worktree, ".t3", "caches", "tool"))
			},
		},
		"allowlisted cache holding a bare repository": {
			ignore:  ".t3/\n",
			machine: allowlist,
			kept:    ".t3/caches/tool/HEAD",
			prepare: func(t *testing.T, worktree string) {
				mustGit(t, worktree, "clone", "-q", "--bare", worktree, filepath.Join(worktree, ".t3", "caches", "tool"))
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if tc.machine != "" {
				useMachineConfig(t, tc.machine)
			}
			s := ignoredDataFixture(t, "kept", tc.ignore, tc.tracked, tc.files)
			if tc.prepare != nil {
				tc.prepare(t, s.Repositories[0].Path)
			}
			if tc.ignore == "" {
				// Untracked data keeps the archive dirty; deletion must still refuse.
				if err := archiveDisposableFiles(s.Repositories[0]); err != nil {
					t.Fatalf("an untracked cache is not ignored data: %v", err)
				}
			}
			s = archiveFullTreeForTest(t, s.ID)
			if l := AssessLifecycle(s, time.Now().Add(AutoDeleteAfter+time.Hour)); l.Eligible() {
				t.Fatalf("lifecycle = %+v, want deletion blocked", l)
			}
			if report, err := DeleteSession("id:"+s.ID, s.ID, false); err == nil || report.Deleted {
				t.Fatalf("delete = %+v %v, want refusal", report, err)
			}
			if _, err := os.Stat(filepath.Join(s.Repositories[0].Path, tc.kept)); err != nil {
				t.Fatalf("%s lost: %v", tc.kept, err)
			}
		})
	}
}
