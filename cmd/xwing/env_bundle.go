package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

const envBundleHelp = `Assemble, update, inspect, and prune integration bundle environments.

Usage:
  xwing env bundle create --name <batch> --repo <repo> --from <env1,env2,...> [--base <ref>] [--branch <branch>] [--install] [-o pretty|json|plain]
  xwing env bundle add [--session <bundle>] --from <env1[,env2,...]> [-o pretty|json|plain]
  xwing env bundle drop [--session <bundle>] --member <env-ref> [-o pretty|json|plain]
  xwing env bundle status [--session <bundle>] [-o pretty|json|plain]

Commands:
  create  Create a bundle environment and cherry-pick member commits in order
  add     Append one or more member environments onto an existing bundle
  drop    Rebuild a bundle branch from its base without one member environment
  status  Inspect bundle base, members, commit counts, head, and stale members

Each member environment must be active, Git-clean, on a checked-out branch,
without merge commits, and ahead of the bundle base on the selected repository.
create starts from origin's default branch (or --base) and rolls back the new
worktree, branch, and environment completely on any cherry-pick conflict.
add and drop roll the bundle branch back to its previous HEAD on conflict.

Bundle provenance is recorded in the bundle manifest (.xwing) and structured
events (bundle.created, bundle.updated, bundle.member_dropped) are appended to
both the bundle and member event logs. Landing a bundle with xwing env land
records land provenance on every bundled member environment.
`

func cmdEnvBundle(args []string) error {
	var leadingOut string
	var leadingHelp bool
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch {
		case args[0] == "-h" || args[0] == "--help":
			leadingHelp = true
			args = args[1:]
		case args[0] == "-o" || args[0] == "--output":
			if len(args) < 2 {
				return fmt.Errorf("flag %s needs a value", args[0])
			}
			mode, err := resolveExplicitMode(args[1])
			if err != nil {
				return err
			}
			leadingOut = mode
			args = args[2:]
		case strings.HasPrefix(args[0], "-o="):
			mode, err := resolveExplicitMode(strings.TrimPrefix(args[0], "-o="))
			if err != nil {
				return err
			}
			leadingOut = mode
			args = args[1:]
		case strings.HasPrefix(args[0], "--output="):
			mode, err := resolveExplicitMode(strings.TrimPrefix(args[0], "--output="))
			if err != nil {
				return err
			}
			leadingOut = mode
			args = args[1:]
		default:
			return fmt.Errorf("unknown flag %q", args[0])
		}
	}
	if leadingHelp || len(args) == 0 {
		return printBundleHelp(leadingOut)
	}
	sub := args[0]
	subArgs := args[1:]
	if leadingOut != "" {
		subArgs = append([]string{"-o", leadingOut}, subArgs...)
	}
	switch sub {
	case "create":
		return cmdEnvBundleCreate(subArgs)
	case "add":
		return cmdEnvBundleAdd(subArgs)
	case "drop":
		return cmdEnvBundleDrop(subArgs)
	case "status":
		return cmdEnvBundleStatus(subArgs)
	default:
		return fmt.Errorf("unknown bundle command %q; use xwing env bundle --help", sub)
	}
}

func printBundleHelp(out string) error {
	if wantJSON(out) {
		return json.NewEncoder(os.Stdout).Encode(map[string]string{"kind": "help", "text": envBundleHelp})
	}
	_, err := fmt.Fprint(os.Stdout, envBundleHelp)
	return err
}

func parseBundleFlags(args []string, values map[string]*string, bools map[string]*bool) (out string, help bool, err error) {
	values["o"] = &out
	if bools == nil {
		bools = map[string]*bool{}
	}
	bools["help"] = &help
	bools["h"] = &help
	rest, err := extractFlags(args, values, bools)
	if err == nil {
		err = rejectEnvPositionals("bundle", rest)
	}
	return out, help, err
}

