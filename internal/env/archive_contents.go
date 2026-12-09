package env

import (
	"fmt"
	"os"
	"path/filepath"
)

func archiveExtraEntries(s Session, root string) ([]string, error) {
	allowed := map[string]bool{}
	stateNames := map[string]bool{}
	for _, name := range []string{".xwing", "environment.json", generatedStateDir, ".exchange", EnvScratchDirName} {
		allowed[filepath.Join(root, name)] = true
	}
	if err := validateScratchRoot(root); err != nil {
		return nil, err
	}
	if exists, err := verifyEnvSymlink(root, EnvEvidenceLinkName, SessionEvidencePath(s.ID)); err != nil {
		return nil, err
	} else if exists {
		allowed[filepath.Join(root, EnvEvidenceLinkName)] = true
	}
	if hasOwnedArchiveSnapshots(s, root) {
		allowed[filepath.Join(root, archiveSnapshotsDir)] = true
	}
	for _, repo := range sessionWorktrees(s) {
		allowed[filepath.Clean(repo.Path)] = true
		if repo.State != "" {
			allowed[filepath.Clean(repo.State)] = true
			stateNames[filepath.Base(repo.State)] = true
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("inspect environment root: %w", err)
	}
	var extra []string
	for _, entry := range entries {
		path := filepath.Join(root, entry.Name())
		if allowed[path] {
			continue
		}
		if entry.IsDir() && (entry.Name() == ".state" || entry.Name() == "worktrees") {
			children, err := os.ReadDir(path)
			if err != nil {
				return nil, err
			}
			for _, child := range children {
				childPath := filepath.Join(path, child.Name())
				if allowed[childPath] {
					continue
				}
				if entry.Name() == "worktrees" {
					return nil, fmt.Errorf("preserve unrecognized environment data: %s", childPath)
				}
				if stateNames[child.Name()] {
					return nil, fmt.Errorf("state entry %s conflicts with archived repository state", childPath)
				}
				extra = append(extra, filepath.Join(entry.Name(), child.Name()))
			}
			continue
		}
		for _, repo := range sessionWorktrees(s) {
			if entry.Name() == filepath.Base(repo.Path) {
				return nil, fmt.Errorf("root entry %s conflicts with archived worktree %s", entry.Name(), repo.Name)
			}
		}
		extra = append(extra, entry.Name())
	}
	return extra, nil
}

func guardDeleteContents(s Session, root string) ([]string, error) {
	extra, err := archiveExtraEntries(s, root)
	if err != nil {
		return nil, err
	}
	for _, name := range extra {
		path := filepath.Join(root, name)
		entry, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		scratchDirectory := entry.IsDir() && scratchDirs[filepath.Base(name)]
		stateFile := filepath.Dir(name) == ".state" && entry.Mode().IsRegular()
		disposable := scratchDirectory || stateFile
		if entry.IsDir() && !disposable {
			children, err := os.ReadDir(path)
			if err != nil {
				return nil, err
			}
			disposable = len(children) == 0
		}
		if !disposable {
			return nil, fmt.Errorf("preserve unrecognized environment data before deletion: %s", path)
		}
		if err := deleteContained(root, path, false); err != nil {
			return nil, err
		}
	}
	return extra, nil
}
