// Package projectenv resolves project profiles without executing configuration.
package projectenv

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/wingstack-dev/xwing/internal/gitenv"
)

const (
	ManifestName       = ".xwing-env.yaml"
	LegacyManifestName = ".xwing-env.json"
	StateName          = "XWING_PROJECT_ENV_STATE"
	secretFileMode     = 0o600
	envFilePrefix      = ".env-"
	envLoadName        = ".env-load"
)

var (
	identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	component  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

type Variable struct {
	Required bool    `json:"required,omitempty" yaml:"required,omitempty"`
	Secret   *bool   `json:"secret,omitempty" yaml:"secret,omitempty"`
	Default  *string `json:"default,omitempty" yaml:"default,omitempty"`
}
type Service struct {
	URL      string `json:"url,omitempty" yaml:"url,omitempty"`
	PortEnv  string `json:"port_env,omitempty" yaml:"port_env,omitempty"`
	Audience string `json:"audience,omitempty" yaml:"audience,omitempty"`
}

// Tool declares a repository-owned installer and an optional runtime profile.
type Tool struct {
	Install []string `json:"install" yaml:"install"`
	Runtime string   `json:"runtime,omitempty" yaml:"runtime,omitempty"`
}

type Manifest struct {
	Generated []string            `json:"generated,omitempty" yaml:"generated,omitempty"`
	App       *Application        `json:"app,omitempty" yaml:"app,omitempty"`
	Landing   *LandingPolicy      `json:"landing,omitempty" yaml:"landing,omitempty"`
	Tools     map[string]Tool     `json:"tools,omitempty" yaml:"tools,omitempty"`
	Commands  map[string]Command  `json:"commands,omitempty" yaml:"commands,omitempty"`
	Project   string              `json:"project" yaml:"project"`
	Profiles  []string            `json:"profiles" yaml:"profiles"`
	Variables map[string]Variable `json:"variables,omitempty" yaml:"variables,omitempty"`
	Services  map[string]Service  `json:"services,omitempty" yaml:"services,omitempty"`
}
type Project struct {
	Path, Dir, Profile string
	Manifest           Manifest
}
type Value struct {
	Kind    string  `json:"kind"`
	Name    string  `json:"name"`
	Source  string  `json:"source"`
	Set     bool    `json:"set"`
	Missing bool    `json:"missing"`
	Secret  bool    `json:"secret"`
	Value   *string `json:"value,omitempty"`
}
type Resolution struct {
	Values    map[string]string
	Before    map[string]string
	Variables []Value
}

func ConfigRoot() string {
	if p := os.Getenv("XDG_CONFIG_HOME"); p != "" {
		return p
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".config")
}

func RepoConfigDir(repo string) (string, error) {
	if !component.MatchString(repo) {
		return "", fmt.Errorf("invalid project name %q", repo)
	}
	return filepath.Join(ConfigRoot(), repo), nil
}

func Open(path, repo, profile string) (Project, error) {
	if path == "" {
		path = "."
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return Project{}, err
	}
	m, err := loadManifest(abs)
	if err != nil {
		return Project{}, err
	}
	return openManifest(abs, repo, profile, m)
}

// OpenSnapshot resolves a project from an immutable manifest supplied by the caller.
func OpenSnapshot(path, profile string, data []byte) (Project, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Project{}, err
	}
	m, err := parseManifest(data)
	if err != nil {
		return Project{}, err
	}
	return openManifest(abs, "", profile, m)
}

