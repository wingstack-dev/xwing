package projectenv

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var commandName = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)

// Command declares an executable argv and its project-relative working directory.
type Command struct {
	Outputs     []string `json:"outputs,omitempty" yaml:"outputs,omitempty"`
	Argv        []string `json:"argv" yaml:"argv"`
	Dir         string   `json:"dir,omitempty" yaml:"dir,omitempty"`
	Description string   `json:"description,omitempty" yaml:"description,omitempty"`
}

func validateCommand(name string, command Command) (string, error) {
	if !commandName.MatchString(name) {
		return "", fmt.Errorf("invalid command name %q", name)
	}
	if len(command.Argv) == 0 || strings.TrimSpace(command.Argv[0]) == "" {
		return "", fmt.Errorf("command %s needs a nonempty executable argv", name)
	}
	for _, arg := range command.Argv {
		if strings.ContainsRune(arg, 0) {
			return "", fmt.Errorf("command %s argv contains NUL", name)
		}
	}
	if len(command.Outputs) > 0 && name != "install" {
		return "", fmt.Errorf("command %s: outputs are only supported for install", name)
	}
	for _, output := range command.Outputs {
		if !exactOutputPath(output) {
			return "", fmt.Errorf("command %s output %q must be an exact repository-relative file path without globs", name, output)
		}
	}
	dir, err := commandDir(command.Dir)
	if err != nil {
		return "", fmt.Errorf("command %s: %w", name, err)
	}
	return dir, nil
}

func exactOutputPath(output string) bool {
	return output != "." && fs.ValidPath(output) && !strings.ContainsAny(output, "\\:\x00*?[]{}()")
}

func commandDir(dir string) (string, error) {
	if dir == "" {
		return ".", nil
	}
	clean := path.Clean(dir)
	if strings.ContainsAny(dir, "\\:\x00") || path.IsAbs(dir) || !fs.ValidPath(clean) {
		return "", fmt.Errorf("dir %q must be a contained relative directory using / separators", dir)
	}
	return filepath.FromSlash(clean), nil
}

// Command resolves a declared command without executing it or expanding its arguments.
// Extra arguments are appended to a copy of the declaration's argv.
func (p Project) Command(name string, extraArgs []string) (dir string, argv []string, err error) {
	command, ok := p.Manifest.Commands[name]
	if !ok {
		return "", nil, fmt.Errorf("project %s has no command %q", p.Manifest.Project, name)
	}
	command.Argv = append(append([]string(nil), command.Argv...), extraArgs...)
	relative, err := validateCommand(name, command)
	if err != nil {
		return "", nil, err
	}
	root, err := filepath.Abs(p.Path)
	if err == nil {
		root, err = filepath.EvalSymlinks(root)
	}
	if err != nil {
		return "", nil, fmt.Errorf("command %s project directory: %w", name, err)
	}
	dir, err = filepath.EvalSymlinks(filepath.Join(root, relative))
	if err != nil {
		return "", nil, fmt.Errorf("command %s directory: %w", name, err)
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", nil, fmt.Errorf("command %s directory resolves outside project %s", name, root)
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", nil, fmt.Errorf("command %s directory: %w", name, err)
	}
	if !info.IsDir() {
		return "", nil, fmt.Errorf("command %s dir %q is not a directory", name, command.Dir)
	}
	return dir, command.Argv, nil
}

// Discover finds the nearest manifest without crossing a repository's .git boundary.
// It accepts linked worktrees, whose .git entry is a file, and an empty path means cwd.
func Discover(start string) (string, error) {
	if start == "" {
		start = "."
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("project discovery path %q is not a directory", start)
	}
	for {
		present, err := ManifestPresent(dir)
		if err != nil {
			return "", err
		}
		if present {
			return dir, nil
		}
		if _, err = os.Lstat(filepath.Join(dir, ".git")); err == nil {
			break
		} else if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", fmt.Errorf("no %s found from %s", ManifestName, abs)
}

// InstallDirectory returns the directory owned by a valid reserved install command.
// It reads the declaration without resolving profiles or executing setup.
func InstallDirectory(root string) (string, error) {
	manifest, err := loadManifest(root)
	if err != nil {
		return "", err
	}
	_, ok := manifest.Commands["install"]
	if !ok {
		return "", nil
	}
	dir, _, err := (Project{Path: root, Manifest: manifest}).Command("install", nil)
	return dir, err
}
