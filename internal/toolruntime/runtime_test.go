//go:build linux || darwin

package toolruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/processowner/processownertest"
)

func fixture(t *testing.T, tool, script string) Spec {
	t.Helper()
	t.Setenv(gateIndexEnv, "")
	root := t.TempDir()
	s := Spec{RuntimeContract: 2, Tool: tool, Profile: tool, SessionID: filepath.Base(root), SessionRoot: filepath.Join(root, "session"), RuntimeRoot: filepath.Join(root, "runtime"), Source: filepath.Join(root, "session", "repo"), Binary: filepath.Join(root, "generation", tool), Bin: filepath.Join(root, "bin"), SharedCache: filepath.Join(root, "shared")}
	for _, p := range []string{s.Source, s.Bin, filepath.Dir(s.Binary)} {
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(s.Binary, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Bin, tool), []byte("#!/bin/sh\nexit 91\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	return s
}

func environment(t *testing.T, s Spec) map[string]string {
	t.Helper()
	env, err := Prepare(s)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		out[k] = v
	}
	return out
}

func TestPrivateEnvironmentDropsAmbientRoutingAndCredentials(t *testing.T) {
	for _, key := range []string{"AWS_SECRET_ACCESS_KEY", "AWS_SHARED_CREDENTIALS_FILE", "SSH_AUTH_SOCK", "BITWING_DB", "BITWING_REMOTE", "SPARKWING_HOME", "SPARKWING_CONTROLLER_URL", "SPARKWING_WINGD_BIN", "XDG_CONFIG_HOME", "GIT_CONFIG_GLOBAL", "BASH_ENV", "ENV"} {
		t.Setenv(key, "production-override")
	}
	a := fixture(t, "bitwing", "exit 0\n")
	b := fixture(t, "bitwing", "exit 0\n")
	ae, be := environment(t, a), environment(t, b)
	if ae["HOME"] == be["HOME"] || ae["BITWING_DB"] == be["BITWING_DB"] {
		t.Fatal("runtime homes collide")
	}
	if ae["BITWING_REMOTE"] != "off" || !strings.HasPrefix(ae["BITWING_DB"], a.RuntimeRoot+"/") {
		t.Fatalf("unsafe ledger environment: %v", ae)
	}
	for k, v := range ae {
		if v == "production-override" {
			t.Errorf("inherited %s", k)
		}
	}
	if os.Getenv("BITWING_DB") != "production-override" {
		t.Fatal("parent environment changed")
	}
	sp := fixture(t, "sparkwing", "exit 0\n")
	se := environment(t, sp)
	if se["SPARKWING_WINGD_BIN"] != filepath.Join(sp.Bin, sp.Tool) || se["SPARKWING_LOCAL_ONLY"] != "1" {
		t.Fatal("daemon identity not pinned")
	}
}

func TestDescribeDoesNotCreateState(t *testing.T) {
	s := fixture(t, "bitwing", "exit 0\n")
	d, err := Describe(s)
	if err != nil {
		t.Fatal(err)
	}
	if d.Database == "" || d.ProcessScope != "protected foreground descendants" {
		t.Fatalf("description: %+v", d)
	}
	if _, err := os.Stat(s.RuntimeRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("inspection created state")
	}
	s.Profile = "unknown"
	if _, err := Describe(s); err == nil {
		t.Fatal("unknown profile accepted")
	}
}

func TestSparkwingEnvironmentKeepsUserServiceManagerSession(t *testing.T) {
	for _, tc := range []struct {
		name, bus, runtime string
	}{
		{"session", "unix:path=/run/user/1000/bus", "/run/user/1000"},
		{"runtime discovery", "", "/run/user/1000"},
		{"explicit bus", "unix:path=/custom/session-bus", ""},
		{"no session", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", tc.bus)
			t.Setenv("XDG_RUNTIME_DIR", tc.runtime)
			for _, tool := range []string{"sparkwing", "bitwing"} {
				s := fixture(t, tool, "exit 0\n")
				env := environment(t, s)
				wantBus, wantRuntime := "", filepath.Join(s.RuntimeRoot, "run")
				if tool == "sparkwing" {
					wantBus = tc.bus
					if tc.runtime != "" {
						wantRuntime = tc.runtime
					}
				}
				if env["DBUS_SESSION_BUS_ADDRESS"] != wantBus || env["XDG_RUNTIME_DIR"] != wantRuntime {
					t.Errorf("%s service session: bus=%q runtime=%q, want %q %q", tool, env["DBUS_SESSION_BUS_ADDRESS"], env["XDG_RUNTIME_DIR"], wantBus, wantRuntime)
				}
				if env["HOME"] != filepath.Join(s.RuntimeRoot, "home") || env["XDG_CONFIG_HOME"] != filepath.Join(s.RuntimeRoot, "config") || tool == "sparkwing" && env["SPARKWING_HOME"] != filepath.Join(s.RuntimeRoot, "home", ".sparkwing") {
					t.Errorf("%s lost its private homes", tool)
				}
			}
		})
	}
}

