//go:build linux || darwin

package toolruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func stagedProject(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME"), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("fixture git: %v\n%s", err, out)
		}
	}
	git("init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "fixture.txt"), []byte("staged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("add", "fixture.txt")
	if err := os.WriteFile(filepath.Join(dir, "fixture.txt"), []byte("unstaged\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, filepath.Join(dir, ".git", "index")
}

func TestGateIndexPreservesStagedCallerContent(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "sparkwing", "test -z \"$GIT_DIR\" || exit 31\nGIT_INDEX_FILE=\"$SPARKWING_GATE_INDEX\" git show :fixture.txt\n")
	project, index := stagedProject(t)
	s.WorkDir = project
	t.Setenv("GIT_DIR", "/must-not-use-this-git-dir")
	data, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"index", "index.lock", "next-index-123.lock"} {
		path := filepath.Join(filepath.Dir(index), name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv(gateIndexEnv, path)
		var out bytes.Buffer
		if err := Run(context.Background(), s, []string{"version"}, nil, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if out.String() != "staged\n" {
			t.Fatalf("gate used unstaged content: %q", out.String())
		}
	}
}

func TestForeignOrInvalidGateIndexFailsBeforeRuntimeWrites(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "sparkwing", "exit 0\n")
	project, index := stagedProject(t)
	s.WorkDir = project
	_, foreign := stagedProject(t)
	for _, path := range []string{foreign, "relative", index + "-missing", filepath.Join(project, "fixture.txt")} {
		t.Setenv(gateIndexEnv, path)
		err := Run(context.Background(), s, []string{"version"}, nil, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "candidate gate index") || !strings.Contains(err.Error(), "before passing --index") {
			t.Fatalf("invalid index %q accepted: %v", path, err)
		}
	}
	if _, err := os.Stat(s.RuntimeRoot); !os.IsNotExist(err) {
		t.Fatal("invalid gate index wrote runtime state")
	}
}

func TestGateIndexRejectsFIFOWithoutWaitingForWriter(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	project, index := stagedProject(t)
	s.WorkDir = project
	if err := os.Remove(index); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(index, 0o600); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, "-test.run=^TestGateIndexFIFOProbe$")
	cmd.Env = append(os.Environ(), "XWING_TEST_FIFO_SPEC="+string(data))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("FIFO validation did not reject promptly: %v\n%s", err, out)
	}
	if _, err := os.Stat(s.RuntimeRoot); !os.IsNotExist(err) {
		t.Fatal("FIFO index created runtime state")
	}
}

func TestGateIndexFIFOProbe(t *testing.T) {
	data := os.Getenv("XWING_TEST_FIFO_SPEC")
	if data == "" {
		t.Skip("private FIFO validation subprocess")
	}
	var s Spec
	if err := json.Unmarshal([]byte(data), &s); err != nil {
		t.Fatal(err)
	}
	t.Setenv(gateIndexEnv, filepath.Join(s.WorkDir, ".git", "index"))
	if err := Run(context.Background(), s, []string{"version"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("FIFO index accepted")
	}
}

func TestGitParserRejectsTruncatedIndexWithoutChangingIt(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	project, index := stagedProject(t)
	s.WorkDir = project
	t.Setenv(gateIndexEnv, index)
	good, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{[]byte("DIRC"), good[:12], append([]byte("DIRC"), make([]byte, 40)...)} {
		if err := os.WriteFile(index, bad, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := Run(context.Background(), s, []string{"version"}, nil, io.Discard, io.Discard); err == nil {
			t.Fatal("malformed DIRC index accepted")
		}
		after, err := os.ReadFile(index)
		if err != nil || !bytes.Equal(after, bad) {
			t.Fatalf("validation changed index: %v", err)
		}
		if _, err := os.Stat(index + ".lock"); !os.IsNotExist(err) {
			t.Fatal("validation created an index lock")
		}
	}
	if _, err := os.Stat(s.RuntimeRoot); !os.IsNotExist(err) {
		t.Fatal("malformed index created runtime state")
	}
}
