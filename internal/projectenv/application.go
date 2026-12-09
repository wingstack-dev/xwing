package projectenv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

type Application struct {
	Profiles []string           `json:"profiles,omitempty" yaml:"profiles,omitempty"`
	Ports    map[string]AppPort `json:"ports,omitempty" yaml:"ports,omitempty"`
	Env      map[string]Binding `json:"env,omitempty" yaml:"env,omitempty"`
}

type AppPort struct {
	Preferred int    `json:"preferred,omitempty" yaml:"preferred,omitempty"`
	Env       string `json:"env,omitempty" yaml:"env,omitempty"`
}

// Binding is either a public literal or a reference to one declared endpoint.
type Binding struct {
	Literal *string `json:"-" yaml:"-"`
	Project string  `json:"project,omitempty" yaml:"project,omitempty"`
	Port    string  `json:"port,omitempty" yaml:"port,omitempty"`
	Value   string  `json:"value,omitempty" yaml:"value,omitempty"`
}

func (b *Binding) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode && node.Tag == "!!str" {
		*b = Binding{Literal: &node.Value}
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("application binding must be a literal string or endpoint reference")
	}
	for i := 0; i < len(node.Content); i += 2 {
		switch node.Content[i].Value {
		case "project", "port", "value":
		default:
			return fmt.Errorf("unknown application binding field %q", node.Content[i].Value)
		}
	}
	type plain Binding
	var value plain
	if err := node.Decode(&value); err != nil {
		return err
	}
	*b = Binding(value)
	return nil
}

func (b Binding) MarshalYAML() (any, error) {
	if b.Literal != nil {
		return *b.Literal, nil
	}
	type plain Binding
	return plain(b), nil
}

func (b *Binding) UnmarshalJSON(data []byte) error {
	var literal string
	if json.Unmarshal(data, &literal) == nil && bytes.HasPrefix(bytes.TrimSpace(data), []byte{'"'}) {
		*b = Binding{Literal: &literal}
		return nil
	}
	type plain Binding
	var value plain
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	*b = Binding(value)
	return nil
}

func (b Binding) MarshalJSON() ([]byte, error) {
	if b.Literal != nil {
		return json.Marshal(*b.Literal)
	}
	type plain Binding
	return json.Marshal(plain(b))
}

func (p Project) AppEnabled() bool {
	if p.Manifest.App == nil {
		return false
	}
	profiles := p.Manifest.App.Profiles
	if len(profiles) == 0 {
		return p.Profile == "local"
	}
	for _, profile := range profiles {
		if profile == p.Profile {
			return true
		}
	}
	return false
}

func validateApplication(m Manifest) error {
	app := m.App
	if app == nil {
		return nil
	}
	if _, ok := m.Commands["run"]; !ok {
		return fmt.Errorf("app requires a declared run command")
	}
	profiles := app.Profiles
	if len(profiles) == 0 {
		profiles = []string{"local"}
	}
	seen := map[string]bool{}
	for _, profile := range profiles {
		found := false
		for _, declared := range m.Profiles {
			found = found || profile == declared
		}
		if !found || seen[profile] {
			return fmt.Errorf("app profile %q must name a unique declared profile", profile)
		}
		seen[profile] = true
	}
	public := func(name string) error {
		variable, ok := m.Variables[name]
		if !validName(name) || !ok || variable.Secret == nil || *variable.Secret {
			return fmt.Errorf("application variable %q must be declared non-secret", name)
		}
		return nil
	}
	used := map[string]bool{}
	for name, port := range app.Ports {
		if !component.MatchString(name) || port.Preferred < 0 || port.Preferred > 65535 {
			return fmt.Errorf("invalid application port %q", name)
		}
		if port.Env != "" {
			if err := public(port.Env); err != nil {
				return err
			}
			if used[port.Env] {
				return fmt.Errorf("application variable %q has multiple port bindings", port.Env)
			}
			used[port.Env] = true
		}
	}
	for name, binding := range app.Env {
		if err := public(name); err != nil {
			return err
		}
		if used[name] {
			return fmt.Errorf("application variable %q has multiple bindings", name)
		}
		if binding.Literal != nil {
			if strings.ContainsRune(*binding.Literal, 0) || binding.Project != "" || binding.Port != "" || binding.Value != "" {
				return fmt.Errorf("invalid literal binding for %s", name)
			}
			continue
		}
		if !component.MatchString(binding.Port) || (binding.Project != "" && !component.MatchString(binding.Project)) {
			return fmt.Errorf("invalid endpoint reference for %s", name)
		}
		if binding.Value != "port" && binding.Value != "host" && binding.Value != "url" {
			return fmt.Errorf("binding %s value must be port, host, or url", name)
		}
		if binding.Project == "" || binding.Project == m.Project {
			if _, ok := app.Ports[binding.Port]; !ok {
				return fmt.Errorf("binding %s references unknown local port %q", name, binding.Port)
			}
		}
	}
	return nil
}
