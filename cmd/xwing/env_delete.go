package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/toolstore"
)

const envDeleteHelp = `Permanently delete an environment workspace or archive.

Usage:
  xwing env delete [--session <environment>] --dry-run [-o json]
  xwing env delete [--session <environment>] --confirm <immutable-id> [--discard-work] [-o json]

Preview before confirming. Deletion stops owned apps and candidate services,
removes worktrees and the environment record, and preserves all Git branches
and original repositories. Application logs and candidate runtime data remain.
Uncommitted, untracked, unrecognized ignored, or hidden work blocks deletion
unless --discard-work is supplied. External holds (xwing env hold list), dirty
references, detached member HEADs, and uncertain ownership always block. JSON
lists the holds under holds.
Deletion accepts recognized ignored worktree paths and Git-ignored node_modules,
regular files directly under .state/, and extra directories at the root or under
.state/ that are empty or named .claude-scratch, .golangci-cache, .lintcache, .tmp
or .lint-cache. See xwing docs environments for the
worktree names, file patterns and root entries that stay guarded even with --discard-work.
The immutable ID must match exactly. Failures report completed steps for retry.
Plain output prints only the immutable ID on success.
`

type envDeleteResult struct {
	env.DeleteReport
	Apps         []envCloseAppOutcome `json:"apps"`
	RemovedTools []string             `json:"removed_tools"`
	Error        string               `json:"error,omitempty"`
}

func cmdEnvDelete(args []string) error {
	var ref, confirm, output string
	var help, dryRun, discard bool
	rest, err := extractFlags(args, map[string]*string{"session": &ref, "confirm": &confirm, "o": &output}, map[string]*bool{"help": &help, "h": &help, "dry-run": &dryRun, "discard-work": &discard})
	if err != nil {
		return err
	}
	if help {
		if wantJSON(output) {
			return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": envDeleteHelp})
		}
		fmt.Print(envDeleteHelp)
		return nil
	}
	ref, err = resolveSessionReference("delete", ref, rest)
	if err != nil {
		return fmt.Errorf("delete requires an enclosing environment or --session <environment>; see xwing env delete --help")
	}
	s, err := env.InspectDeleteSession(ref)
	if err != nil {
		return err
	}
	var result envDeleteResult
	if dryRun {
		result.DeleteReport, err = env.PreviewDelete("id:"+s.ID, discard)
	} else {
		result, err = deleteEnvironment(s, confirm, func() (env.DeleteReport, error) {
			return env.PreviewDelete("id:"+s.ID, discard)
		}, nil, func(r *env.Retirement) (env.DeleteReport, error) {
			return r.Delete(confirm, discard)
		})
	}
	if err != nil {
		result.Error = err.Error()
	}
	if wantJSON(output) {
		return errors.Join(err, json.NewEncoder(os.Stdout).Encode(result))
	}
	if output == "plain" {
		if err == nil {
			fmt.Println(result.ID)
		}
		return err
	}
	if dryRun {
		fmt.Printf("Delete %s (#%d), %s\n", result.Name, result.Number, result.Root)
		for _, w := range result.Worktrees {
			if w.Orphaned != "" {
				fmt.Printf("  %s (orphaned: %s)\n", w.Path, w.Orphaned)
				continue
			}
			fmt.Printf("  %s (modified=%t, untracked=%t, ignored=%t)\n", w.Path, w.Dirty, w.Untracked, w.Ignored)
		}
		for _, b := range result.Blockers {
			fmt.Printf("  blocked: %s\n", b)
		}
		fmt.Printf("Confirm with --confirm %s\n", result.ID)
	} else if result.Deleted {
		fmt.Printf("deleted %s; Git branches, app logs and candidate runtime data retained\n", result.ID)
	}
	return err
}

// deleteEnvironment stops the environment's apps and tools once preview finds
// no blocker and ready, when given, accepts it under the retirement lock, then
// removes it with remove under that lock.
func deleteEnvironment(session env.Session, confirm string, preview func() (env.DeleteReport, error), ready func(*env.Retirement) error, remove func(*env.Retirement) (env.DeleteReport, error)) (envDeleteResult, error) {
	report, err := preview()
	result := envDeleteResult{DeleteReport: report, Apps: []envCloseAppOutcome{}, RemovedTools: []string{}}
	if err != nil {
		return result, err
	}
	if confirm != session.ID {
		return result, fmt.Errorf("permanent deletion requires --confirm %s", session.ID)
	}
	if len(report.Blockers) > 0 {
		return result, fmt.Errorf("deletion blocked: %s", strings.Join(report.Blockers, "; "))
	}
	retirement, err := env.BeginRetirement(session.ID)
	if err != nil {
		return result, err
	}
	defer retirement.Release()
	if ready != nil {
		if err := ready(retirement); err != nil {
			return result, err
		}
	}
	stopped := envCloseResult{}
	err = stopEnvironment(retirement.Session, &stopped)
	result.Apps = stopped.Apps
	result.RemovedTools = stopped.RemovedTools
	if err != nil {
		return result, err
	}
	result.DeleteReport, err = remove(retirement)
	var pinErrors []error
	for _, path := range result.RemovedWorktrees {
		if _, pinErr := toolstore.Unpin(path); pinErr != nil {
			pinErrors = append(pinErrors, fmt.Errorf("release pins for %s: %w", path, pinErr))
		}
	}
	return result, errors.Join(append(pinErrors, err)...)
}
