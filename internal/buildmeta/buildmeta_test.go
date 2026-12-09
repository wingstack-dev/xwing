package buildmeta

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestNativeBuildStampsNormalAndLinkedCheckouts(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	if err := os.Mkdir(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = gitenv.Environ()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q")
	git("config", "user.name", "fixture")
	git("config", "user.email", "fixture@example.invalid")
	// safety: a global excludes file could hide the untracked files that must mark the build dirty.
	git("config", "core.excludesFile", os.DevNull)
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", "module github.com/wingstack-dev/xwing\n\ngo 1.25\n")
	source, err := os.ReadFile("buildmeta.go")
	if err != nil {
		t.Fatal(err)
	}
	write("internal/buildmeta/buildmeta.go", string(source))
	gitSource, err := os.ReadFile("../gitenv/gitenv.go")
	if err != nil {
		t.Fatal(err)
	}
	write("internal/gitenv/gitenv.go", string(gitSource))
	write("main.go", `package main
import("encoding/json";"os";"github.com/wingstack-dev/xwing/internal/buildmeta")
func main(){r,d,m:=buildmeta.Read();json.NewEncoder(os.Stdout).Encode([]any{r,d,m})}
`)
	ignore, err := os.ReadFile("../../.gitignore")
	if err != nil {
		t.Fatal(err)
	}
	write(".gitignore", string(ignore))
	write(".cursor/rules/generated-tracked.mdc", "tracked")
	git("add", ".")
	git("add", "-f", ".cursor/rules/generated-tracked.mdc")
	git("-c", "core.hooksPath=/dev/null", "commit", "-qm", "fixture")
	linked := filepath.Join(root, "linked")
	git("worktree", "add", "--detach", linked, "HEAD")
	t.Setenv("GIT_DIR", filepath.Join(root, "missing-git"))
	t.Setenv("GOWORK", filepath.Join(root, "missing-workspace"))
	for _, dir := range []string{repo, linked} {
		t.Run(filepath.Base(dir), func(t *testing.T) {
			assertBuild := func(dirty bool) {
				t.Helper()
				out := filepath.Join(root, filepath.Base(dir)+"-bin")
				cmd, err := Command(dir, "build", "-o", out, ".")
				if err != nil {
					t.Fatal(err)
				}
				if b, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("build: %v %s", err, b)
				}
				b, err := exec.Command(out).Output()
				if err != nil {
					t.Fatal(err)
				}
				var got []any
				if err := json.Unmarshal(b, &got); err != nil {
					t.Fatal(err)
				}
				want := strings.TrimSpace(git("rev-parse", "HEAD"))
				if got[0] != want || got[1] == "" || got[2] != dirty {
					t.Fatalf("identity: %s want revision %s dirty=%v", b, want, dirty)
				}
			}
			assertBuild(false)
			tracked := filepath.Join(dir, ".cursor/rules/generated-tracked.mdc")
			if err := os.WriteFile(tracked, []byte("changed"), 0o600); err != nil {
				t.Fatal(err)
			}
			assertBuild(true)
			if err := os.WriteFile(tracked, []byte("tracked"), 0o600); err != nil {
				t.Fatal(err)
			}
			generated := filepath.Join(dir, ".cursor", "rules")
			if err := os.MkdirAll(generated, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(generated, "generated-standard-test.mdc"), []byte("generated"), 0o600); err != nil {
				t.Fatal(err)
			}
			assertBuild(false)
			userRule := filepath.Join(generated, "personal.mdc")
			if err := os.WriteFile(userRule, []byte("user"), 0o600); err != nil {
				t.Fatal(err)
			}
			assertBuild(true)
			os.Remove(userRule)
			extra := filepath.Join(dir, "extra.go")
			if err := os.WriteFile(extra, []byte("package main\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			assertBuild(true)
			os.Remove(extra)
			doc := filepath.Join(dir, "new.md")
			if err := os.WriteFile(doc, []byte("doc"), 0o600); err != nil {
				t.Fatal(err)
			}
			assertBuild(true)
			os.Remove(doc)
			f, err := os.OpenFile(filepath.Join(dir, "main.go"), os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			f.WriteString("\n// changed\n")
			f.Close()
			assertBuild(true)
		})
	}
}
