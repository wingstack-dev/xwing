package env

import (
	"strings"
	"testing"
)

func TestEnvironmentCreationKeepsDefaultBranchForPrimaryCheckout(t *testing.T) {
	for _, missingLocalDefault := range []bool{false, true} {
		name := "existing-default"
		if missingLocalDefault {
			name = "new-default"
		}
		t.Run(name, func(t *testing.T) {
			source := setupRepo(t)
			mustGit(t, source, "checkout", "-b", "source-work")
			if missingLocalDefault {
				mustGit(t, source, "update-ref", "refs/remotes/origin/main", "HEAD")
				mustGit(t, source, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
				mustGit(t, source, "branch", "-D", "main")
			}
			for _, mode := range []string{"create", "add", "dependencies", "session-name"} {
				t.Run(mode, func(t *testing.T) {
					var err error
					if mode == "create" {
						_, err = Create(source, "main", "source-work")
						if sessions, listErr := loadSessions(); listErr != nil || len(sessions) != 0 {
							t.Fatalf("refusal allocated an empty session: %+v %v", sessions, listErr)
						}
					} else {
						sessionName := mode
						branch := "main"
						if mode == "session-name" {
							sessionName, branch = "main", ""
						}
						s, _, createErr := CreateSession(sessionName, "", FreshnessOff, PublishedDeny)
						if createErr != nil {
							t.Fatal(createErr)
						}
						if mode == "dependencies" {
							_, _, err = AddRepositoryWithDependencies(s.ID, source, branch, "source-work", nil, false)
						} else {
							_, _, err = AddRepository(s.ID, source, branch, "source-work")
						}
					}
					if err == nil || !strings.Contains(err.Error(), "default branch") || !strings.Contains(err.Error(), "task branch") {
						t.Fatalf("default branch must be refused explicitly: %v", err)
					}
				})
			}
			if got := mustGit(t, source, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
				t.Fatalf("refusal created a worktree: %s", got)
			}
			if missingLocalDefault && branchExists(source, "main") {
				t.Fatal("refusal created the default branch")
			}
			base := "main"
			if missingLocalDefault {
				base = "origin/main"
			}
			if _, err := Create(source, "task-work", base); err != nil {
				t.Fatalf("default branch must remain usable as base: %v", err)
			}
		})
	}
}

func TestValidateTaskBranchUsesDiscoveredDefault(t *testing.T) {
	for _, defaultName := range []string{"main", "master", "trunk"} {
		t.Run(defaultName, func(t *testing.T) {
			source := setupRepo(t)
			if defaultName != "main" {
				mustGit(t, source, "branch", "-m", "main", defaultName)
			}
			if defaultName == "trunk" {
				mustGit(t, source, "update-ref", "refs/remotes/origin/trunk", "HEAD")
				mustGit(t, source, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/trunk")
			}
			mustGit(t, source, "checkout", "-b", "source-work")
			if err := ValidateTaskBranch(source, defaultName); err == nil {
				t.Fatalf("discovered default %q accepted", defaultName)
			}
			if err := ValidateTaskBranch(source, "task-work"); err != nil {
				t.Fatalf("task branch rejected: %v", err)
			}
		})
	}
}
