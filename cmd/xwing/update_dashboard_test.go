package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestUpdateReportsRetainedDashboardWithoutRestart(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed dashboard requires Linux pidfds")
	}
	binary := buildXwing(t)
	root := t.TempDir()
	t.Setenv("XWING_HOME", root)
	t.Cleanup(func() { runServeBinary(t, binary, root, "serve", "stop") })
	running := requireServeReport(t, binary, root, 0, "serve", "start", "--addr", "127.0.0.1:0")
	var unchanged bytes.Buffer
	writeDashboardUpdateNotice(&unchanged, binary)
	if unchanged.Len() != 0 {
		t.Fatalf("matching binary notice: %s", unchanged.String())
	}
	source, _ := versionFixture(t)
	sourceMain := filepath.Join(source, "cmd", "xwing", "main.go")
	if err := os.MkdirAll(filepath.Dir(sourceMain), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sourceMain, []byte("package main\nfunc main() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	versionFixtureGit(t, source, "add", ".")
	versionFixtureGit(t, source, "-c", "core.hooksPath=/dev/null", "commit", "-qm", "build fixture CLI")
	destination := t.TempDir()
	cmd := exec.Command(binary, "update", "--dir", source, "--yes", "-o", "json")
	cmd.Env = append(gitenv.Environ(), "GOBIN="+destination, "XWING_HOME="+root)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("update: %v\n%s", err, stderr.String())
	}
	var result struct{ Kind, Status string }
	if err = json.Unmarshal(out, &result); err != nil || result.Kind != "update" || result.Status != "updated" {
		t.Fatalf("update receipt: %s (%v)", out, err)
	}
	if !strings.Contains(stderr.String(), "still runs its previous binary") || !strings.Contains(stderr.String(), "xwing serve restart") || !strings.Contains(stderr.String(), filepath.Join(destination, "xwing")) {
		t.Fatalf("missing retained dashboard notice: %s", stderr.String())
	}
	after := requireServeReport(t, binary, root, 0, "serve", "status")
	if after.PID != running.PID {
		t.Fatal("update replaced the dashboard")
	}
	requireServeReport(t, binary, root, 0, "serve", "stop")
	var stopped bytes.Buffer
	writeDashboardUpdateNotice(&stopped, filepath.Join(destination, "xwing"))
	if stopped.Len() != 0 {
		t.Fatalf("stopped dashboard notice: %s", stopped.String())
	}
}
