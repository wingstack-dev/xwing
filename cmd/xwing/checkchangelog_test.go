package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestCheckChangelogGate(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash not on PATH")
	}
	script, err := os.ReadFile(filepath.Join("..", "..", "bin", "check-changelog.sh"))
	if err != nil {
		t.Skipf("check-changelog.sh not found: %v", err)
	}

	cases := []struct {
		name     string
		mutate   func(t *testing.T, repo *gateRepo)
		wantFail bool
	}{
		{
			name:     "no changes passes",
			mutate:   func(t *testing.T, repo *gateRepo) {},
			wantFail: false,
		},
		{
			name: "covered cmd change without entry fails",
			mutate: func(t *testing.T, repo *gateRepo) {
				repo.write("cmd/xwing/foo.go", "package main\n\nvar foo = 2\n")
			},
			wantFail: true,
		},
		{
			name: "covered env change without entry fails",
			mutate: func(t *testing.T, repo *gateRepo) {
				repo.write("internal/env/env.go", "package env\n\nvar x = 2\n")
			},
			wantFail: true,
		},
		{
			name: "covered change with entry passes",
			mutate: func(t *testing.T, repo *gateRepo) {
				repo.write("cmd/xwing/foo.go", "package main\n\nvar foo = 2\n")
				repo.appendUnreleased("- **cli:** foo now defaults to 2.")
			},
			wantFail: false,
		},
		{
			name: "brand-new untracked covered file fails",
			mutate: func(t *testing.T, repo *gateRepo) {
				repo.write("cmd/xwing/brandnew.go", "package main\n\nvar brandNew = 1\n")
			},
			wantFail: true,
		},
		{
			name: "brand-new untracked covered file with entry passes",
			mutate: func(t *testing.T, repo *gateRepo) {
				repo.write("cmd/xwing/brandnew.go", "package main\n\nvar brandNew = 1\n")
				repo.appendUnreleased("- **cli:** added brandnew.")
			},
			wantFail: false,
		},
		{
			name: "docs-only change passes",
			mutate: func(t *testing.T, repo *gateRepo) {
				repo.write("docs/notes.md", "some docs\n")
			},
			wantFail: false,
		},
		{
			name: "test-file change passes",
			mutate: func(t *testing.T, repo *gateRepo) {
				repo.write("cmd/xwing/foo_test.go", "package main\n")
			},
			wantFail: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repo := newGateRepo(t, script)
			tc.mutate(t, repo)
			err := repo.runGate()
			if tc.wantFail && err == nil {
				t.Fatal("expected the gate to fail, but it passed")
			}
			if !tc.wantFail && err != nil {
				t.Fatalf("expected the gate to pass, but it failed: %v", err)
			}
		})
	}
}

type gateRepo struct {
	t    *testing.T
	dir  string
	base string
}

func newGateRepo(t *testing.T, script []byte) *gateRepo {
	t.Helper()
	r := &gateRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q")
	r.write("bin/check-changelog.sh", string(script))
	if err := os.Chmod(filepath.Join(r.dir, "bin", "check-changelog.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.write("CHANGELOG.md", "# Changelog\n\n## [Unreleased]\n")
	r.write("cmd/xwing/foo.go", "package main\n\nvar foo = 1\n")
	// hack: tracked so a mutation is a modification, which git diff HEAD reports, not an
	// untracked add, which it does not.
	r.write("internal/env/env.go", "package env\n\nvar x = 1\n")
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "base")
	r.base = trimNLstr(r.git("rev-parse", "HEAD"))
	return r
}

func (r *gateRepo) git(args ...string) string {
	r.t.Helper()
	base := []string{
		"-C", r.dir,
		"-c", "user.name=t", "-c", "user.email=t@t",
		"-c", "commit.gpgsign=false",
	}
	cmd := exec.Command("git", append(base, args...)...)
	cmd.Env = gitenv.Environ()
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func (r *gateRepo) write(rel, content string) {
	r.t.Helper()
	p := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *gateRepo) appendUnreleased(line string) {
	r.t.Helper()
	p := filepath.Join(r.dir, "CHANGELOG.md")
	data, err := os.ReadFile(p)
	if err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, append(data, []byte(line+"\n")...), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

// BASE_REF pins the base so the uncommitted tree is compared -- the pre-commit
// shape.
func (r *gateRepo) runGate() error {
	cmd := exec.Command("bash", filepath.Join(r.dir, "bin", "check-changelog.sh"))
	cmd.Dir = r.dir
	cmd.Env = append(gitenv.Environ(), "BASE_REF="+r.base)
	return cmd.Run()
}

func trimNLstr(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '\n' || s[len(s)-1] == '\r') {
		s = s[:len(s)-1]
	}
	return s
}
