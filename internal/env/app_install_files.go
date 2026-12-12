package env

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

func appDisposablePaths(repo RepositoryState, tracked map[string]bool) (map[string]bool, map[string]bool) {
	managed := map[string]bool{}
	outputs := map[string]bool{}
	if !trackedInstallFile(repo.Path, projectenv.ManifestName, tracked) {
		return managed, outputs
	}
	roots := UnconfiguredDependencyRoots(repo.Path, repo.Dependencies)
	for path := range tracked {
		if filepath.Base(path) != "package.json" || !trackedInstallFile(repo.Path, path, tracked) {
			continue
		}
		parent := filepath.Dir(path)
		// safety: vendored and hidden fixtures are outside the app's workspace install.
		hidden := false
		for _, part := range strings.Split(filepath.ToSlash(parent), "/") {
			if part != "." && strings.HasPrefix(part, ".") {
				hidden = true
			}
		}
		if hidden {
			continue
		}
		modules := filepath.Join(parent, "node_modules")
		for _, root := range roots {
			lock := filepath.Join(root.Path, packageManagers[root.Manager].defaultLockfile)
			rel, err := filepath.Rel(root.Path, parent)
			if !root.AppInstall || !trackedInstallFile(repo.Path, filepath.ToSlash(lock), tracked) || err != nil || !filepath.IsLocal(rel) {
				continue
			}
			// safety: only a pnpm lockfile records a pnpm workspace's packages.
			if rel != "." && root.Manager != "pnpm" {
				continue
			}
			if !installWorkspacePackage(repo.Path, root.Path, rel, tracked) || !plainInstallDirectory(repo.Path, modules, tracked) {
				continue
			}
			managed[filepath.ToSlash(modules)] = true
		}
	}
	project, err := projectenv.Open(repo.Path, "", "")
	if err != nil {
		return managed, outputs
	}
	for _, output := range project.Manifest.Generated {
		outputs[output] = plainGeneratedDirectory(repo.Path, output, tracked)
	}
	if _, _, err := project.Command("install", nil); err != nil {
		return managed, outputs
	}
	for _, output := range project.Manifest.Commands["install"].Outputs {
		outputs[output] = false
		full := filepath.Join(repo.Path, output)
		if tracked[output] || deleteContained(repo.Path, full, false) != nil {
			continue
		}
		info, err := os.Lstat(full)
		outputs[output] = err == nil && info.Mode().IsRegular() && info.Size() == 0
	}
	return managed, outputs
}

func plainInstallDirectory(repoPath, relative string, tracked map[string]bool) bool {
	relative = filepath.ToSlash(relative)
	for path := range tracked {
		if path == relative || strings.HasPrefix(path, relative+"/") {
			return false
		}
	}
	path := filepath.Join(repoPath, relative)
	if deleteContained(repoPath, path, false) != nil {
		return false
	}
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func trackedInstallFile(repoPath, relative string, tracked map[string]bool) bool {
	if !tracked[relative] || deleteContained(repoPath, filepath.Join(repoPath, relative), false) != nil {
		return false
	}
	info, err := os.Lstat(filepath.Join(repoPath, relative))
	return err == nil && info.Mode().IsRegular()
}

func installWorkspacePackage(repoPath, root, relative string, tracked map[string]bool) bool {
	if relative == "." {
		return true
	}
	workspace := filepath.ToSlash(filepath.Join(root, "pnpm-workspace.yaml"))
	if !trackedInstallFile(repoPath, workspace, tracked) {
		return false
	}
	data, err := os.ReadFile(filepath.Join(repoPath, workspace))
	var manifest struct {
		Packages []string `yaml:"packages"`
	}
	if err != nil || yaml.Unmarshal(data, &manifest) != nil {
		return false
	}
	included := false
	for _, pattern := range manifest.Packages {
		// safety: unsupported globs keep the install protected, including exclusions.
		if strings.Contains(pattern, "**") || strings.ContainsAny(pattern, "{}[]?()\\") {
			return false
		}
		matched, err := path.Match(strings.TrimPrefix(pattern, "!"), filepath.ToSlash(relative))
		if err != nil {
			return false
		}
		if matched {
			if strings.HasPrefix(pattern, "!") {
				return false
			}
			included = true
		}
	}
	return included
}