func openManifest(abs, repo, profile string, m Manifest) (Project, error) {

	if repo != "" {
		if m.Project != "" && m.Project != repo {
			return Project{}, fmt.Errorf("--repo %q differs from manifest project %q", repo, m.Project)
		}
		m.Project = repo
	}
	if m.Project == "" {
		out, e := gitenv.Command(abs, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
		if e == nil {
			m.Project = filepath.Base(filepath.Dir(strings.TrimSpace(string(out))))
		} else {
			m.Project = filepath.Base(abs)
		}
	}
	if len(m.Profiles) == 0 {
		m.Profiles = []string{"local"}
	}
	for name, tool := range m.Tools {
		if tool.Runtime == "" {
			tool.Runtime = "build-only"
			m.Tools[name] = tool
		}
	}
	if err := Validate(m); err != nil {
		return Project{}, err
	}
	if profile == "" {
		profile = m.Profiles[0]
	}
	found := false
	for _, v := range m.Profiles {
		found = found || profile == v
	}
	if !found {
		return Project{}, fmt.Errorf("unknown profile %q; valid profiles: %s", profile, strings.Join(m.Profiles, ", "))
	}
	dir, _ := RepoConfigDir(m.Project)
	return Project{abs, dir, profile, m}, nil
}

func Validate(m Manifest) error {
	if !component.MatchString(m.Project) {
		return fmt.Errorf("invalid project name %q", m.Project)
	}
	if err := validateApplication(m); err != nil {
		return err
	}
	if err := validateLanding(m); err != nil {
		return err
	}
	for _, output := range m.Generated {
		if !exactOutputPath(output) {
			return fmt.Errorf("generated directory %q must be an exact repository-relative path without globs", output)
		}
	}
	for name, command := range m.Commands {
		if _, err := validateCommand(name, command); err != nil {
			return err
		}
	}
	for name, tool := range m.Tools {
		if !regexp.MustCompile(`^[a-z][a-z0-9-]*$`).MatchString(name) {
			return fmt.Errorf("invalid tool name %q", name)
		}
		if len(tool.Install) == 0 || strings.TrimSpace(tool.Install[0]) == "" {
			return fmt.Errorf("tool %s needs an install argv array", name)
		}
		for _, arg := range tool.Install {
			if strings.ContainsRune(arg, 0) {
				return fmt.Errorf("tool %s install contains NUL", name)
			}
		}
		if tool.Runtime != "" && !component.MatchString(tool.Runtime) {
			return fmt.Errorf("tool %s needs a named runtime profile", name)
		}
	}
	seen := map[string]bool{}
	for _, p := range m.Profiles {
		if !component.MatchString(p) || seen[p] {
			return fmt.Errorf("invalid or duplicate profile %q", p)
		}
		seen[p] = true
	}
	for k, v := range m.Variables {
		if !validName(k) {
			return fmt.Errorf("unsupported variable %q", k)
		}
		if v.Default != nil && (v.Secret == nil || *v.Secret) {
			return fmt.Errorf("secret %s cannot have a tracked default; declare secret:false only for public configuration", k)
		}
	}
	for name, s := range m.Services {
		if s.PortEnv != "" {
			v, ok := m.Variables[s.PortEnv]
			if !ok || v.Secret == nil || *v.Secret {
				return fmt.Errorf("service %s port_env must name a declared non-secret variable", name)
			}
		}
		if s.Audience != "" && s.Audience != "server" && s.Audience != "browser" {
			return fmt.Errorf("service %s audience must be server or browser", name)
		}
	}
	return nil
}

func validName(k string) bool {
	return identifier.MatchString(k) && k != StateName && k != "BASH_ENV" && k != "ENV" && k != "SHELLOPTS" && k != "BASHOPTS"
}

func ReadFile(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 4096), 1024*1024)
	line := 0
	for s.Scan() {
		line++
		v := strings.TrimSpace(s.Text())
		if v == "" || strings.HasPrefix(v, "#") {
			continue
		}
		v = strings.TrimPrefix(v, "export ")
		k, val, ok := strings.Cut(v, "=")
		k = strings.TrimSpace(k)
		val = strings.TrimSpace(val)
		if !ok || !validName(k) {
			return nil, fmt.Errorf("%s:%d: expected NAME=value (shell commands are not supported)", path, line)
		}
		if strings.HasPrefix(val, "'") || strings.HasPrefix(val, `"`) {
			q := val[0]
			for len(val) < 2 || val[len(val)-1] != q {
				if !s.Scan() {
					return nil, fmt.Errorf("%s:%d: unmatched quote", path, line)
				}
				line++
				val += "\n" + s.Text()
			}
			val = val[1 : len(val)-1]
		}
		// safety: literal values cannot execute credential-file command substitutions.
		if strings.ContainsRune(val, 0) {
			return nil, fmt.Errorf("%s:%d: NUL is not supported", path, line)
		}
		out[k] = val
	}
	return out, s.Err()
}

func Environment(env []string) map[string]string {
	m := map[string]string{}
	for _, s := range env {
		k, v, ok := strings.Cut(s, "=")
		if ok {
			m[k] = v
		}
	}
	return m
}

func (p Project) Resolve(ambient map[string]string) (Resolution, error) {
	before, err := Restore(ambient)
	if err != nil {
		return Resolution{}, err
	}
	values := map[string]string{}
	sources := map[string]string{}
	decl := map[string]Variable{}
	for k, v := range p.Manifest.Variables {
		decl[k] = v
		if v.Default != nil {
			values[k] = *v.Default
			sources[k] = "default"
		}
	}
	for _, file := range []string{".env-local", ".env-" + p.Profile + "-overrides"} {
		path := filepath.Join(p.Dir, file)
		items, e := ReadFile(path)
		if e != nil {
			return Resolution{}, e
		}
		for k, v := range items {
			values[k] = v
			sources[k] = path
			if _, ok := decl[k]; !ok {
				decl[k] = Variable{}
			}
		}
	}
	keys := make([]string, 0, len(decl))
	for k := range decl {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	res := Resolution{Values: values, Before: before}
	for _, k := range keys {
		if v, ok := before[k]; ok {
			values[k] = v
			sources[k] = "environment"
		}
		v, ok := values[k]
		d := decl[k]
		row := Value{Kind: "variable", Name: k, Source: sources[k], Set: ok, Missing: d.Required && (!ok || v == ""), Secret: d.Secret == nil || *d.Secret}
		if row.Source == "" {
			row.Source = "missing"
		}
		if ok && !row.Secret {
			copy := v
			row.Value = &copy
		}
		res.Variables = append(res.Variables, row)
	}
	return res, nil
}

func (r Resolution) Check() error {
	var missing []string
	for _, v := range r.Variables {
		if v.Missing {
			missing = append(missing, v.Name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing required variables: %s; edit the selected central profile or export them", strings.Join(missing, ", "))
	}
	return nil
}

func (r Resolution) Environ() []string {
	env := map[string]string{}
	for k, v := range r.Before {
		env[k] = v
	}
	for k, v := range r.Values {
		env[k] = v
	}
	delete(env, StateName)
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+env[k])
	}
	return out
}
