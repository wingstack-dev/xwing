package candidate

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
	"github.com/wingstack-dev/xwing/internal/projectenv"
)

func fixture(t *testing.T) (Store, Session, string) {
	t.Helper()
	root := t.TempDir()
	source := filepath.Join(root, "source")
	if err := os.Mkdir(source, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "test@example.invalid"}, {"config", "user.name", "Test"}} {
		cmd := exec.Command("git", append([]string{"-C", source}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", out, err)
		}
	}
	write(t, filepath.Join(source, "input"), "one", 0o600)
	for _, args := range [][]string{{"add", "input"}, {"commit", "-qm", "initial"}} {
		cmd := exec.Command("git", append([]string{"-C", source}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git: %s %v", out, err)
		}
	}
	return Store{Root: filepath.Join(root, "candidates"), LauncherDir: filepath.Join(root, "bin"), Manager: "/bin/echo"}, Session{ID: "abc123", Number: 7, Root: source}, source
}

func write(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func hook(script string) projectenv.Tool {
	return projectenv.Tool{Install: []string{"sh", "-c", script}, Runtime: "bitwing"}
}

const goodHook = `printf '#!/bin/sh\nprintf candidate\\n\n' > "$XWING_TOOL_DEST"; chmod 755 "$XWING_TOOL_DEST"`

func TestWorktreeIdentityAndFailedPublication(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	unlock, err := s.Lock(session, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	write(t, filepath.Join(source, "input"), "uncommitted", 0o600)
	r, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Identity.Dirty || r.Status != "ready" {
		t.Fatalf("bad provenance: %+v", r)
	}
	old := r.Binary
	if _, err = s.Install(context.Background(), session, source, "bitwing", hook("exit 42"), io.Discard); err == nil {
		t.Fatal("expected failed hook")
	}
	r, err = s.Load(session, "bitwing", true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Binary != old || r.LastFailed == "" {
		t.Fatalf("previous generation lost: %+v", r)
	}
	if _, err = os.Stat(old); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(source, "untracked"), "new input", 0o600)
	r, err = s.Load(session, "bitwing", true)
	if err != nil || !r.Stale {
		t.Fatalf("untracked source not stale: %+v %v", r, err)
	}
}

func TestSourceChangingDuringHookDoesNotPublish(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	_, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook+`; echo changed > "$XWING_TOOL_SOURCE/input"`), io.Discard)
	if err == nil || !strings.Contains(err.Error(), "source changed") {
		t.Fatalf("got %v", err)
	}
	r, err := s.Load(session, "bitwing", false)
	if err != nil || r.Binary != "" || r.LastFailed == "" {
		t.Fatalf("published mixed source: %+v %v", r, err)
	}
}

func TestArtifactAndLauncherContainment(t *testing.T) {
	for _, test := range []struct{ name, script string }{{"symlink", `ln -s /bin/true "$XWING_TOOL_DEST"`}, {"hardlink", `ln "$XWING_TOOL_SOURCE/input" "$XWING_TOOL_DEST"; chmod 755 "$XWING_TOOL_DEST"`}, {"not-executable", `echo no > "$XWING_TOOL_DEST"`}} {
		t.Run(test.name, func(t *testing.T) {
			s, session, source := fixture(t)
			if _, err := s.Install(context.Background(), session, source, "bitwing", hook(test.script), io.Discard); err == nil {
				t.Fatal("unsafe artifact accepted")
			}
		})
	}
	s, session, source := fixture(t)
	if err := os.MkdirAll(s.LauncherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.LauncherDir, "x-bitwing-7")
	write(t, path, "user command", 0o755)
	_, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err == nil {
		t.Fatal("collision accepted")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "user command" {
		t.Fatal("user launcher replaced")
	}
}

func TestSessionLockAndRemovalRetainState(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	unlock, err := s.Lock(session, false)
	if err != nil {
		t.Fatal(err)
	}
	if release, e := s.Lock(session, true); e == nil {
		release()
		t.Fatal("exclusive lock ignored invocation")
	}
	unlock()
	unlock, err = s.Lock(session, true)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	r, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(r.RuntimeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(r.RuntimeRoot, "fixture.db")
	write(t, state, "retained", 0o600)
	if err = s.Remove(session, "bitwing"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(state); err != nil {
		t.Fatal("runtime removed", err)
	}
	if _, err = os.Stat(r.Launcher); !os.IsNotExist(err) {
		t.Fatal("launcher remained")
	}
	if _, err = os.Stat(r.Binary); err != nil {
		t.Fatal("generation removed", err)
	}
}

func TestTwoSessionsPublishIndependently(t *testing.T) {
	processownertest.Require(t)
	s, one, source := fixture(t)
	two := one
	two.ID = "def456"
	two.Number = 8
	r1, err := s.Install(context.Background(), one, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	r2, err := s.Install(context.Background(), two, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Binary == r2.Binary || r1.RuntimeRoot == r2.RuntimeRoot || r1.Launcher == r2.Launcher {
		t.Fatal("sessions share candidates")
	}
	first, _ := os.ReadFile(r1.Binary)
	if _, err = s.Install(context.Background(), two, source, "bitwing", hook(goodHook), io.Discard); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(r1.Binary)
	if string(first) != string(after) {
		t.Fatal("other session changed")
	}
}

func TestManagerRelocationPreservesOwnership(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	first, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	s.Manager = filepath.Join(t.TempDir(), "relocated-xwing")
	write(t, s.Manager, "#!/bin/sh\nexit 0\n", 0o755)
	next, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if next.ArtifactDigest == "" {
		t.Fatal("artifact identity missing")
	}
	data, err := os.ReadFile(first.Launcher)
	if err != nil || !strings.Contains(string(data), next.Manager) {
		t.Fatalf("manager not replaced: %s %v", data, err)
	}
	s.Manager = "/another/xwing"
	if err = s.Remove(session, "bitwing"); err != nil {
		t.Fatal(err)
	}
}

func TestInstallLogsAreBoundedAndRetained(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	var output strings.Builder
	_, err := s.Install(context.Background(), session, source, "bitwing", hook(`i=0; while [ "$i" -lt 100 ]; do echo "build line $i"; i=$((i+1)); done; exit 42`), &output)
	if err == nil {
		t.Fatal("expected failed hook")
	}
	if strings.Count(output.String(), "\n") > 21 {
		t.Fatalf("unbounded failure output: %s", output.String())
	}
	r, err := s.Load(session, "bitwing", false)
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.ReadFile(r.LastAttemptLog)
	if err != nil || strings.Count(string(log), "\n") != 100 {
		t.Fatalf("full log missing: %v", err)
	}
	output.Reset()
	r, err = s.Install(context.Background(), session, source, "bitwing", hook("echo successful-build-log; "+goodHook), &output)
	if err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("success leaked build log: %q", output.String())
	}
	log, err = os.ReadFile(r.BuildLog)
	if err != nil || !strings.Contains(string(log), "successful-build-log") {
		t.Fatalf("successful build log missing: %v", err)
	}
}

func TestIdentityDoesNotExecuteRepositoryFilters(t *testing.T) {
	_, _, source := fixture(t)
	initial, err := SourceIdentity(context.Background(), source)
	if err != nil || initial.Dirty {
		t.Fatalf("clean source: %+v %v", initial, err)
	}
	marker := filepath.Join(t.TempDir(), "filter-ran")
	write(t, filepath.Join(source, ".gitattributes"), "input filter=probe\n", 0o600)
	for _, args := range [][]string{{"add", ".gitattributes"}, {"commit", "-qm", "attributes"}, {"config", "filter.probe.clean", "touch " + marker + "; cat"}, {"config", "core.fsmonitor", "touch " + marker}} {
		cmd := exec.Command("git", append([]string{"-C", source}, args...)...)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("git %v: %s %v", args, out, e)
		}
	}
	write(t, filepath.Join(source, "input"), "changed raw source", 0o600)
	identity, err := SourceIdentity(context.Background(), source)
	if err != nil || !identity.Dirty {
		t.Fatalf("changed source: %+v %v", identity, err)
	}
	if _, err = os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("source inspection executed repository code")
	}
}

func TestAlteredArtifactAndMissingChildLauncherCannotResolveReady(t *testing.T) {
	processownertest.Require(t)
	for _, kind := range []string{"artifact", "missing-launcher", "altered-launcher", "unexecutable-launcher"} {
		t.Run(kind, func(t *testing.T) {
			s, session, source := fixture(t)
			r, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "artifact":
				write(t, r.Binary, "#!/bin/sh\necho different\n", 0o755)
			case "missing-launcher":
				if err = os.Remove(filepath.Join(r.Bin, r.Tool)); err != nil {
					t.Fatal(err)
				}
			case "altered-launcher":
				write(t, filepath.Join(r.Bin, r.Tool), "#!/bin/sh\necho host\n", 0o755)
			case "unexecutable-launcher":
				if err = os.Chmod(r.Launcher, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			inspected, err := s.Load(session, r.Tool, false)
			if err != nil {
				t.Fatal(err)
			}
			if inspected.Status != "damaged" {
				t.Fatalf("damaged candidate marked usable: %+v", inspected)
			}
		})
	}
}

func TestSourceDigestFramesBinaryFileContents(t *testing.T) {
	_, _, source := fixture(t)
	write(t, filepath.Join(source, "a"), "alpha\x00b\x00-rw-------\x00beta", 0o600)
	one, err := SourceIdentity(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(source, "a"), "alpha", 0o600)
	write(t, filepath.Join(source, "b"), "beta", 0o600)
	two, err := SourceIdentity(context.Background(), source)
	if err != nil {
		t.Fatal(err)
	}
	if one.Digest == two.Digest {
		t.Fatal("different input files share a source digest")
	}
}

func TestManagerSnapshotSurvivesOriginalRemoval(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	s.Manager = filepath.Join(t.TempDir(), "temporary-xwing")
	write(t, s.Manager, "#!/bin/sh\nprintf '%s\\n' \"$@\"\n", 0o755)
	r, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(s.Manager); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(r.Launcher, "version").CombinedOutput()
	if err != nil {
		t.Fatalf("launcher lost its manager: %v %s", err, out)
	}
	if !strings.Contains(string(out), "id:"+session.ID) || !strings.Contains(string(out), "version") {
		t.Fatalf("launcher arguments lost: %s", out)
	}
	if r.ManagerDigest == "" || r.Manager == s.Manager {
		t.Fatal("manager snapshot identity missing")
	}
}

func TestConcurrentSessionsShareVerifiedManagerSnapshot(t *testing.T) {
	processownertest.Require(t)
	s, first, source := fixture(t)
	second := first
	second.ID = "another"
	second.Number++
	type outcome struct {
		record Record
		err    error
	}
	results := make(chan outcome, 2)
	for _, session := range []Session{first, second} {
		go func() {
			unlock, err := s.Lock(session, true)
			if err != nil {
				results <- outcome{err: err}
				return
			}
			defer unlock()
			r, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
			results <- outcome{r, err}
		}()
	}
	one, two := <-results, <-results
	if one.err != nil || two.err != nil {
		t.Fatalf("parallel installs: %v %v", one.err, two.err)
	}
	if one.record.Manager != two.record.Manager || one.record.ManagerDigest != two.record.ManagerDigest {
		t.Fatal("identical manager images were not reused")
	}
	write(t, one.record.Manager, "#!/bin/sh\nexit 42\n", 0o700)
	if _, err := s.Install(context.Background(), first, source, "bitwing", hook(goodHook), io.Discard); err == nil {
		t.Fatal("corrupt manager snapshot reused")
	}
}

func TestConventionalGoInstallFulfillsArtifactContract(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	write(t, filepath.Join(source, "go.mod"), "module example.invalid/widget\n\ngo 1.25.0\n", 0o600)
	write(t, filepath.Join(source, "main.go"), "package main\nfunc main() {}\n", 0o600)
	tool := projectenv.Tool{Install: []string{"go", "install", "."}, Runtime: "build-only"}
	record, err := s.Install(context.Background(), session, source, "widget", tool, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(record.Binary) != "widget" || record.ArtifactDigest == "" {
		t.Fatalf("Go install artifact unavailable: %+v", record)
	}
}

func TestUnknownRecordFormatFailsBeforeUse(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	record, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := s.toolDir(session, "bitwing")
	if err != nil {
		t.Fatal(err)
	}
	record.FormatVersion = 99
	if err = atomicJSON(filepath.Join(dir, "record.json"), record); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Load(session, "bitwing", false); err == nil || !strings.Contains(err.Error(), "record format 99") {
		t.Fatalf("unknown format accepted: %v", err)
	}
}

func TestInstallKeepsCurrentAndPreviousGeneration(t *testing.T) {
	processownertest.Require(t)
	s, session, source := fixture(t)
	var binaries []string
	for range 3 {
		r, err := s.Install(context.Background(), session, source, "bitwing", hook(goodHook), io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		binaries = append(binaries, r.Binary)
	}
	if _, err := s.Install(context.Background(), session, source, "bitwing", hook("exit 42"), io.Discard); err == nil {
		t.Fatal("expected failed hook")
	}
	if _, err := os.Stat(binaries[0]); !os.IsNotExist(err) {
		t.Fatalf("oldest generation retained: %v", err)
	}
	for _, binary := range binaries[1:] {
		if _, err := os.Stat(binary); err != nil {
			t.Fatalf("recent generation removed: %v", err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(filepath.Dir(binaries[2])))
	if err != nil || len(entries) != 2 {
		t.Fatalf("generations = %d, %v; want current and previous", len(entries), err)
	}
}

func TestUnsupportedPlatformPreventsInstallHookExecutionAndPublication(t *testing.T) {
	refusal := processownertest.Refusal(t)
	s, session, source := fixture(t)
	marker := filepath.Join(t.TempDir(), "hook-ran")
	_, err := s.Install(context.Background(), session, source, "bitwing", hook("touch '"+marker+"'; "+goodHook), io.Discard)
	if !errors.Is(err, refusal) {
		t.Fatalf("install hook was not refused: %v", err)
	}
	if _, err = os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused install hook ran: %v", err)
	}
	if _, err = os.Lstat(filepath.Join(s.LauncherDir, "x-bitwing-"+strconv.Itoa(session.Number))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused install published a launcher: %v", err)
	}
}
