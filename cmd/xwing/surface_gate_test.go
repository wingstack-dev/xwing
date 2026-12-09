package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

const baseEnvSnapshot = "# environment variables (os.Getenv XWING_*)\n\n" +
	"XWING_HOME\n" +
	"XWING_SOURCE_DIR\n"

const baseCLISnapshot = "# top-level commands\n\nenv\nupdate\n"

func TestCheckSurfaceClassification(t *testing.T) {
	requireTools(t)
	script := readScript(t, "check-surface.sh")

	cases := []struct {
		name     string
		mutate   func(t *testing.T, r *surfaceRepo)
		wantFail bool
	}{
		{
			name: "added env var with changelog entry passes",
			mutate: func(t *testing.T, r *surfaceRepo) {
				r.write(".apisnapshot/env.txt", baseEnvSnapshot+"XWING_STATE_DIR\n")
				r.appendUnreleased("- **env:** add XWING_STATE_DIR override.")
			},
			wantFail: false,
		},
		{
			name: "added env var without changelog entry fails",
			mutate: func(t *testing.T, r *surfaceRepo) {
				r.write(".apisnapshot/env.txt", baseEnvSnapshot+"XWING_STATE_DIR\n")
			},
			wantFail: true,
		},
		{
			name: "removed env var without breaking marker fails",
			mutate: func(t *testing.T, r *surfaceRepo) {
				r.write(".apisnapshot/env.txt",
					"# environment variables (os.Getenv XWING_*)\n\nXWING_SOURCE_DIR\n")
				r.appendUnreleased("- **env:** drop XWING_HOME.")
			},
			wantFail: true,
		},
		{
			name: "removed env var with breaking marker and migration passes",
			mutate: func(t *testing.T, r *surfaceRepo) {
				r.write(".apisnapshot/env.txt",
					"# environment variables (os.Getenv XWING_*)\n\nXWING_SOURCE_DIR\n")
				r.appendUnreleased("- **env:** (Breaking) drop XWING_HOME. See [migration](docs/migrations/env-home.md).")
				r.write("docs/migrations/env-home.md", "# env: drop XWING_HOME\n\n## XWING_HOME\n")
			},
			wantFail: false,
		},
		{
			name: "removed env var with the marker only in prose fails",
			mutate: func(t *testing.T, r *surfaceRepo) {
				r.write(".apisnapshot/env.txt",
					"# environment variables (os.Getenv XWING_*)\n\nXWING_SOURCE_DIR\n")
				r.appendUnreleased("- **env:** drop XWING_HOME. See [migration](docs/migrations/env-home.md).")
				r.appendUnreleased("Breaking changes carry an inline (Breaking) marker; see VERSIONING.md.")
				r.write("docs/migrations/env-home.md", "# env: drop XWING_HOME\n\n## XWING_HOME\n")
			},
			wantFail: true,
		},
		{
			name: "renamed command without breaking marker fails",
			mutate: func(t *testing.T, r *surfaceRepo) {
				r.write(".apisnapshot/cli.txt", "# top-level commands\n\nspace\nupdate\n")
				r.appendUnreleased("- **cli:** rename env to space.")
			},
			wantFail: true,
		},
		{
			name: "unchanged surface passes with no entry",
			mutate: func(t *testing.T, r *surfaceRepo) {
				r.write("cmd/xwing/foo.go", "package main\n\nvar foo = 1\n")
			},
			wantFail: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newSurfaceRepo(t, script, false)
			tc.mutate(t, r)
			err := r.runGate()
			if tc.wantFail && err == nil {
				t.Fatal("expected the gate to fail, but it passed")
			}
			if !tc.wantFail && err != nil {
				t.Fatalf("expected the gate to pass, but it failed: %v", err)
			}
		})
	}
}

// The synthetic repo ships a trivial cmd/surface with fixed output so the freshness
// check runs hermetically.
func TestCheckSurfaceFreshness(t *testing.T) {
	requireTools(t)
	script := readScript(t, "check-surface.sh")

	t.Run("matching snapshot passes", func(t *testing.T) {
		r := newSurfaceRepo(t, script, true)
		r.write(".apisnapshot/env.txt", "XWING_HOME\n")
		r.write(".apisnapshot/cli.txt", "env\n")
		if err := r.runGate(); err != nil {
			t.Fatalf("expected pass, got: %v", err)
		}
	})

	t.Run("stale snapshot fails", func(t *testing.T) {
		r := newSurfaceRepo(t, script, true)
		r.write(".apisnapshot/env.txt", "XWING_OTHER\n") // safety: generator emits "XWING_HOME"
		r.write(".apisnapshot/cli.txt", "env\n")
		if err := r.runGate(); err == nil {
			t.Fatal("expected a stale snapshot to fail the gate")
		}
	})
}