func cmdEnvBundleCreate(args []string) error {
	var name, repo, from, base, branch string
	var install bool
	out, help, err := parseBundleFlags(args,
		map[string]*string{"name": &name, "repo": &repo, "from": &from, "base": &base, "branch": &branch},
		map[string]*bool{"install": &install},
	)
	if err != nil {
		return err
	}
	if help {
		return printBundleHelp(out)
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	source, repoCfg, configured, err := resolveRepositorySetup(cfg, repo)
	if err != nil {
		return err
	}
	sessionCopy := env.CopyPolicy{Include: cfg.Copy.Include, Exclude: cfg.Copy.Exclude}
	repoCopy := env.CopyPolicy{Include: repoCfg.Copy.Include, Exclude: repoCfg.Copy.Exclude}
	opts := env.BundleCreateOptions{
		Name:                   name,
		Repo:                   source,
		Branch:                 branch,
		Base:                   base,
		DefaultBranch:          repoCfg.DefaultBranch,
		From:                   []string{from},
		Dependencies:           dependencySpecs(repoCfg),
		DependenciesConfigured: configured,
		InstallDependencies:    install,
		CopyManaged:            true,
		SessionCopyPolicy:      &sessionCopy,
		RepoCopyPolicy:         &repoCopy,
		PostCreateHook: func(session env.Session, repoState env.RepositoryState) error {
			if err := copyConfiguredForRepo(session, repoState, cfg, repoCfg); err != nil {
				return fmt.Errorf("copy local files to %s: %w", repoState.Path, err)
			}
			return nil
		},
	}
	result, err := env.CreateBundle(opts)
	if err != nil {
		return err
	}
	cleanupArchivedAfterCreate()
	return printBundleResult(result, out)
}

func cmdEnvBundleAdd(args []string) error {
	var ref, from string
	out, help, err := parseBundleFlags(args, map[string]*string{"session": &ref, "from": &from}, nil)
	if err != nil {
		return err
	}
	if help {
		return printBundleHelp(out)
	}
	ref, err = resolveSessionReference("bundle add", ref, nil)
	if err != nil {
		return err
	}
	result, err := env.AddBundleMembers(ref, []string{from})
	if err != nil {
		return err
	}
	return printBundleResult(result, out)
}

func cmdEnvBundleDrop(args []string) error {
	var ref, member string
	out, help, err := parseBundleFlags(args, map[string]*string{"session": &ref, "member": &member}, nil)
	if err != nil {
		return err
	}
	if help {
		return printBundleHelp(out)
	}
	ref, err = resolveSessionReference("bundle drop", ref, nil)
	if err != nil {
		return err
	}
	result, err := env.DropBundleMember(ref, member)
	if err != nil {
		return err
	}
	return printBundleResult(result, out)
}

func cmdEnvBundleStatus(args []string) error {
	var ref string
	out, help, err := parseBundleFlags(args, map[string]*string{"session": &ref}, nil)
	if err != nil {
		return err
	}
	if help {
		return printBundleHelp(out)
	}
	ref, err = resolveSessionReference("bundle status", ref, nil)
	if err != nil {
		return err
	}
	report, err := env.StatusBundle(ref)
	if err != nil {
		return err
	}
	return printBundleStatus(report, out)
}

func printBundleResult(result env.BundleResult, out string) error {
	switch outMode(out) {
	case "json":
		return json.NewEncoder(os.Stdout).Encode(result)
	case "plain":
		if result.Action == "created" {
			fmt.Println(result.Worktree)
		} else {
			fmt.Println(result.HeadRevision)
		}
		return nil
	}
	switch result.Action {
	case "created":
		fmt.Printf("created bundle #%03d %s (%s) [%s]\n", result.Number, result.Name, result.Worktree, result.Branch)
		fmt.Printf("  repo: %s  base: %s (%s)  head: %s\n", result.Repo, result.Base, bundleShortSHA(result.BaseRevision), bundleShortSHA(result.HeadRevision))
		fmt.Printf("  members (%d, %d commit(s)):\n", len(result.Members), result.TotalCommits)
		for _, m := range result.Members {
			fmt.Printf("    %s: %d commit(s) (%s..%s)\n", formatCLIBundleMember(m), len(m.Commits), bundleShortSHA(m.BaseRevision), bundleShortSHA(m.HeadRevision))
		}
	case "updated":
		addedCommits := 0
		for _, m := range result.Added {
			addedCommits += len(m.Commits)
		}
		fmt.Printf("updated bundle #%03d %s [%s]  head: %s\n", result.Number, result.Name, result.Branch, bundleShortSHA(result.HeadRevision))
		fmt.Printf("  added (%d, %d commit(s)):\n", len(result.Added), addedCommits)
		for _, m := range result.Added {
			fmt.Printf("    %s: %d commit(s) (%s..%s)\n", formatCLIBundleMember(m), len(m.Commits), bundleShortSHA(m.BaseRevision), bundleShortSHA(m.HeadRevision))
		}
		fmt.Printf("  total: %d member(s), %d commit(s)\n", len(result.Members), result.TotalCommits)
	case "member_dropped":
		droppedLabel := "member"
		if result.Dropped != nil {
			droppedLabel = formatCLIBundleMember(*result.Dropped)
		}
		fmt.Printf("dropped %s from bundle #%03d %s [%s]  head: %s\n", droppedLabel, result.Number, result.Name, result.Branch, bundleShortSHA(result.HeadRevision))
		fmt.Printf("  remaining: %d member(s), %d commit(s)\n", len(result.Members), result.TotalCommits)
	default:
		fmt.Printf("bundle #%03d %s [%s]  head: %s\n", result.Number, result.Name, result.Branch, bundleShortSHA(result.HeadRevision))
	}
	return nil
}

func printBundleStatus(report env.BundleStatusReport, out string) error {
	switch outMode(out) {
	case "json":
		return json.NewEncoder(os.Stdout).Encode(report)
	case "plain":
		for _, m := range report.Members {
			fmt.Printf("#%03d\t%s\t%s\t%d\t%s\n", m.Number, m.SessionID, m.Branch, m.CommitCount, m.Status)
		}
		return nil
	}
	fmt.Printf("bundle #%03d %s [%s]\n", report.Number, report.Name, report.Branch)
	fmt.Printf("  repo: %s  path: %s\n", report.Repo, report.Worktree)
	fmt.Printf("  base: %s (%s)  head: %s", report.Base, bundleShortSHA(report.BaseRevision), bundleShortSHA(report.HeadRevision))
	if report.Dirty {
		fmt.Print("  dirty")
	}
	if report.HeadDiverged {
		fmt.Printf("  (diverged from recorded %s)", bundleShortSHA(report.RecordedHead))
	}
	fmt.Println()
	if report.StaleMembers > 0 {
		fmt.Printf("  members (%d, %d commit(s), %d stale):\n", len(report.Members), report.TotalCommits, report.StaleMembers)
	} else {
		fmt.Printf("  members (%d, %d commit(s)):\n", len(report.Members), report.TotalCommits)
	}
	if len(report.Members) == 0 {
		fmt.Println("    (none)")
		return nil
	}
	for _, m := range report.Members {
		label := formatCLIBundleMember(env.BundleMember{SessionID: m.SessionID, Number: m.Number, Name: m.Name, Branch: m.Branch})
		if m.Warning != "" {
			fmt.Printf("    %s: %d commit(s)  %s  warning: %s\n", label, m.CommitCount, m.Status, m.Warning)
		} else {
			fmt.Printf("    %s: %d commit(s)  %s\n", label, m.CommitCount, m.Status)
		}
	}
	return nil
}

func formatCLIBundleMember(m env.BundleMember) string {
	switch {
	case m.Number > 0 && m.Name != "":
		return fmt.Sprintf("#%03d %s (%s)", m.Number, m.Name, m.Branch)
	case m.Name != "":
		return fmt.Sprintf("%s (%s)", m.Name, m.Branch)
	default:
		return fmt.Sprintf("%s (%s)", m.SessionID, m.Branch)
	}
}

func bundleShortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}
