//go:build linux || darwin

package toolruntime

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestNativeCandidateRuntimes(t *testing.T) {
	bitwing, sparkwing, sdk := os.Getenv("XWING_TEST_BITWING"), os.Getenv("XWING_TEST_SPARKWING"), os.Getenv("XWING_TEST_SPARKWING_SDK")
	if bitwing == "" || sparkwing == "" || sdk == "" {
		t.Skip("set XWING_TEST_BITWING, XWING_TEST_SPARKWING and matching XWING_TEST_SPARKWING_SDK")
	}
	for _, path := range []string{bitwing, sparkwing, sdk} {
		if !filepath.IsAbs(path) {
			t.Fatal("native fixture paths must be absolute")
		}
	}
	t.Setenv("AWS_ACCESS_KEY_ID", "must-not-inherit")
	t.Setenv("BITWING_DB", "/must-not-write-production-ledger")
	t.Setenv("SPARKWING_CONTROLLER_URL", "http://127.0.0.1:1")
	t.Setenv("SPARKWING_WINGD_BIN", "/must-not-start-production-daemon")
	first := fixture(t, "bitwing", "exit 0\n")
	first.Binary = bitwing
	var out, errs bytes.Buffer
	if err := Run(context.Background(), first, []string{"ticket", "create", "-t", "candidate-private-ticket", "-o", "json"}, nil, &out, &errs); err != nil {
		t.Fatalf("create private ticket: %v\n%s", err, errs.String())
	}
	if !strings.Contains(out.String(), "candidate-private-ticket") {
		t.Fatalf("ticket response %s", out.String())
	}
	second := fixture(t, "bitwing", "exit 0\n")
	second.Binary = bitwing
	out.Reset()
	errs.Reset()
	if err := Run(context.Background(), second, []string{"ticket", "list", "-o", "json"}, nil, &out, &errs); err != nil {
		t.Fatalf("read second ledger: %v\n%s", err, errs.String())
	}
	if strings.Contains(out.String(), "candidate-private-ticket") {
		t.Fatal("ticket leaked between runtimes")
	}
	marker := filepath.Join(first.SessionRoot, "host-cron-called")
	stub := filepath.Join(first.Bin, "crontab")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\nprintf invoked > '"+strings.ReplaceAll(marker, "'", "'\\''")+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Run(context.Background(), first, []string{"chore", "scheduler", "adapter", "install", "--adapter", "cron", "--schedule", "* * * * *", "--exec", "/bin/true"}, nil, io.Discard, io.Discard); err == nil {
		t.Fatal("native host cron adapter was accepted")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatal("native host cron adapter called crontab")
	}

	s := fixture(t, "sparkwing", "exit 0\n")
	s.Binary = sparkwing
	s.WorkDir = t.TempDir()
	pipeline := filepath.Join(s.WorkDir, ".sparkwing")
	files := map[string]string{
		"go.mod":         fmt.Sprintf("module candidate-pipelines\n\ngo 1.26.0\n\nrequire github.com/sparkwing-dev/sparkwing v0.0.0\nreplace github.com/sparkwing-dev/sparkwing => %s\n", sdk),
		"main.go":        "package main\nimport (\"github.com/sparkwing-dev/sparkwing/pkg/runner\"; _ \"candidate-pipelines/jobs\")\nfunc main(){runner.Main()}\n",
		"sparkwing.yaml": "pipelines:\n  - name: smoke\n    entrypoint: Smoke\n  - name: slow\n    entrypoint: Slow\n",
		"jobs/smoke.go": `package jobs
import("context";"fmt";"os";"path/filepath";"time";sw "github.com/sparkwing-dev/sparkwing/sparkwing")
type Smoke struct{sw.Base}
func(Smoke) Plan(_ context.Context,p *sw.Plan,_ sw.NoInputs,_ sw.RunContext)error{
sw.Job(p,"proof",func(ctx context.Context)error{
if os.Getenv("AWS_ACCESS_KEY_ID")!=""{return fmt.Errorf("credential inherited")}
return os.WriteFile(filepath.Join(os.Getenv("SPARKWING_HOME"),"proof.txt"),[]byte("private pipeline ran"),0600)
}).Inline();return nil}
type Slow struct{sw.Base}
func(Slow) Plan(_ context.Context,p *sw.Plan,_ sw.NoInputs,_ sw.RunContext)error{
sw.Job(p,"wait",func(ctx context.Context)error{if err:=os.WriteFile(filepath.Join(os.Getenv("SPARKWING_HOME"),"slow-started"),nil,0600);err!=nil{return err};select{case<-ctx.Done():return ctx.Err();case<-time.After(time.Minute):return nil}}).Inline();return nil}
func init(){sw.Register[sw.NoInputs]("smoke",func()sw.Pipeline[sw.NoInputs]{return &Smoke{}});sw.Register[sw.NoInputs]("slow",func()sw.Pipeline[sw.NoInputs]{return &Slow{}})}
`,
	}
	for name, body := range files {
		p := filepath.Join(pipeline, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "mod", "tidy")
	cmd.Dir = pipeline
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("prepare synthetic SDK module: %v\n%s", err, data)
	}
	d, err := Describe(s)
	if err != nil {
		t.Fatal(err)
	}
	if d.GoBinary == "" || d.GoCache == "" || d.GoModuleCache == "" {
		t.Fatalf("missing concrete Go paths: %+v", d)
	}
	t.Logf("shared Go binary=%s cache=%s modules=%s", d.GoBinary, d.GoCache, d.GoModuleCache)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	out.Reset()
	errs.Reset()
	if err := Run(ctx, s, []string{"run", "smoke"}, nil, &out, &errs); err != nil {
		t.Fatalf("real private foreground run: %v\nstdout: %s\nstderr: %s", err, out.String(), errs.String())
	}
	if data, err := os.ReadFile(filepath.Join(d.ToolHome, "proof.txt")); err != nil || string(data) != "private pipeline ran" {
		t.Fatalf("pipeline proof: %q %v", data, err)
	}
	if err := Stop(s); err != nil {
		t.Fatal(err)
	}
	otherProject := s
	otherProject.WorkDir = t.TempDir()
	otherPipeline := filepath.Join(otherProject.WorkDir, ".sparkwing")
	if err := os.CopyFS(otherPipeline, os.DirFS(pipeline)); err != nil {
		t.Fatal(err)
	}
	otherJob := strings.ReplaceAll(files["jobs/smoke.go"], "private pipeline ran", "second project pipeline ran")
	if err := os.WriteFile(filepath.Join(otherPipeline, "jobs", "smoke.go"), []byte(otherJob), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errs.Reset()
	if err := Run(ctx, otherProject, []string{"run", "smoke"}, nil, &out, &errs); err != nil {
		t.Fatalf("same candidate in second project: %v\n%s\n%s", err, out.String(), errs.String())
	}
	if data, err := os.ReadFile(filepath.Join(d.ToolHome, "proof.txt")); err != nil || string(data) != "second project pipeline ran" {
		t.Fatalf("second project was not selected: %q %v", data, err)
	}
	out.Reset()
	errs.Reset()
	if err := Run(ctx, s, []string{"runs", "last", "-o", "json"}, nil, &out, &errs); err != nil {
		t.Fatalf("inspect persisted private run: %v\n%s", err, errs.String())
	}
	if !strings.Contains(out.String(), "smoke") {
		t.Fatalf("missing persisted smoke run: %s", out.String())
	}
	for _, mode := range []string{"interrupt", "daemon-death"} {
		t.Run(mode, func(t *testing.T) {
			_ = os.Remove(filepath.Join(d.ToolHome, "slow-started"))
			interrupt, stop := context.WithTimeout(context.Background(), 30*time.Second)
			defer stop()
			finished := make(chan error, 1)
			go func() { finished <- Run(interrupt, s, []string{"run", "slow"}, nil, io.Discard, io.Discard) }()
			deadline := time.Now().Add(20 * time.Second)
			for {
				if _, err := os.Stat(filepath.Join(d.ToolHome, "slow-started")); err == nil {
					break
				}
				if time.Now().After(deadline) {
					stop()
					<-finished
					t.Fatal("slow job did not start")
				}
				time.Sleep(20 * time.Millisecond)
			}
			if mode == "interrupt" {
				stop()
			} else {
				pid := ownedDaemonPID(s)
				if pid == 0 {
					stop()
					<-finished
					t.Fatal("owned daemon identity missing")
				}
				process, err := os.FindProcess(pid)
				if err != nil {
					t.Fatal(err)
				}
				if err := process.Signal(syscall.SIGTERM); err != nil {
					t.Fatal(err)
				}
			}
			err := <-finished
			if err == nil {
				t.Fatal("interrupted run succeeded")
			}
			if mode == "daemon-death" && !strings.Contains(err.Error(), "owned candidate daemon exited") {
				t.Fatalf("daemon failure not reported: %v", err)
			}
			if err := Stop(s); err != nil {
				t.Fatalf("daemon remained after %s: %v", mode, err)
			}
		})
	}
}