// TestGateScriptsNameATempDirTemplate reads source rather than behavior because
// GNU mktemp honors $TMPDIR for the bare form too, so nothing observable on
// Linux separates the two spellings. BSD mktemp is where they differ.
func TestGateScriptsNameATempDirTemplate(t *testing.T) {
	scripts, err := filepath.Glob(filepath.Join("..", "..", "bin", "*.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if len(scripts) == 0 {
		t.Skip("no scripts under bin/")
	}
	for _, path := range scripts {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			code := strings.TrimSpace(line)
			if strings.HasPrefix(code, "#") {
				continue
			}
			if !strings.Contains(code, "mktemp -d") || strings.Contains(code, "TMPDIR") {
				continue
			}
			t.Errorf("%s:%d calls `mktemp -d` with no ${TMPDIR:-/tmp} template, and BSD mktemp does not "+
				"default to $TMPDIR, so a sandbox that allows only $TMPDIR refuses the write: %s",
				path, i+1, code)
		}
	}
}

func TestSurfaceGateFailureCarriesTheScriptOutput(t *testing.T) {
	requireTools(t)
	r := newSurfaceRepo(t, []byte("#!/usr/bin/env bash\necho 'the reason the gate refused' >&2\nexit 1\n"), false)

	err := r.runGate()
	if err == nil {
		t.Fatal("a script that exits 1 passed the gate")
	}
	if !strings.Contains(err.Error(), "the reason the gate refused") {
		t.Errorf("the gate failure hid the script's own message: %v", err)
	}
}

type surfaceRepo struct {
	t    *testing.T
	dir  string
	base string
}

// withGen also ships a trivial cmd/surface module so the freshness step runs.
func newSurfaceRepo(t *testing.T, script []byte, withGen bool) *surfaceRepo {
	t.Helper()
	r := &surfaceRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q")
	r.write("bin/check-surface.sh", string(script))
	if err := os.Chmod(filepath.Join(r.dir, "bin", "check-surface.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.write("CHANGELOG.md", "# Changelog\n\n## [Unreleased]\n")
	if withGen {
		// safety: the committed base must equal what the fake generator emits or every run reads as
		// drift.
		r.write(".apisnapshot/env.txt", "XWING_HOME\n")
		r.write(".apisnapshot/cli.txt", "env\n")
		r.write("go.mod", "module surfacefake\n\ngo 1.21\n")
		r.write("cmd/surface/main.go", fakeGenerator)
	} else {
		r.write(".apisnapshot/env.txt", baseEnvSnapshot)
		r.write(".apisnapshot/cli.txt", baseCLISnapshot)
	}
	r.git("add", "-A")
	r.git("commit", "-q", "-m", "base")
	r.base = trimNLstr(r.git("rev-parse", "HEAD"))
	return r
}

// fakeGenerator writes a fixed snapshot so the check has a deterministic "current
// code" to diff.
const fakeGenerator = `package main

import (
	"os"
	"path/filepath"
)

func main() {
	d := os.Args[1]
	_ = os.WriteFile(filepath.Join(d, "env.txt"), []byte("XWING_HOME\n"), 0o644)
	_ = os.WriteFile(filepath.Join(d, "cli.txt"), []byte("env\n"), 0o644)
}
`

func (r *surfaceRepo) git(args ...string) string {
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

func (r *surfaceRepo) write(rel, content string) {
	r.t.Helper()
	p := filepath.Join(r.dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		r.t.Fatal(err)
	}
}

func (r *surfaceRepo) appendUnreleased(line string) {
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

func (r *surfaceRepo) runGate() error {
	cmd := exec.Command("bash", filepath.Join(r.dir, "bin", "check-surface.sh"))
	cmd.Dir = r.dir
	cmd.Env = append(gitenv.Environ(), "BASE_REF="+r.base)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, out)
	}
	return nil
}

func requireTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"git", "bash", "awk"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
}

func readScript(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "bin", name))
	if err != nil {
		t.Skipf("%s not found: %v", name, err)
	}
	return b
}