func TestBuildOnlyDescribesButCannotExecute(t *testing.T) {
	s := fixture(t, "acme", "exit 0\n")
	s.Profile = "build-only"
	d, err := Describe(s)
	if err != nil || d.Supported || d.ProcessScope != "unconfigured" {
		t.Fatalf("build-only description: %+v %v", d, err)
	}
	if err := Run(context.Background(), s, []string{"version"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("build-only ran")
	}
	if _, err := os.Stat(s.RuntimeRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("build-only run created state")
	}
}

func TestPathAndOperationRejectionPrecedesWrites(t *testing.T) {
	s := fixture(t, "bitwing", "touch should-not-exist\n")
	for _, args := range [][]string{{"update"}, {"-o", "json", "init"}, {"--output=json", "backup", "schedule", "enable"}, {"backup", "-o", "json", "pull"}, {"ticket", "list", "--db=/production.db"}, {"config", "set", "--backup-upload-command=aws s3 cp"}} {
		if err := Run(context.Background(), s, args, nil, io.Discard, io.Discard); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	for _, args := range [][]string{{"chore", "scheduler", "adapter", "install", "--adapter", "cron"}, {"-ojson", "chore", "scheduler", "adapter", "install"}, {"chore", "scheduler", "invoke", "--manifest", "fixture.json"}, {"chore", "scheduler", "-o", "json", "adapter", "render"}} {
		if err := Run(context.Background(), s, args, nil, io.Discard, io.Discard); err == nil {
			t.Errorf("accepted host scheduler %v", args)
		}
	}
	for _, args := range [][]string{{"ticket", "create", "--output", "junk"}, {"-o"}, {"--output="}, {"info", "-ojunk"}} {
		if err := Run(context.Background(), s, args, nil, io.Discard, io.Discard); err == nil {
			t.Errorf("accepted invalid output %v", args)
		}
	}
	if _, err := os.Stat(s.RuntimeRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("rejected command wrote state")
	}
	if err := os.Symlink(t.TempDir(), s.RuntimeRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := Prepare(s); err == nil {
		t.Fatal("symlink runtime accepted")
	}
	s.RuntimeRoot = "relative"
	if _, err := Prepare(s); err == nil {
		t.Fatal("relative runtime accepted")
	}
}

func TestBitwingStateChildSelectionAndExitStatus(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "bitwing", "printf '%s' synthetic > \"$BITWING_DB\"\nbitwing\nexit 17\n")
	if err := os.WriteFile(filepath.Join(s.Bin, "bitwing"), []byte("#!/bin/sh\nprintf 'candidate-child\\n'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err := Run(context.Background(), s, []string{"ticket", "create", "--title", "synthetic"}, nil, &out, io.Discard)
	var exit interface{ ExitCode() int }
	if !errors.As(err, &exit) || exit.ExitCode() != 17 {
		t.Fatalf("exit status: %v", err)
	}
	if out.String() != "candidate-child\n" {
		t.Fatalf("child selected %q", out.String())
	}
	d, _ := Describe(s)
	body, err := os.ReadFile(d.Database)
	if err != nil || string(body) != "synthetic" {
		t.Fatalf("private ledger: %q %v", body, err)
	}
}

func TestSparkwingUnsupportedRuntimeOperations(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	for _, args := range [][]string{{"run", "gate", "--detach"}, {"run", "gate", "--sw-detached"}, {"run", "gate", "--sw-isolated-home=/elsewhere"}, {"run", "gate", "--sw-fleet"}, {"daemon", "restart"}, {"serve", "start", "--allow-remote"}, {"crons", "tick"}, {"runs", "consumer"}, {"wingd", "supervise"}} {
		if err := ValidateArgs(s, args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	if err := ValidateArgs(s, []string{"-o", "json", "run", "gate"}); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"repos", "delete", "--checkout", "/repo"}, {"repos", "remove", "--checkout", "/repo"},
		{"repos", "-C", "/repo", "delete"}, {"repos", "--checkout", "/repo", "delete"},
		{"repos", "-C", "/repo", "remove"}, {"repos", "--checkout", "/repo", "remove"},
		{"repos", "-o", "json", "delete"}, {"repos", "--output=json", "delete"},
		{"-o", "json", "repos", "-C", "/repo", "delete"}, {"-C", "/repo", "repos", "--checkout", "/repo", "delete"},
	} {
		verb := args[len(args)-1]
		if verb == "/repo" {
			verb = args[1]
		}
		if err := ValidateArgs(s, args); err == nil || !strings.Contains(err.Error(), "repos "+verb+" is unsupported") {
			t.Errorf("%v: %v", args, err)
		}
	}
	for _, args := range [][]string{
		{"run", "gate", "--route", "cloud"}, {"run", "gate", "--route=burst"}, {"-C", "/repo", "run", "gate", "--route", "burst"},
		{"-o", "json", "run", "gate", "--route=cloud"}, {"run", "gate", "--sw-route", "cloud"},
	} {
		if err := ValidateArgs(s, args); err == nil || !strings.Contains(err.Error(), "is unsupported in the sparkwing candidate runtime") {
			t.Errorf("remote route accepted %v: %v", args, err)
		}
	}
	for _, args := range [][]string{{"run", "gate", "--route", "local"}, {"run", "gate", "--route=local"}, {"run", "gate", "--", "--route", "cloud"}} {
		if err := ValidateArgs(s, args); err != nil {
			t.Errorf("rejected %v: %v", args, err)
		}
	}
	if err := ValidateArgs(s, []string{"run", "gate", "--", "-o", "result.txt", "--home", "fixture"}); err != nil {
		t.Fatalf("pipeline passthrough rejected: %v", err)
	}
	for _, args := range [][]string{{"version"}, {"--version"}, {"--help"}, {"run", "gate"}, {"runs", "last"}, {"daemon", "status"}} {
		if err := ValidateArgs(s, args); err != nil {
			t.Errorf("rejected %v: %v", args, err)
		}
	}
}

func TestSparkwingRootFlagsDoNotHideTheVerb(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	for _, tc := range []struct {
		name string
		args []string
		deny bool
	}{
		{"dir operand", []string{"-C", "/repo", "crons", "install"}, true},
		{"dir equals", []string{"-C=/repo", "crons", "install"}, true},
		{"dir attached", []string{"-C/repo", "crons", "install"}, true},
		{"profile operand", []string{"--profile", "local", "runs", "list"}, true},
		{"profile equals", []string{"--profile=local", "runs", "list"}, true},
		{"output operand", []string{"-o", "json", "repos", "update"}, true},
		{"output equals", []string{"-o=json", "repos", "update"}, true},
		{"output attached", []string{"-ojson", "repos", "update"}, true},
		{"long output operand", []string{"--output", "json", "cloud", "connect"}, true},
		{"long output equals", []string{"--output=json", "cloud", "connect"}, true},
		{"stacked flags", []string{"-C", "/repo", "-o", "json", "-C=/other", "repos", "add"}, true},
		{"operand named like a verb", []string{"-C", "run", "crons", "install"}, true},
		{"separator as dir operand", []string{"-C", "--", "runs", "cancel", "--run", "ID", "--profile=prod"}, true},
		{"separator as dir operand, profile operand", []string{"-C", "--", "runs", "cancel", "--run", "ID", "--profile", "prod"}, true},
		{"separator in dir equals", []string{"-C=--", "runs", "cancel", "--run", "ID", "--profile=prod"}, true},
		{"separator in dir attached", []string{"-C--", "runs", "cancel", "--run", "ID", "--profile=prod"}, true},
		{"separator as profile operand", []string{"--profile", "--", "runs", "list"}, true},
		{"separator after verb keeps passthrough", []string{"-C", "/repo", "run", "gate", "--", "--profile", "prod"}, false},
		{"dir before allowed verb", []string{"-C", "/repo", "run", "gate"}, false},
		{"dir equals before allowed verb", []string{"-C=/repo", "-o", "json", "runs", "last"}, false},
	} {
		err := ValidateArgs(s, tc.args)
		if tc.deny && (err == nil || !strings.Contains(err.Error(), "unsupported in the")) {
			t.Errorf("%s: %v not denied by the deny list: %v", tc.name, tc.args, err)
		}
		if !tc.deny && err != nil {
			t.Errorf("%s: rejected %v: %v", tc.name, tc.args, err)
		}
	}
}

func TestSparkwingDenyListMatchesCommandTree(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	for _, args := range [][]string{{"update"}, {"configure", "init"}, {"cloud", "connect", "https://controller.example"}, {"cloud", "disconnect"}, {"repos", "add"}, {"repos", "remove", "service"}, {"repos", "prune"}, {"repos", "update", "--in-place"}, {"repos", "update", "--apply"}, {"__runs-consume"}} {
		if err := ValidateArgs(s, args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	for _, args := range [][]string{{"cloud", "status"}, {"repos", "list"}, {"repos", "info"}} {
		if err := ValidateArgs(s, args); err != nil {
			t.Errorf("rejected %v: %v", args, err)
		}
	}
}

func TestNestedLeaseRequiresLiveOwnerGenerationAndLock(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "sparkwing", "printf 'nested-ok\\n'\n")
	if _, err := Prepare(s); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockRuntime(context.Background(), s.RuntimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	lease, remove, err := writeLease(s)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	t.Setenv(leaseEnv, lease.Token)
	t.Setenv(leaseRootEnv, s.RuntimeRoot)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var out bytes.Buffer
	if err := Run(ctx, s, []string{"version"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if out.String() != "nested-ok\n" {
		t.Fatalf("nested output %q", out.String())
	}
	t.Setenv(leaseEnv, "forged")
	if _, _, err := inheritedLease(s); err == nil {
		t.Fatal("forged token accepted")
	}
	t.Setenv(leaseEnv, lease.Token)
	other := s
	other.Binary += "-rebuilt"
	if _, _, err := inheritedLease(other); err == nil {
		t.Fatal("other generation accepted")
	}
	lease.Birth = "stale"
	data, _ := json.Marshal(lease)
	if err := os.WriteFile(filepath.Join(s.RuntimeRoot, "invocation.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := inheritedLease(s); err == nil {
		t.Fatal("reused process ID accepted")
	}
	unlock()
	if _, _, err := inheritedLease(s); err == nil {
		t.Fatal("unlocked lease accepted")
	}
}

const fakeDaemon = `case "$1 $2" in
  "daemon status")
    if test -f "$SPARKWING_HOME/live"; then printf '{"kind":"service","tool":"sparkwing","service":"controller","action":"status","state":"running"}\n'; else printf '{"kind":"service","tool":"sparkwing","service":"controller","action":"status","state":"stopped"}\n'; fi
    exit 0;;
  "wingd run")
    echo $$ > "$SPARKWING_HOME/live"
    trap 'rm -f "$SPARKWING_HOME/live"; exit 0' TERM INT
    while :; do sleep 0.05; done;;
esac
`

func TestForegroundDaemonRunsWithServiceStatus(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "sparkwing", fakeDaemon+"printf 'pipeline ran\\n'\n")
	var out bytes.Buffer
	if err := Run(t.Context(), s, []string{"run", "hello"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if out.String() != "pipeline ran\n" {
		t.Fatalf("pipeline output: %q", out.String())
	}
	if err := Stop(s); err != nil {
		t.Fatal(err)
	}
}

func TestForegroundDaemonStopsAfterFailureAndCancellation(t *testing.T) {
	for _, mode := range []string{"failure", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			script := fakeDaemon + "exit 19\n"
			if mode == "cancel" {
				script = fakeDaemon + "sleep 30\n"
			}
			s := fixture(t, "sparkwing", script)
			ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
			defer cancel()
			err := Run(ctx, s, []string{"run", "synthetic"}, nil, io.Discard, io.Discard)
			if err == nil {
				t.Fatal("failure not propagated")
			}
			d, _ := Describe(s)
			if _, err := os.Stat(filepath.Join(d.ToolHome, "live")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("daemon remained alive")
			}
			if _, err := os.Stat(filepath.Join(s.RuntimeRoot, "invocation.json")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("lease remained")
			}
			if err := Stop(s); err != nil {
				t.Fatalf("stop after invocation: %v", err)
			}
		})
	}
}

func TestRuntimeSerializationHasCancelableWait(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "sparkwing", "exit 0\n")
	if _, err := Prepare(s); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockRuntime(context.Background(), s.RuntimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	if err := Run(ctx, s, []string{"version"}, nil, io.Discard, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second invocation did not wait: %v", err)
	}
	if err := Stop(s); err == nil {
		t.Fatal("stop ignored active invocation")
	}
	other := fixture(t, "sparkwing", "exit 0\n")
	if err := Run(context.Background(), other, []string{"version"}, nil, io.Discard, io.Discard); err != nil {
		t.Fatalf("other session blocked: %v", err)
	}
}

func TestUnexpectedDaemonExitFailsAndCannotSpawnSuccessor(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "sparkwing", fakeDaemon+"kill $(cat \"$SPARKWING_HOME/live\")\nsleep 30\n")
	if err := os.WriteFile(filepath.Join(s.Bin, "sparkwing"), []byte("#!/bin/sh\necho unexpected-successor > \"$SPARKWING_HOME/successor\"\nexit 99\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := Run(ctx, s, []string{"run", "synthetic"}, nil, io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "owned candidate daemon exited") {
		t.Fatalf("unexpected daemon failure: %v", err)
	}
	d, _ := Describe(s)
	if _, err := os.Stat(filepath.Join(d.ToolHome, "successor")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unowned successor attempted")
	}
	if err := Stop(s); err != nil {
		t.Fatal(err)
	}
}

func TestOutputPrefixUsesOwnedDaemonAndPreservesArguments(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "sparkwing", fakeDaemon+"test -f \"$SPARKWING_HOME/live\" || exit 72\nprintf '%s\\n' \"$@\"\n")
	var out bytes.Buffer
	if err := Run(context.Background(), s, []string{"-o", "json", "run", "synthetic", "--", "-o", "artifact.txt"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	want := "-o\njson\nrun\nsynthetic\n--no-update\n--\n-o\nartifact.txt\n"
	if out.String() != want {
		t.Fatalf("forwarded args: %q", out.String())
	}
	out.Reset()
	if err := Run(context.Background(), s, []string{"-C", "/repo", "--output=json", "run", "synthetic"}, nil, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if want := "-C\n/repo\n--output=json\nrun\nsynthetic\n--no-update\n"; out.String() != want {
		t.Fatalf("forwarded args after root flags: %q", out.String())
	}
}

func TestMissingChildLauncherFailsBeforeStateCreation(t *testing.T) {
	s := fixture(t, "bitwing", "bitwing\n")
	if err := os.Remove(filepath.Join(s.Bin, s.Tool)); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), s, []string{"version"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("missing launcher fell through to PATH")
	}
	if _, err := os.Stat(s.RuntimeRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("missing launcher wrote state")
	}
}

func TestInspectionIsReadOnlyAndReportsUncertainOwnership(t *testing.T) {
	s := fixture(t, "bitwing", "exit 0\n")
	d, err := Describe(s)
	if err != nil || d.Activity != "idle" {
		t.Fatalf("idle description %+v %v", d, err)
	}
	if _, err := Prepare(s); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockRuntime(context.Background(), s.RuntimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	d, err = Describe(s)
	if err != nil || d.Activity != "unknown" {
		t.Fatalf("unrecorded active lock %+v %v", d, err)
	}
	_, remove, err := writeLease(s)
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	d, err = Describe(s)
	if err != nil || d.Activity != "active" || d.InvocationPID != os.Getpid() || d.InvocationBinary != s.Binary {
		t.Fatalf("active description %+v %v", d, err)
	}
	unlock()
	d, err = Describe(s)
	if err != nil || d.Activity != "stale" {
		t.Fatalf("stale description %+v %v", d, err)
	}
}

func TestStopNeverExecutesCandidate(t *testing.T) {
	s := fixture(t, "sparkwing", "echo executed > \"$HOME/executed\"\n")
	if _, err := Prepare(s); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(s.Binary); err != nil {
		t.Fatal(err)
	}
	if err := Stop(s); err != nil {
		t.Fatalf("idle damaged candidate check: %v", err)
	}
}

func TestCallerWorkingDirectoryControlsRelativeFiles(t *testing.T) {
	processownertest.Require(t)
	s := fixture(t, "bitwing", "cat relative.txt\npwd\n")
	for _, name := range []string{"project-one", "project-two"} {
		s.WorkDir = filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(s.WorkDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(s.WorkDir, "relative.txt"), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		if err := Run(context.Background(), s, []string{"version"}, nil, &out, io.Discard); err != nil {
			t.Fatal(err)
		}
		if out.String() != name+"\n"+s.WorkDir+"\n" {
			t.Fatalf("wrong invocation directory: %q", out.String())
		}
	}
}

func TestInvalidCallerDirectoryFailsBeforeStateCreation(t *testing.T) {
	s := fixture(t, "bitwing", "exit 0\n")
	for _, dir := range []string{"relative", s.Source + "/../repo", filepath.Join(s.Source, "missing"), s.Binary} {
		s.WorkDir = dir
		if err := Run(context.Background(), s, []string{"version"}, nil, io.Discard, io.Discard); err == nil {
			t.Errorf("accepted workdir %q", dir)
		}
	}
	if _, err := os.Stat(s.RuntimeRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("invalid caller directory created state")
	}
}

func TestCandidatesShareContentKeyedCaches(t *testing.T) {
	a := fixture(t, "sparkwing", "exit 0\n")
	b := fixture(t, "sparkwing", "exit 0\n")
	b.SharedCache = a.SharedCache
	for _, s := range []Spec{a, b} {
		env := environment(t, s)
		for _, path := range []string{filepath.Join(env["SPARKWING_HOME"], "cache", "pipelines", "entry"), filepath.Join(env["XDG_CACHE_HOME"], "ms-playwright", "browser")} {
			if err := os.WriteFile(path, []byte(s.RuntimeRoot), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, path := range []string{filepath.Join(a.SharedCache, "sparkwing-pipelines", "entry"), filepath.Join(a.SharedCache, "ms-playwright", "browser")} {
		if data, err := os.ReadFile(path); err != nil || string(data) != b.RuntimeRoot {
			t.Fatalf("%s = %q, %v; want the last writer through the shared cache", path, data, err)
		}
	}
	d, err := Describe(a)
	if err != nil {
		t.Fatal(err)
	}
	shared := strings.Join(d.Shared, "\n")
	for _, want := range []string{filepath.Join(a.SharedCache, "sparkwing-pipelines"), filepath.Join(a.SharedCache, "ms-playwright")} {
		if !strings.Contains(shared, want) {
			t.Fatalf("shared resources %q omit %s", d.Shared, want)
		}
	}
}

func TestStopMigratesPrivateCachesAndClearsScratchOnlyWhenIdle(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	private := filepath.Join(s.RuntimeRoot, "home", ".sparkwing", "cache", "pipelines")
	scratch := filepath.Join(s.RuntimeRoot, "tmp", "sparkwing-go-test-1", "leaked")
	for _, dir := range []string{private, filepath.Dir(scratch)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{filepath.Join(private, "in-use"), scratch} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := environment(t, s)
	if _, err := os.Stat(filepath.Join(env["SPARKWING_HOME"], "cache", "pipelines", "in-use")); err != nil {
		t.Fatalf("prepare replaced a private cache that may be in use: %v", err)
	}
	unlock, err := lockRuntime(context.Background(), s.RuntimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := Stop(s); err == nil {
		t.Fatal("stop ignored active invocation")
	}
	unlock()
	if _, err := os.Stat(scratch); err != nil {
		t.Fatalf("active runtime lost scratch: %v", err)
	}
	if err := Stop(s); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(private); err != nil || target != filepath.Join(s.SharedCache, "sparkwing-pipelines") {
		t.Fatalf("private cache not linked to shared cache: %q %v", target, err)
	}
	if _, err := os.Stat(filepath.Join(s.RuntimeRoot, "tmp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("idle scratch retained: %v", err)
	}
	if env = environment(t, s); env["TMPDIR"] == "" {
		t.Fatal("no scratch directory after clearing")
	}
	if _, err := os.Stat(env["TMPDIR"]); err != nil {
		t.Fatalf("prepare did not recreate scratch: %v", err)
	}
}

func TestStopKeepsPrivateCacheWhenSharedCacheIsUnusable(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	private := filepath.Join(s.RuntimeRoot, "home", ".sparkwing", "cache", "pipelines")
	if err := os.MkdirAll(private, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(private, "entry"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(s.SharedCache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.SharedCache, "sparkwing-pipelines"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Stop(s); err == nil {
		t.Fatal("stop linked to an unusable shared cache")
	}
	if _, err := os.Stat(filepath.Join(private, "entry")); err != nil {
		t.Fatalf("failed migration lost the private cache: %v", err)
	}
}

func TestPrepareRepairsMissingSharedCacheAndKeepsForeignLinks(t *testing.T) {
	s := fixture(t, "sparkwing", "exit 0\n")
	env := environment(t, s)
	if err := os.RemoveAll(s.SharedCache); err != nil {
		t.Fatal(err)
	}
	playwright := filepath.Join(env["XDG_CACHE_HOME"], "ms-playwright")
	foreign := filepath.Join(t.TempDir(), "foreign")
	if err := os.Remove(playwright); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(foreign, playwright); err != nil {
		t.Fatal(err)
	}
	env = environment(t, s)
	if info, err := os.Stat(filepath.Join(env["SPARKWING_HOME"], "cache", "pipelines")); err != nil || !info.IsDir() {
		t.Fatalf("dangling shared cache link not repaired: %v", err)
	}
	if target, err := os.Readlink(playwright); err != nil || target != foreign {
		t.Fatalf("prepare replaced an existing link: %q %v", target, err)
	}
	if err := Stop(s); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(playwright); err != nil || target != filepath.Join(s.SharedCache, "ms-playwright") {
		t.Fatalf("idle stop did not relink: %q %v", target, err)
	}
}

func TestUnsupportedPlatformRefusesCandidateExecutionAndDashboard(t *testing.T) {
	refusal := processownertest.Refusal(t)
	marker := filepath.Join(t.TempDir(), "candidate-ran")
	s := fixture(t, "bitwing", "touch '"+marker+"'\n")
	if err := Run(context.Background(), s, []string{"ticket", "list"}, nil, io.Discard, io.Discard); !errors.Is(err, refusal) {
		t.Fatalf("execution was not refused: %v", err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refused candidate ran: %v", err)
	}
	if _, err := os.Stat(s.RuntimeRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("refusal created runtime state: %v", err)
	}
	dashboard := dashboardFixture(t)
	if err := Run(context.Background(), dashboard, []string{"serve", "start"}, nil, io.Discard, io.Discard); !errors.Is(err, refusal) {
		t.Fatalf("dashboard start was not refused: %v", err)
	}
	if _, err := os.Stat(dashboard.RuntimeRoot); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dashboard refusal created runtime state: %v", err)
	}
}
