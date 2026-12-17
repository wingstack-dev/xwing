package env

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/wingstack-dev/xwing/internal/projectenv"
)

func appDisposableOutputs(repo RepositoryState, tracked map[string]bool) map[string]bool {
	outputs := map[string]bool{}
	if !trackedInstallFile(repo.Path, projectenv.ManifestName, tracked) {
		return outputs
	}
	project, err := projectenv.Open(repo.Path, "", "")
	if err != nil {
		return outputs
	}
	for _, output := range project.Manifest.Generated {
		outputs[output] = plainGeneratedDirectory(repo.Path, output, tracked)
	}
	if _, _, err := project.Command("install", nil); err != nil {
		return outputs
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
	return outputs
}

func untrackedDirectory(repoPath, relative string, tracked map[string]bool) bool {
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
