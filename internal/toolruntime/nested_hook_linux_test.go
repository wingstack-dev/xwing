//go:build linux

package toolruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

func TestNativeNestedGitPushHookExplainsSeparateRunner(t *testing.T) {
	binary := os.Getenv("XWING_TEST_SPARKWING")
	sdk := os.Getenv("XWING_TEST_SPARKWING_SDK")
	if binary == "" || sdk == "" {
		t.Skip("set native Sparkwing binary and SDK")
	}
	s := fixture(t, "sparkwing", "exit 0\n")
	s.Binary = binary
	s.WorkDir = t.TempDir()
	pipeline := filepath.Join(s.WorkDir, ".sparkwing")
	files := map[string]string{
		"go.mod": fmt.Sprintf("module hook-fixture\ngo 1.26.0\nrequire github.com/sparkwing-dev/sparkwing/sparkwing v0.1.0\nreplace github.com/sparkwing-dev/sparkwing/sparkwing => %s\n", sdk),
		"main.go": `package main
import("context"; sw "github.com/sparkwing-dev/sparkwing/sparkwing")
type Push struct{sw.Base}
func(Push)Plan(_ context.Context,p *sw.Plan,_ sw.NoInputs,_ sw.RunContext)error{sw.Job(p,"push",&PushJob{});return nil}
type PushJob struct{sw.Base}
func(*PushJob)Work(w *sw.Work)(*sw.WorkStep,error){sw.Step(w,"push",func(ctx context.Context)error{_,err:=sw.Exec(ctx,"git","push","../remote","HEAD:refs/heads/proof").Run();return err});return nil,nil}
func main(){sw.Register[sw.NoInputs]("Push",func()sw.Pipeline[sw.NoInputs]{return &Push{}});sw.Main()}
`,
		"sparkwing.yaml": "pipelines:\n  - name: push\n    entrypoint: Push\n",
	}
	if err := os.MkdirAll(pipeline, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(pipeline, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tidy := exec.Command("go", "mod", "tidy")
	tidy.Dir = pipeline
	if out, err := tidy.CombinedOutput(); err != nil {
		t.Fatalf("tidy: %v: %s", err, out)
	}
	for _, args := range [][]string{{"init", "--bare", filepath.Join(filepath.Dir(s.WorkDir), "remote")}, {"init", s.WorkDir}, {"-C", s.WorkDir, "add", "."}, {"-C", s.WorkDir, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-m", "fixture"}} {
		if out, err := gitenv.Command("", args...).CombinedOutput(); err != nil {
			t.Fatalf("git: %v: %s", err, out)
		}
	}
	specPath := filepath.Join(s.SessionRoot, "spec.json")
	data, _ := json.Marshal(s)
	if err := os.WriteFile(specPath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	launcher := fmt.Sprintf("#!/bin/sh\nexec %q --git-candidate %q \"$@\"\n", self, specPath)
	if err := os.WriteFile(filepath.Join(s.Bin, "sparkwing"), []byte(launcher), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.WorkDir, ".git", "hooks", "pre-push"), []byte("#!/bin/sh\nexec sparkwing version\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	var out, errs bytes.Buffer
	err = Run(ctx, s, []string{"run", "push", "--route", "local"}, nil, &out, &errs)
	if err == nil || !strings.Contains(out.String(), "not inside the candidate's protected owner") || !strings.Contains(out.String(), "installed or published tool outside the candidate wrapper") {
		t.Fatalf("separate runner refusal: %v\n%s\n%s", err, out.String(), errs.String())
	}
	if refs, err := gitenv.Command("", "--git-dir", filepath.Join(filepath.Dir(s.WorkDir), "remote"), "show-ref").CombinedOutput(); err == nil || len(refs) != 0 {
		t.Fatalf("refused hook pushed refs: %s, %v", refs, err)
	}
}
