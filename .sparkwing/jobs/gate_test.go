package jobs

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	sw "github.com/sparkwing-dev/sparkwing/sparkwing"
	"github.com/sparkwing-dev/sparkwing/sparkwingtest"
)

func TestGateValidatesBeforeAdmittingBroadChecks(t *testing.T) {
	host := sparkwingtest.New(sparkwingtest.Options{Run: sw.RunContext{Pipeline: "gate"}})
	t.Cleanup(func() { _ = host.Close() })
	plan, err := host.Plan(t.Context(), "Gate", nil)
	if err != nil {
		t.Fatal(err)
	}
	nodes := plan.Jobs
	if len(nodes) != 2 || nodes[0].ID != "preflight" || nodes[1].ID != "gate" {
		t.Fatalf("gate must run preflight before broad checks: %+v", nodes)
	}
	if len(nodes[0].Needs) != 0 || !reflect.DeepEqual(nodes[1].Needs, []string{"preflight"}) || len(nodes[1].NeedsIfPresent) != 0 {
		t.Fatal("broad checks must require successful preflight")
	}
	if len(nodes[0].Requires) != 0 || len(nodes[1].Requires) != 0 || len(nodes[1].Env) != 0 {
		t.Fatal("local checks must use default admission and environment")
	}
	if caches := nodes[1].Caches; len(caches) != 1 || caches[0].Path != ".sparkwing/cache/golangci-lint" || !slices.Equal(caches[0].KeyFiles, []string{"go.sum"}) {
		t.Fatalf("lint cache declaration = %+v", caches)
	}
	want := [][]string{{"gofmt", "comments", "changelog", "surface"}, {"vet", "build", "test", "golangci-lint"}}
	for i, node := range nodes {
		var got []string
		for j, step := range node.Steps {
			got = append(got, step.ID)
			var deps []string
			if j > 0 {
				deps = []string{want[i][j-1]}
			}
			if !slices.Equal(step.Needs, deps) {
				t.Errorf("%s/%s dependencies = %v, want %v", node.ID, step.ID, step.Needs, deps)
			}
		}
		if !reflect.DeepEqual(got, want[i]) {
			t.Errorf("%s checks = %v, want %v", node.ID, got, want[i])
		}
	}
}

func TestGatePreflightRejectsInvalidComments(t *testing.T) {
	root := t.TempDir()
	for _, dir := range commentGatePaths {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	bad := "package example\n\nfunc example() {\n\t// narrates the implementation\n}\n"
	if err := os.WriteFile(filepath.Join(root, "cmd", "bad.go"), []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	host := sparkwingtest.New(sparkwingtest.Options{})
	t.Cleanup(func() { _ = host.Close() })
	plan := sw.NewPlan()
	sw.Job(plan, "preflight", &gatePreflight{})
	if _, err := host.RunStep(t.Context(), plan, "preflight", "gofmt"); err != nil {
		t.Fatal(err)
	}
	if _, err := host.RunStep(t.Context(), plan, "preflight", "comments"); err == nil || !strings.Contains(err.Error(), "disallowed comment") {
		t.Fatalf("invalid comment must fail preflight before script checks: %v", err)
	}
}

func TestGatePreflightBoundsGoSubprocesses(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"gofmt", "check-surface.sh"} {
		body := "#!/bin/sh\nprintf '%s' \"$GOMAXPROCS\" > \"$XWING_TEST_PREFLIGHT_CPU\"\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GOMAXPROCS", "16")
	t.Chdir(root)
	host := sparkwingtest.New(sparkwingtest.Options{})
	t.Cleanup(func() { _ = host.Close() })
	preflight := gatePreflight{}
	for name, check := range map[string]func(context.Context) error{"gofmt": preflight.gofmt, "surface": preflight.surface} {
		path := filepath.Join(root, name+"-cpu")
		t.Setenv("XWING_TEST_PREFLIGHT_CPU", path)
		if err := check(host.Context(context.Background())); err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != "1" {
			t.Errorf("%s GOMAXPROCS = %q, %v", name, got, err)
		}
	}
}
