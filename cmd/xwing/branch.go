package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/wingstack-dev/xwing/internal/env"
)

type branchRenameResult struct {
	Environment string `json:"environment"`
	Number      int    `json:"number"`
	Repository  string `json:"repository"`
	Path        string `json:"path"`
	OldBranch   string `json:"old_branch"`
	NewBranch   string `json:"new_branch"`
}

func cmdBranch(args []string) error {
	if len(args) == 0 || args[0] != "rename" {
		return fmt.Errorf("usage: xwing env branch rename --name <new-name> [--session environment] [--repo repository] [-o pretty|json|plain]")
	}
	var repository, output, name, session string
	rest, err := extractFlags(args[1:], map[string]*string{"session": &session, "repo": &repository, "o": &output, "name": &name}, nil)
	if err != nil {
		return err
	}
	if len(rest) != 0 || name == "" {
		return fmt.Errorf("usage: xwing env branch rename --name <new-name> [--session environment] [--repo repository] [-o pretty|json|plain]")
	}
	session, err = resolveSessionReference("branch rename", session, nil)
	if err != nil {
		return err
	}
	s, err := env.FindSession(session)
	if err != nil {
		return err
	}
	selector, err := selectSessionRepository(s, repository)
	if err != nil {
		return err
	}
	updated, repo, oldBranch, err := env.RenameRepositoryBranch(s.ID, selector, name)
	if err != nil {
		return err
	}
	result := branchRenameResult{Environment: updated.ID, Number: updated.Number, Repository: repo.Name, Path: repo.Path, OldBranch: oldBranch, NewBranch: repo.Branch}
	recordWorkspaceEvent(updated, "branch.renamed", repo.Name, map[string]string{"from": oldBranch, "to": repo.Branch})
	if wantJSON(output) {
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	if output == "plain" {
		fmt.Println(repo.Branch)
		return nil
	}
	fmt.Printf("renamed %s branch %s → %s in environment #%03d\n", repo.Name, oldBranch, repo.Branch, updated.Number)
	return nil
}

func selectSessionRepository(s env.Session, requested string) (string, error) {
	if strings.TrimSpace(requested) != "" {
		return requested, nil
	}
	cwd, err := filepath.Abs(".")
	if err != nil {
		return "", err
	}
	if resolved, resolveErr := filepath.EvalSymlinks(cwd); resolveErr == nil {
		cwd = resolved
	}
	for _, repo := range s.Repositories {
		repoPath := repo.Path
		if resolved, resolveErr := filepath.EvalSymlinks(repoPath); resolveErr == nil {
			repoPath = resolved
		}
		rel, relErr := filepath.Rel(repoPath, cwd)
		if relErr == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return repo.Name, nil
		}
	}
	if len(s.Repositories) == 1 {
		return s.Repositories[0].Name, nil
	}
	return "", fmt.Errorf("current directory is the environment root; choose a repository with --repo")
}
