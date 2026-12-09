package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/apprun"
	"github.com/wingstack-dev/xwing/internal/env"
)

func configuredApplicationFixture(t *testing.T, brokenPeer bool) (string, []string) {
	t.Helper()
	bin := buildXwing(t)
	t.Setenv("XWING_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XWING_SOURCE_DIR", t.TempDir())
	for _, name := range []string{"PORT", "PEER", "HOST"} {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	server := filepath.Join(dir, "server.go")
	code := `package main
import("encoding/json";"net/http";"os";"fmt")
func main(){
 values:=map[string]string{"peer":os.Getenv("PEER"),"port":os.Getenv("PORT")}
 if len(os.Args)>1 { json.NewEncoder(os.Stdout).Encode(values);return }
 http.HandleFunc("/",func(w http.ResponseWriter,r *http.Request){json.NewEncoder(w).Encode(values)})
 if err:=http.ListenAndServe("127.0.0.1:"+os.Getenv("PORT"),nil);err!=nil {fmt.Fprintln(os.Stderr,err);os.Exit(1)}
}`
	if err := os.WriteFile(server, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	helper := filepath.Join(dir, "server")
	if out, err := exec.Command("go", "build", "-o", helper, server).CombinedOutput(); err != nil {
		t.Fatalf("build application fixture: %v: %s", err, out)
	}
	var sources []string
	for index, name := range []string{"a", "b"} {
		source := initWorkspaceRepo(t, filepath.Join(t.TempDir(), name))
		peer := "b"
		profiles, appProfile := "local", "local"
		if index == 1 {
			peer = "a"
			profiles, appProfile = "dev, local", "dev"
		}
		runner := helper
		if brokenPeer && index == 1 {
			runner = "xwing-fixture-missing-executable"
		}
		manifest := fmt.Sprintf(`project: %s
profiles: [%s]
variables:
  PORT: {secret: false, required: true}
  PEER: {secret: false, required: true}
commands:
  run: {argv: [%q]}
  build: {argv: [%q, build]}
app:
  profiles: [%s]
  ports:
    http: {env: PORT}
  env:
    PEER: {project: %s, port: http, value: url}
`, name, profiles, runner, helper, appProfile, peer)
		if err := os.WriteFile(filepath.Join(source, ".xwing-env.yaml"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		config := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), name)
		if err := os.MkdirAll(config, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(config, ".env-local"), []byte("PEER=http://stale.invalid\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		gitForEnvCLI(t, source, "add", ".xwing-env.yaml")
		gitForEnvCLI(t, source, "commit", "-m", "configured applications")
		sources = append(sources, source)
	}
	return bin, sources
}

func applicationEnvironment(t *testing.T, bin, name string, sources []string) env.Session {
	t.Helper()
	session, _, err := env.CreateSession(name, "", env.FreshnessOff, env.PublishedDeny)
	if err != nil {
		t.Fatal(err)
	}
	for _, source := range sources {
		session, _, err = env.AddRepository(session.ID, source, name, "main")
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if out, err := applicationCLI(t, bin, "app", "stop", "--session", session.ID, "--all"); err != nil {
			t.Errorf("stop applications: %v: %s", err, out)
		}
	})
	return session
}

func applicationRecords(t *testing.T, output []byte) map[string]apprun.Record {
	t.Helper()
	records := map[string]apprun.Record{}
	for _, line := range strings.Split(string(output), "\n") {
		if line == "" {
			continue
		}
		var record apprun.Record
		if err := json.Unmarshal([]byte(line), &record); err != nil || record.ID == "" {
			t.Fatalf("invalid application output: %s", line)
		}
		if record.Project == "" {
			record.Project = record.Repo
		}
		records[record.Project] = record
	}
	return records
}

func TestConfiguredApplicationsConnectAndReusePortsAcrossRuns(t *testing.T) {
	bin, sources := configuredApplicationFixture(t, false)
	first := applicationEnvironment(t, bin, "first", sources)
	preview := exec.Command(bin, "app", "run", "--dry-run")
	preview.Dir = env.SessionPath(first.ID)
	if out, err := preview.CombinedOutput(); err != nil || !strings.Contains(string(out), "allocate on execution") {
		t.Fatalf("application preview: %v: %s", err, out)
	}
	for _, name := range []string{"appnet", "runs", "candidates"} {
		if _, err := os.Stat(filepath.Join(env.Home(), name)); !os.IsNotExist(err) {
			t.Fatalf("preview created %s state: %v", name, err)
		}
	}
	manifestPath := filepath.Join(first.Repositories[0].Path, ".xwing-env.yaml")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	missing := strings.Replace(string(manifest), "variables:\n", "variables:\n  XWING_FIXTURE_REQUIRED_SECRET: {secret: true, required: true}\n", 1)
	if err := os.WriteFile(manifestPath, []byte(missing), 0o644); err != nil {
		t.Fatal(err)
	}
	invalidPreview := exec.Command(bin, "app", "run", "--session", first.ID, "--dry-run")
	if out, err := invalidPreview.CombinedOutput(); err == nil || !strings.Contains(string(out), "missing required variables") {
		t.Fatalf("preview accepted missing credentials: %v: %s", err, out)
	}
	if err := os.WriteFile(manifestPath, manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	start := func(session env.Session) map[string]apprun.Record {
		t.Helper()
		cmd := exec.Command(bin, "app", "run")
		cmd.Dir = env.SessionPath(session.ID)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("start configured applications: %v: %s", err, out)
		}
		records := applicationRecords(t, out)
		if len(records) != 2 || records["a"].NetworkPlan == "" || records["a"].NetworkPlan != records["b"].NetworkPlan {
			t.Fatalf("incomplete application group: %s", out)
		}
		return records
	}
	runs := start(first)
	client := http.Client{Timeout: time.Second}
	for name, run := range runs {
		peer := "a"
		if name == "a" {
			peer = "b"
		}
		deadline := time.Now().Add(5 * time.Second)
		for {
			response, err := client.Get(run.URLs["http"])
			if err == nil {
				var values map[string]string
				err = json.NewDecoder(response.Body).Decode(&values)
				response.Body.Close()
				if err != nil || values["peer"] != runs[peer].URLs["http"] {
					t.Fatalf("application %s has incorrect peer: %v %v", name, values, err)
				}
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("application %s did not listen: %v", name, err)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	reused := start(first)
	if reused["a"].ID != runs["a"].ID || reused["b"].ID != runs["b"].ID {
		t.Fatal("repeated run replaced active applications")
	}
	out, err := applicationCLI(t, bin, "app", "build", "--session", first.ID, "--repo", "a", "-o", "plain")
	var built map[string]string
	if err != nil || json.Unmarshal(out, &built) != nil || built["peer"] != runs["b"].URLs["http"] {
		t.Fatalf("build used different endpoints: %v: %s", err, out)
	}
	second := applicationEnvironment(t, bin, "second", sources)
	other := start(second)
	for _, run := range runs {
		for _, next := range other {
			if run.URLs["http"] == next.URLs["http"] {
				t.Fatal("environments shared a port")
			}
		}
	}
	if out, err := applicationCLI(t, bin, "app", "stop", "--session", first.ID, "--all"); err != nil {
		t.Fatalf("stop first environment: %v: %s", err, out)
	}
	restarted := start(first)
	if restarted["a"].URLs["http"] != runs["a"].URLs["http"] || restarted["a"].ID == runs["a"].ID {
		t.Fatal("restart did not preserve endpoints with a new run identity")
	}
	conflict := exec.Command(bin, "app", "run", "--session", first.ID)
	conflict.Env = append(os.Environ(), "PORT=1")
	if out, err := conflict.CombinedOutput(); err == nil || !strings.Contains(string(out), "conflicting environment override") {
		t.Fatalf("ambient override changed automatic ports: %v: %s", err, out)
	}
}

func TestConfiguredApplicationFailureStopsOnlyNewPeers(t *testing.T) {
	bin, sources := configuredApplicationFixture(t, true)
	session := applicationEnvironment(t, bin, "failure", sources)
	if out, err := applicationCLI(t, bin, "app", "run", "--session", session.ID); err == nil {
		t.Fatalf("missing executable succeeded: %s", out)
	}
	out, err := applicationCLI(t, bin, "app", "list", "--session", session.ID)
	if err != nil {
		t.Fatalf("list failed application group: %v: %s", err, out)
	}
	records := applicationRecords(t, out)
	if len(records) != 2 {
		t.Fatalf("expected both startup receipts: %s", out)
	}
	for _, record := range records {
		if record.Active() {
			t.Fatalf("failed group left an active peer: %+v", record)
		}
	}
	out, err = applicationCLI(t, bin, "app", "run", "--session", session.ID, "--repo", "a")
	if err != nil {
		t.Fatalf("start existing peer: %v: %s", err, out)
	}
	existing := applicationRecords(t, out)["a"]
	if out, err := applicationCLI(t, bin, "app", "run", "--session", session.ID); err == nil {
		t.Fatalf("missing executable succeeded on retry: %s", out)
	}
	out, err = applicationCLI(t, bin, "app", "show", "--session", session.ID, "--run", existing.ID)
	if err != nil {
		t.Fatalf("inspect existing peer: %v: %s", err, out)
	}
	if !applicationRecords(t, out)["a"].Active() {
		t.Fatal("failed group stopped a preexisting peer")
	}
}
