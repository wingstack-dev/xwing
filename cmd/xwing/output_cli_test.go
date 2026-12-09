package main

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

// runBudget bounds a single binary run, so a command that does not exit fails its
// test rather than blocking until the package timeout. Half the remaining test
// deadline keeps the bound inside `go test -timeout`.
const runBudget = 30 * time.Second

func runTimeout(t *testing.T) time.Duration {
	t.Helper()
	if deadline, ok := t.Deadline(); ok {
		if half := time.Until(deadline) / 2; half < runBudget {
			return half
		}
	}
	return runBudget
}

// runXwing runs against state roots that do not exist, so a machine's real
// environments cannot change the answer, and keeps the streams apart: a rejection
// reaches stderr and leaves a piped reader nothing to misparse.
func runXwing(t *testing.T, bin string, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	budget := runTimeout(t)
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	// safety: a non-git source dir keeps the staleness nudge off stderr and off the real
	// checkout.
	cmd.Env = append(gitenv.Environ(),
		"XWING_HOME="+filepath.Join(t.TempDir(), "never-created", ".xwing"),
		"XWING_SOURCE_DIR="+t.TempDir())
	var out, errs strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errs
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			t.Fatalf("xwing %v had not exited after %s; it is serving or waiting where it should have answered",
				args, budget)
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("running xwing %v: %v", args, err)
		}
		code = exit.ExitCode()
	}
	return out.String(), errs.String(), code
}

func TestBinaryAcceptsEachCanonicalOutputMode(t *testing.T) {
	bin := buildXwing(t)
	for _, mode := range []string{"pretty", "json", "plain"} {
		stdout, stderr, code := runXwing(t, bin, "info", "-o", mode)
		if code != 0 {
			t.Errorf("-o %s: exit %d, stderr %q", mode, code, stderr)
			continue
		}
		if !strings.Contains(stdout, "optional local development sessions") {
			t.Errorf("-o %s rendered no orientation: %q", mode, stdout)
		}
		if stderr != "" {
			t.Errorf("-o %s wrote to stderr: %q", mode, stderr)
		}
	}
}

func TestBinaryEmitsJSONOnlyForTheJSONMode(t *testing.T) {
	bin := buildXwing(t)
	stdout, stderr, code := runXwing(t, bin, "info", "-o", "json")
	if code != 0 {
		t.Fatalf("-o json exit %d: %s", code, stderr)
	}
	var got infoData
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("-o json did not emit JSON: %v\n%s", err, stdout)
	}
	for _, mode := range []string{"pretty", "plain", "human"} {
		stdout, _, code := runXwing(t, bin, "info", "-o", mode)
		if code != 0 {
			t.Errorf("-o %s exit %d", mode, code)
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(stdout), "{") {
			t.Errorf("-o %s emitted JSON: %q", mode, stdout)
		}
	}
}

// A subprocess's stdout is a pipe, so an absent -o must detect its way to JSON.
func TestBinaryDetectsJSONWhenTheOutputFlagIsAbsent(t *testing.T) {
	bin := buildXwing(t)
	stdout, stderr, code := runXwing(t, bin, "info")
	if code != 0 {
		t.Fatalf("bare info exit %d: %s", code, stderr)
	}
	var got infoData
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Errorf("piped info must default to JSON: %v\n%s", err, stdout)
	}
}

// Otherwise the error tells the caller only what not to type.
func TestBinaryRejectsAnUnknownOutputModeNamingTheCanon(t *testing.T) {
	bin := buildXwing(t)
	for _, bad := range []string{"bogus", "yaml", "josn"} {
		stdout, stderr, code := runXwing(t, bin, "info", "-o", bad)
		if code == 0 {
			t.Errorf("-o %s exited 0; stdout %q", bad, stdout)
			continue
		}
		for _, want := range []string{bad, "pretty", "json", "plain"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("-o %s error should name %q: %q", bad, want, stderr)
			}
		}
		if stdout != "" {
			t.Errorf("-o %s wrote %q to stdout, which a piped reader would parse", bad, stdout)
		}
	}
}

// `-o ""` is what `-o "$FMT"` expands to when FMT is unset. It has to fail rather
// than detect, or a broken invocation silently changes shape with the audience.
func TestBinaryRejectsAnExplicitlyEmptyOutputMode(t *testing.T) {
	bin := buildXwing(t)
	for _, args := range [][]string{
		{"info", "-o", ""},
		{"info", "--o", ""},
		{"info", "-o="},
		{"info", "--o="},
	} {
		stdout, stderr, code := runXwing(t, bin, args...)
		if code == 0 {
			t.Errorf("%v exited 0; stdout %q", args, stdout)
			continue
		}
		for _, want := range []string{"pretty", "json", "plain"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("%v error should name %q: %q", args, want, stderr)
			}
		}
		if stdout != "" {
			t.Errorf("%v wrote %q to stdout", args, stdout)
		}
	}
}

// The shared parser refuses a bad value before the command runs and wherever it
// sits on the line, rather than each command checking for itself.
func TestBinaryRejectsABadOutputModeBeforeTheCommandRuns(t *testing.T) {
	bin := buildXwing(t)
	_, infoErr, code := runXwing(t, bin, "info", "-o", "bogus")
	if code == 0 {
		t.Fatal("info -o bogus exited 0")
	}
	_, listErr, code := runXwing(t, bin, "env", "list", "-o", "bogus")
	if code == 0 {
		t.Fatal("env list -o bogus exited 0")
	}
	if infoErr != listErr {
		t.Errorf("two commands reject the same value differently:\n%q\n%q", infoErr, listErr)
	}

	// safety: a flag written after the positional still resolves, and the format complaint
	// arrives instead of the missing-environment one.
	_, stderr, code := runXwing(t, bin, "env", "remove", "no/such-env", "-o", "")
	if code == 0 {
		t.Fatal("env remove with an empty -o exited 0")
	}
	if !strings.Contains(stderr, "unknown output format") {
		t.Errorf("a trailing -o must be resolved before the command runs: %q", stderr)
	}
}

func TestBinaryAcceptsTheLongOutputFlagSpelling(t *testing.T) {
	bin := buildXwing(t)
	for _, args := range [][]string{
		{"info", "--output", "plain"},
		{"info", "--output=json"},
		{"docs", "pinned-tools", "--output", "plain"},
		{"app", "commands", "--output", "json"},
	} {
		stdout, stderr, code := runXwing(t, bin, args...)
		if code != 0 {
			t.Errorf("%v: exit %d, stderr %q", args, code, stderr)
			continue
		}
		if stdout == "" {
			t.Errorf("%v printed nothing", args)
		}
	}

	// safety: the long spelling must reach the same validation, not merely be tolerated.
	stdout, stderr, code := runXwing(t, bin, "info", "--output", "bogus")
	if code == 0 || stdout != "" || !strings.Contains(stderr, "unknown output format") {
		t.Errorf("--output bogus = exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}

	// safety: a refusal quotes what the caller typed, which needs the long spelling too.
	_, stderr, code = runXwing(t, bin, "docs", "--web", "--output", "json")
	if code == 0 || !strings.Contains(stderr, "json") {
		t.Errorf("docs --web --output json = exit %d, stderr %q — the refusal must quote the value", code, stderr)
	}
}
