package main

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

var (
	defaultCopyIncludes = []string{".env", ".env.local", ".env.development", ".env.development.local", ".env.test", ".envrc"}
	hardCopyExcludes    = []string{".git", ".xwing", ".xwing-state"}
)

func cmdCopy(args []string) error {
	var repoName, session string
	dryRun, force := false, false
	var paths []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--path":
			if i+1 >= len(args) {
				return fmt.Errorf("--path needs a value")
			}
			i++
			paths = append(paths, args[i])
		case "--dry-run":
			dryRun = true
		case "--force":
			force = true
		case "--session", "--repo":
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a value", args[i])
			}
			i++
			if args[i-1] == "--session" {
				session = args[i]
			} else {
				repoName = args[i]
			}
		default:
			if strings.HasPrefix(args[i], "--session=") {
				session = strings.TrimPrefix(args[i], "--session=")
				continue
			}
			if strings.HasPrefix(args[i], "--repo=") {
				repoName = strings.TrimPrefix(args[i], "--repo=")
				continue
			}
			if strings.HasPrefix(args[i], "--path=") {
				paths = append(paths, strings.TrimPrefix(args[i], "--path="))
				continue
			}
			return fmt.Errorf("copy paths require --path; got %q", args[i])
		}
	}
	if len(paths) == 0 {
		return fmt.Errorf("usage: xwing env copy --path <path|.> [--session environment] [--repo name] [--dry-run] [--force]")
	}
	ref, err := resolveSessionReference("copy", session, nil)
	if err != nil {
		return err
	}
	s, err := env.FindSession(ref)
	if err != nil {
		return err
	}
	repo, err := selectSessionRepo(s, repoName)
	if err != nil {
		return err
	}
	excludes := append(append([]string{}, s.Copy.Exclude...), repo.Copy.Exclude...)
	requested := paths
	configured := len(paths) == 1 && paths[0] == "."
	if configured {
		requested = append([]string{}, defaultCopyIncludes...)
		requested = append(requested, s.Copy.Include...)
		requested = append(requested, repo.Copy.Include...)
	}
	seen := map[string]bool{}
	for _, pattern := range requested {
		matches, globErr := filepath.Glob(filepath.Join(repo.Source, pattern))
		if globErr != nil {
			return globErr
		}
		if len(matches) == 0 {
			fmt.Printf("missing  %s\n", pattern)
			continue
		}
		for _, source := range matches {
			rel, relErr := filepath.Rel(repo.Source, source)
			if relErr != nil {
				return relErr
			}
			if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return fmt.Errorf("copy path escapes the primary checkout: %s", pattern)
			}
			if hardExcluded(rel) {
				fmt.Printf("excluded %s\n", rel)
				continue
			}
			if configured && excluded(rel, excludes) {
				fmt.Printf("excluded %s\n", rel)
				continue
			}
			if seen[rel] {
				continue
			}
			seen[rel] = true
			if err := copyTree(source, filepath.Join(repo.Path, rel), repo.Source, excludes, configured, dryRun, force, false); err != nil {
				return err
			}
		}
	}
	eventType := "files.copied"
	if dryRun {
		eventType = "files.copy-previewed"
	}
	recordWorkspaceEvent(s, eventType, repo.Name, map[string]string{"paths": fmt.Sprintf("%d", len(seen)), "force": fmt.Sprintf("%t", force)})
	return nil
}

func combinedIncludes(cfg config.Config, profile config.Profile, repo config.Repository) []string {
	items := append([]string{}, defaultCopyIncludes...)
	items = append(items, cfg.Copy.Include...)
	items = append(items, profile.Copy.Include...)
	items = append(items, repo.Copy.Include...)
	return items
}

func captureSessionCopyPolicy(s env.Session, cfg config.Config) (env.Session, error) {
	if s.CopyManaged {
		return s, nil
	}
	return env.SetCopyPolicy(s.ID, env.CopyPolicy{Include: cfg.Copy.Include, Exclude: cfg.Copy.Exclude})
}

