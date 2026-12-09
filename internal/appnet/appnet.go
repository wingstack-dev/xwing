// Package appnet coordinates loopback endpoint assignments for local applications.
package appnet

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

type Store struct {
	Root   string
	Active func(sessionID, project string) (bool, error)
}

type Request struct {
	SessionID string
	EnvRoot   string
	Projects  []projectenv.Project
}

type Endpoint struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Host    string `json:"host"`
	Port    int    `json:"port"`
	URL     string `json:"url"`
}

type Plan struct {
	ID          string                       `json:"id"`
	SessionID   string                       `json:"session_id"`
	EnvRoot     string                       `json:"env_root"`
	Endpoints   []Endpoint                   `json:"endpoints"`
	Environment map[string]map[string]string `json:"environment"`
}

type declaration struct {
	Profile string                  `json:"profile"`
	App     *projectenv.Application `json:"app"`
}

// Resolve assigns ports among cooperating Xwing callers. Applications bind them
// after return; unrelated processes can still win that bind race.
func (s Store) Resolve(ctx context.Context, request Request) (Plan, error) {
	if err := ctx.Err(); err != nil {
		return Plan{}, err
	}
	if request.SessionID == "" || !filepath.IsAbs(request.EnvRoot) || s.Active == nil {
		return Plan{}, errors.New("application networking needs an environment identity, absolute root, and ownership inspection")
	}
	alive, err := environmentPresent(request.EnvRoot, request.SessionID)
	if err != nil {
		return Plan{}, err
	}
	if !alive {
		return Plan{}, errors.New("application environment is missing or archived")
	}
	declarations := map[string]declaration{}
	for _, project := range request.Projects {
		if !project.AppEnabled() {
			continue
		}
		if err := projectenv.Validate(project.Manifest); err != nil {
			return Plan{}, err
		}
		name := project.Manifest.Project
		if _, exists := declarations[name]; exists {
			return Plan{}, fmt.Errorf("duplicate application project %q", name)
		}
		declarations[name] = declaration{Profile: project.Profile, App: project.Manifest.App}
	}
	unlock, err := s.lock(ctx)
	if err != nil {
		return Plan{}, err
	}
	defer unlock()
	plans, err := s.read()
	if err != nil {
		return Plan{}, err
	}
	activeSession, err := s.Active(request.SessionID, "")
	if err != nil {
		return Plan{}, err
	}
	for id, plan := range plans {
		present, err := environmentPresent(plan.EnvRoot, id)
		if err != nil {
			continue
		}
		if present {
			continue
		}
		active, err := s.Active(id, "")
		if err != nil {
			continue
		}
		if !active {
			delete(plans, id)
		}
	}
	old := plans[request.SessionID]
	if old.SessionID != "" && old.EnvRoot != request.EnvRoot {
		return Plan{}, errors.New("application environment path differs from its existing network plan")
	}
	claimed := map[int]bool{}
	previous := map[string]Endpoint{}
	for id, plan := range plans {
		for _, endpoint := range plan.Endpoints {
			claimed[endpoint.Port] = true
			if id == request.SessionID {
				previous[endpoint.Project+"/"+endpoint.Name] = endpoint
			}
		}
	}
	result := Plan{SessionID: request.SessionID, EnvRoot: request.EnvRoot, Environment: map[string]map[string]string{}}
	var probes []net.Listener
	defer func() {
		for _, listener := range probes {
			_ = listener.Close()
		}
	}()
	projects := sortedKeys(declarations)
	for _, project := range projects {
		decl := declarations[project]
		for _, name := range sortedKeys(decl.App.Ports) {
			endpoint, exists := previous[project+"/"+name]
			if exists {
				active, err := s.Active(request.SessionID, project)
				if err != nil {
					return Plan{}, err
				}
				if !active {
					listener, err := net.Listen("tcp4", net.JoinHostPort(endpoint.Host, strconv.Itoa(endpoint.Port)))
					if err != nil {
						return Plan{}, fmt.Errorf("assigned port %d for %s/%s is occupied; stop the conflicting listener before restarting this environment: %w", endpoint.Port, project, name, err)
					}
					probes = append(probes, listener)
				}
			} else {
				listener, err := availablePort(decl.App.Ports[name].Preferred, claimed)
				if err != nil {
					return Plan{}, err
				}
				probes = append(probes, listener)
				port := listener.Addr().(*net.TCPAddr).Port
				endpoint = Endpoint{Project: project, Name: name, Host: "127.0.0.1", Port: port, URL: "http://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(port))}
				claimed[port] = true
			}
			result.Endpoints = append(result.Endpoints, endpoint)
		}
	}
	lookup := map[string]Endpoint{}
	for _, endpoint := range result.Endpoints {
		lookup[endpoint.Project+"/"+endpoint.Name] = endpoint
	}
	for _, project := range projects {
		decl := declarations[project]
		values := map[string]string{}
		for name, port := range decl.App.Ports {
			if port.Env != "" {
				values[port.Env] = strconv.Itoa(lookup[project+"/"+name].Port)
			}
		}
		for name, binding := range decl.App.Env {
			if binding.Literal != nil {
				values[name] = *binding.Literal
				continue
			}
			target := binding.Project
			if target == "" {
				target = project
			}
			endpoint, ok := lookup[target+"/"+binding.Port]
			if !ok {
				return Plan{}, fmt.Errorf("application %s variable %s references unavailable endpoint %s/%s", project, name, target, binding.Port)
			}
			switch binding.Value {
			case "host":
				values[name] = endpoint.Host
			case "port":
				values[name] = strconv.Itoa(endpoint.Port)
			case "url":
				values[name] = endpoint.URL
			}
		}
		result.Environment[project] = values
	}
	encoded, err := json.Marshal(struct {
		Endpoints    []Endpoint
		Declarations map[string]declaration
	}{result.Endpoints, declarations})
	if err != nil {
		return Plan{}, err
	}
	digest := sha256.Sum256(encoded)
	result.ID = hex.EncodeToString(digest[:])
	if old.ID != result.ID {
		if activeSession {
			return Plan{}, errors.New("application networking changed while a run is active; stop the environment's applications before resolving a new plan")
		}
	}
	plans[request.SessionID] = result
	if err := s.write(plans); err != nil {
		return Plan{}, err
	}
	return result, nil
}

func availablePort(preferred int, claimed map[int]bool) (net.Listener, error) {
	if preferred > 0 && !claimed[preferred] {
		if listener, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(preferred))); err == nil {
			return listener, nil
		}
	}
	for range 128 {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		if !claimed[listener.Addr().(*net.TCPAddr).Port] {
			return listener, nil
		}
		_ = listener.Close()
	}
	return nil, errors.New("could not assign an unclaimed application port")
}

func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
