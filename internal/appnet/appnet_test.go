package appnet

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

func fixture(t *testing.T) (Store, func(string) Request) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store := Store{Root: filepath.Join(root, "network"), Active: func(string, string) (bool, error) { return false, nil }}
	return store, func(id string) Request {
		path := filepath.Join(root, id)
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, ".xwing"), []byte("id: "+id+"\nstatus: ready\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		public := false
		project := projectenv.Project{Profile: "local", Manifest: projectenv.Manifest{Project: "api", Profiles: []string{"local", "prod"}, Commands: map[string]projectenv.Command{"run": {Argv: []string{"app"}}}, Variables: map[string]projectenv.Variable{"PORT": {Secret: &public}}, App: &projectenv.Application{Ports: map[string]projectenv.AppPort{"http": {Env: "PORT"}}}}}
		return Request{SessionID: id, EnvRoot: path, Projects: []projectenv.Project{project}}
	}
}

func TestConcurrentEnvironmentsAndStableRestart(t *testing.T) {
	s, newRequest := fixture(t)
	requests := make([]Request, 8)
	for i := range requests {
		requests[i] = newRequest(fmt.Sprintf("env-%d", i))
	}
	plans := make([]Plan, len(requests))
	errorsFound := make([]error, len(requests))
	var wait sync.WaitGroup
	for i := range requests {
		wait.Add(1)
		go func() { defer wait.Done(); plans[i], errorsFound[i] = s.Resolve(context.Background(), requests[i]) }()
	}
	wait.Wait()
	ports := map[int]bool{}
	for i, plan := range plans {
		if errorsFound[i] != nil {
			t.Fatal(errorsFound[i])
		}
		port := plan.Endpoints[0].Port
		if ports[port] {
			t.Fatalf("duplicate port %d", port)
		}
		ports[port] = true
		again, err := s.Resolve(context.Background(), requests[i])
		if err != nil {
			t.Fatal(err)
		}
		if again.ID != plan.ID || again.Endpoints[0].Port != port {
			t.Fatal("restart changed assignment")
		}
	}
}

func TestBindingsResolvePeerURLAndCORS(t *testing.T) {
	s, newRequest := fixture(t)
	request := newRequest("system")
	api := &request.Projects[0].Manifest
	public := false
	api.Variables["ALLOWED_ORIGINS"] = projectenv.Variable{Secret: &public}
	api.App.Env = map[string]projectenv.Binding{"ALLOWED_ORIGINS": {Project: "web", Port: "http", Value: "url"}}
	web := projectenv.Project{Profile: "local", Manifest: projectenv.Manifest{Project: "web", Profiles: []string{"local", "prod"}, Commands: map[string]projectenv.Command{"run": {Argv: []string{"next"}}}, Variables: map[string]projectenv.Variable{"PORT": {Secret: &public}, "NEXT_PUBLIC_BACKEND_URL": {Secret: &public}}, App: &projectenv.Application{Ports: map[string]projectenv.AppPort{"http": {Env: "PORT"}}, Env: map[string]projectenv.Binding{"NEXT_PUBLIC_BACKEND_URL": {Project: "api", Port: "http", Value: "url"}}}}}
	request.Projects = append(request.Projects, web)
	plan, err := s.Resolve(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Environment["api"]["ALLOWED_ORIGINS"] != "http://127.0.0.1:"+plan.Environment["web"]["PORT"] || plan.Environment["web"]["NEXT_PUBLIC_BACKEND_URL"] != "http://127.0.0.1:"+plan.Environment["api"]["PORT"] {
		t.Fatalf("inconsistent links: %+v", plan)
	}
	request.Projects[1].Profile = "prod"
	if _, err := s.Resolve(context.Background(), request); err == nil {
		t.Fatal("reference to disabled peer accepted")
	}
}

func TestConcurrentResolutionOfOneEnvironmentKeepsOnePlan(t *testing.T) {
	s, newRequest := fixture(t)
	request := newRequest("system")
	results := make(chan Plan, 4)
	failures := make(chan error, 4)
	var wait sync.WaitGroup
	for range 4 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			plan, err := s.Resolve(context.Background(), request)
			results <- plan
			failures <- err
		}()
	}
	wait.Wait()
	close(results)
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	var id string
	for plan := range results {
		if id != "" && plan.ID != id {
			t.Fatal("concurrent requests changed environment assignments")
		}
		id = plan.ID
	}
	s.Active = func(string, string) (bool, error) { return false, errors.New("ownership unknown") }
	if _, err := s.Resolve(context.Background(), request); err == nil {
		t.Fatal("unknown ownership accepted for existing plan")
	}
}

func TestOccupiedPortsAreNotTakenOrSilentlyChanged(t *testing.T) {
	s, newRequest := fixture(t)
	foreign, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Close()
	request := newRequest("system")
	port := foreign.Addr().(*net.TCPAddr).Port
	request.Projects[0].Manifest.App.Ports["http"] = projectenv.AppPort{Preferred: port, Env: "PORT"}
	plan, err := s.Resolve(context.Background(), request)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Endpoints[0].Port == port {
		t.Fatal("assigned existing listener")
	}
	occupied, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(plan.Endpoints[0].Port)))
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	if _, err := s.Resolve(context.Background(), request); err == nil || !strings.Contains(err.Error(), "occupied") {
		t.Fatalf("conflicting stable port changed: %v", err)
	}
	s.Active = func(_, project string) (bool, error) { return project == "api" || project == "", nil }
	again, err := s.Resolve(context.Background(), request)
	if err != nil || again.ID != plan.ID {
		t.Fatalf("owned active assignment rejected: %v", err)
	}
	public := false
	request.Projects[0].Manifest.Variables["MODE"] = projectenv.Variable{Secret: &public}
	literal := "changed"
	request.Projects[0].Manifest.App.Env = map[string]projectenv.Binding{"MODE": {Literal: &literal}}
	if _, err := s.Resolve(context.Background(), request); err == nil || !strings.Contains(err.Error(), "changed while") {
		t.Fatalf("active plan changed: %v", err)
	}
}

func TestPruneRequiresRetiredEnvironmentAndKnownInactiveOwnership(t *testing.T) {
	s, newRequest := fixture(t)
	old := newRequest("old")
	if _, err := s.Resolve(context.Background(), old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old.EnvRoot, ".xwing"), []byte("id: old\nstatus: archived\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	current := newRequest("current")
	s.Active = func(id, _ string) (bool, error) {
		if id == "old" {
			return false, errors.New("ownership unknown")
		}
		return false, nil
	}
	if _, err := s.Resolve(context.Background(), current); err != nil {
		t.Fatalf("uncertain archive blocked an unrelated environment: %v", err)
	}
	retained, err := s.read()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := retained["old"]; !ok {
		t.Fatal("unknown archive ownership pruned")
	}
	s.Active = func(id, _ string) (bool, error) { return id == "old", nil }
	if _, err := s.Resolve(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	plans, err := s.read()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := plans["old"]; !ok {
		t.Fatal("live retired plan pruned")
	}
	s.Active = func(string, string) (bool, error) { return false, nil }
	if _, err := s.Resolve(context.Background(), current); err != nil {
		t.Fatal(err)
	}
	plans, err = s.read()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := plans["old"]; ok {
		t.Fatal("inactive archive claim retained")
	}
}

func TestNetworkLockRespectsCancellation(t *testing.T) {
	s, newRequest := fixture(t)
	request := newRequest("system")
	unlock, err := s.lock(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := s.Resolve(ctx, request); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked lock ignored cancellation: %v", err)
	}
}