func addRepositoryWithCopy(ref, source, branch, base string, cfg config.Config, repoCfg config.Repository, configured, install bool) (env.Session, env.Result, error) {
	s, err := env.FindSession(ref)
	if err != nil {
		return s, env.Result{}, err
	}
	s, err = captureSessionCopyPolicy(s, cfg)
	if err != nil {
		return s, env.Result{}, err
	}
	existing := false
	for _, repo := range s.Repositories {
		if sameCleanPath(repo.Source, source) {
			existing = true
			break
		}
	}
	var result env.Result
	if configured {
		s, result, err = env.AddRepositoryWithDependencies(s.ID, source, branch, base, dependencySpecs(repoCfg), install)
	} else {
		s, result, err = env.AddRepository(s.ID, source, branch, base)
	}
	if err != nil {
		return s, result, err
	}
	if !existing {
		s, err = env.SetRepositoryCopyPolicy(s.ID, source, env.CopyPolicy{Include: repoCfg.Copy.Include, Exclude: repoCfg.Copy.Exclude})
		if err != nil {
			return s, result, err
		}
	}
	for _, repo := range s.Repositories {
		if sameCleanPath(repo.Source, source) {
			if err := copyConfiguredForRepo(s, repo, cfg, repoCfg); err != nil {
				return s, result, fmt.Errorf("copy local files to %s: %w", repo.Path, err)
			}
		}
	}
	return s, result, nil
}

func combinedExcludes(cfg config.Config, profile config.Profile, repo config.Repository) []string {
	items := append([]string{}, cfg.Copy.Exclude...)
	items = append(items, profile.Copy.Exclude...)
	items = append(items, repo.Copy.Exclude...)
	return items
}

func copyConfiguredForRepo(s env.Session, repo env.RepositoryState, cfg config.Config, repoCfg config.Repository) error {
	_ = cfg
	_ = repoCfg
	excludes := append(append([]string{}, s.Copy.Exclude...), repo.Copy.Exclude...)
	seen := map[string]bool{}
	includes := append([]string{}, defaultCopyIncludes...)
	includes = append(includes, s.Copy.Include...)
	includes = append(includes, repo.Copy.Include...)
	for _, pattern := range includes {
		matches, err := filepath.Glob(filepath.Join(repo.Source, pattern))
		if err != nil {
			return err
		}
		for _, source := range matches {
			rel, err := filepath.Rel(repo.Source, source)
			if err != nil || seen[rel] || hardExcluded(rel) || excluded(rel, excludes) {
				continue
			}
			seen[rel] = true
			if err := copyTree(source, filepath.Join(repo.Path, rel), repo.Source, excludes, true, false, false, true); err != nil {
				return err
			}
		}
	}
	return nil
}

func selectSessionRepo(s env.Session, name string) (env.RepositoryState, error) {
	cwd, _ := filepath.Abs(".")
	for _, repo := range s.Repositories {
		if name != "" && repo.Name == name {
			return repo, nil
		}
		if name == "" && sameOrInside(cwd, repo.Path) {
			return repo, nil
		}
	}
	if name == "" && len(s.Repositories) == 1 {
		return s.Repositories[0], nil
	}
	return env.RepositoryState{}, fmt.Errorf("select a repository with --repo")
}

func sameOrInside(path, root string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func hardExcluded(rel string) bool {
	for _, p := range hardCopyExcludes {
		if rel == p || strings.HasPrefix(rel, p+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func excluded(rel string, patterns []string) bool {
	for _, p := range patterns {
		p = filepath.Clean(p)
		if rel == p || strings.HasPrefix(rel, p+string(filepath.Separator)) {
			return true
		}
		if ok, _ := filepath.Match(p, rel); ok {
			return true
		}
		if ok, _ := filepath.Match(p, filepath.Base(rel)); ok {
			return true
		}
	}
	return false
}

func copyTree(source, target, sourceRoot string, excludes []string, configured, dryRun, force, quiet bool) error {
	return filepath.WalkDir(source, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relSource, _ := filepath.Rel(sourceRoot, path)
		if hardExcluded(relSource) || configured && excluded(relSource, excludes) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(source, path)
		destination := target
		if rel != "." {
			destination = filepath.Join(target, rel)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.IsDir() {
			if dryRun {
				return nil
			}
			return os.MkdirAll(destination, info.Mode().Perm())
		}
		if _, err := os.Lstat(destination); err == nil && !force {
			if !quiet {
				fmt.Printf("skipped  %s\n", relSource)
			}
			return nil
		}
		if !quiet {
			fmt.Printf("copied   %s\n", relSource)
		}
		if dryRun {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			_ = os.Remove(destination)
			return os.Symlink(link, destination)
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(destination, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(out, in)
		closeErr := out.Close()
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	})
}
