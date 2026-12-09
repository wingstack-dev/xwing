package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

type (
	updateOptions struct {
		Dir, To, Output          string
		DirSet, Check, Yes, Help bool
	}
	updateExit struct {
		code int
		err  error
	}
)

func (e *updateExit) Error() string {
	if e.err == nil {
		return ""
	}
	return e.err.Error()
}
func (e *updateExit) Unwrap() error { return e.err }

type updateBuild struct {
	Version  string `json:"version,omitempty"`
	Revision string `json:"revision,omitempty"`
	Dirty    *bool  `json:"dirty,omitempty"`
	Path     string `json:"path,omitempty"`
}
type updateCheckReport struct {
	Kind          string      `json:"kind"`
	Tool          string      `json:"tool"`
	Target        string      `json:"target"`
	Strategy      string      `json:"strategy"`
	Status        string      `json:"status"`
	Installed     updateBuild `json:"installed"`
	Available     updateBuild `json:"available"`
	Reason        string      `json:"reason,omitempty"`
	BlockedReason string      `json:"blocked_reason,omitempty"`
}

func parseUpdateOptions(args []string) (updateOptions, error) {
	var options updateOptions
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&options.Dir, "dir", "", "source checkout")
	fs.StringVar(&options.To, "to", "", "install selected commit")
	fs.StringVar(&options.Output, "o", "", "pretty | json | plain")
	fs.StringVar(&options.Output, "output", "", "pretty | json | plain")
	fs.BoolVar(&options.Check, "check", false, "compare local source without updating")
	fs.BoolVar(&options.Yes, "yes", false, "accept breaking changes")
	fs.BoolVar(&options.Help, "help", false, "show help")
	fs.BoolVar(&options.Help, "h", false, "show help")
	if err := fs.Parse(args); err != nil {
		return options, &updateExit{2, err}
	}
	if fs.NArg() != 0 {
		return options, &updateExit{2, fmt.Errorf("update: unexpected argument %q", fs.Arg(0))}
	}
	explicit := false
	mutating := false
	toSet := false
	fs.Visit(func(f *flag.Flag) {
		explicit = explicit || f.Name == "o" || f.Name == "output"
		options.DirSet = options.DirSet || f.Name == "dir"
		toSet = toSet || f.Name == "to"
		mutating = mutating || f.Name == "to" || f.Name == "yes"
	})
	if explicit {
		options.Output = strings.ToLower(options.Output)
		switch options.Output {
		case "pretty", "json", "plain":
		default:
			return options, &updateExit{2, fmt.Errorf("unknown output format %q; valid formats: pretty, json, plain", options.Output)}
		}
	} else {
		options.Output = defaultVersionMode()
	}
	if options.DirSet && options.Dir == "" {
		return options, &updateExit{2, fmt.Errorf("--dir requires a nonempty checkout path")}
	}
	if toSet && options.To == "" {
		return options, &updateExit{2, fmt.Errorf("--to requires a nonempty revision")}
	}
	if options.Check && mutating {
		return options, &updateExit{2, fmt.Errorf("--check cannot be combined with --to or --yes")}
	}
	return options, nil
}

func updateComparison(report versionReport) updateCheckReport {
	result := updateCheckReport{Kind: "update_check", Tool: report.Tool, Target: "cli", Strategy: "source", Status: "unknown", Installed: updateBuild{Version: report.Version, Path: report.Executable}}
	if canonicalBuildRevision(report.Commit) {
		dirty := report.Dirty
		result.Installed.Revision = report.Commit
		result.Installed.Dirty = &dirty
	}
	if c := report.Check; c != nil {
		result.Available = updateBuild{Revision: c.SourceCommit, Dirty: c.SourceDirty, Path: c.SourcePath}
		result.Reason = c.Reason
		switch c.State {
		case "same_revision":
			result.Status = "current"
		case "source_ahead":
			result.Status = "update_available"
		case "source_behind":
			result.Status = "ahead"
		case "diverged":
			result.Status = "diverged"
		}
		if report.Dirty || c.SourceDirty == nil || *c.SourceDirty {
			result.Status = "unknown"
			if result.Reason == "" {
				result.Reason = "dirty or unknown build/source content cannot establish comparison"
			}
		}
	}
	return result
}

func runUpdateCheck(options updateOptions) error {
	source := options.Dir
	if !options.DirSet {
		source = env.SourceDir()
	}
	path, targetReason := readOnlyInstallPath("xwing")
	installed := updateBuild{Path: path}
	missing := false
	if targetReason == "" {
		installed, missing, targetReason = readUpdateArtifact(path)
	}
	check := checkVersionSource(source, installed.Revision, installed.Dirty == nil || *installed.Dirty)
	result := updateComparison(versionReport{Tool: "xwing", Version: installed.Version, Commit: installed.Revision, Dirty: installed.Dirty == nil || *installed.Dirty, Executable: path, Check: &check})
	result.Installed = installed
	if targetReason != "" && !missing {
		result.Status = "unknown"
		result.Reason = targetReason
	}
	if missing && check.SourceCommit != "" && check.SourceDirty != nil && check.Reason == "executing binary has no stamped revision" {
		result.Status = "update_available"
		result.Reason = "install target missing"
	}
	result.Reason = strings.ReplaceAll(result.Reason, "executing binary", "installed artifact")
	var err error
	switch options.Output {
	case "json":
		err = json.NewEncoder(os.Stdout).Encode(result)
	case "plain":
		_, err = fmt.Fprintln(os.Stdout, result.Status)
	default:
		err = writeUpdateCheckCard(os.Stdout, result)
	}
	if err != nil {
		return &updateExit{2, err}
	}
	switch result.Status {
	case "current", "ahead":
		return nil
	case "update_available":
		return &updateExit{code: 1}
	default:
		return &updateExit{code: 2}
	}
}

func writeUpdateCheckCard(w io.Writer, r updateCheckReport) error {
	identity := r.Installed.Revision
	if identity == "" {
		identity = r.Installed.Version
	}
	if _, err := fmt.Fprintf(w, "%s update check\n  Install target: %s\n  Installed: %s\n  Local source: %s\n  Source revision: %s\n  Status: %s\n", r.Tool, knownVersionValue(r.Installed.Path), knownVersionValue(identity), knownVersionValue(r.Available.Path), knownVersionValue(r.Available.Revision), r.Status); err != nil {
		return err
	}
	if r.Installed.Dirty != nil {
		if _, err := fmt.Fprintf(w, "  Installed dirty: %t\n", *r.Installed.Dirty); err != nil {
			return err
		}
	}
	if r.Available.Dirty != nil {
		if _, err := fmt.Fprintf(w, "  Source dirty: %t\n", *r.Available.Dirty); err != nil {
			return err
		}
	}
	if r.Reason != "" {
		_, err := fmt.Fprintln(w, "  Reason:", r.Reason)
		return err
	}
	return nil
}

func nativeUpdateDestination(tool, source string) (string, error) {
	if path, reason := readOnlyInstallPath(tool); reason == "" {
		return path, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	command := exec.CommandContext(ctx, "go", "env", "GOBIN", "GOPATH")
	command.Dir = source
	command.Env = append(os.Environ(), "GOWORK=off")
	output, err := command.Output()
	if err != nil {
		return "", fmt.Errorf("native install destination unavailable: %w", err)
	}
	fields := strings.Split(strings.TrimRight(string(output), "\n"), "\n")
	if len(fields) != 2 {
		return "", fmt.Errorf("native install destination unavailable")
	}
	directory := fields[0]
	if directory == "" {
		paths := filepath.SplitList(fields[1])
		if len(paths) == 0 {
			return "", fmt.Errorf("native GOPATH unavailable")
		}
		for _, path := range paths {
			if !filepath.IsAbs(path) {
				return "", fmt.Errorf("native GOPATH is not absolute")
			}
		}
		directory = filepath.Join(paths[0], "bin")
	}
	if !filepath.IsAbs(directory) {
		return "", fmt.Errorf("native GOBIN is not absolute")
	}
	return filepath.Join(directory, tool), nil
}

func writeUpdateResult(mode, tool, source, status string, before, after updateBuild, reason string) error {
	if mode == "json" {
		return json.NewEncoder(os.Stdout).Encode(struct {
			Kind       string      `json:"kind"`
			Tool       string      `json:"tool"`
			Target     string      `json:"target"`
			Strategy   string      `json:"strategy"`
			Status     string      `json:"status"`
			Before     updateBuild `json:"before"`
			After      updateBuild `json:"after"`
			SourcePath string      `json:"source_path"`
			Reason     string      `json:"reason,omitempty"`
		}{"update", tool, "cli", "source", status, before, after, source, reason})
	}
	identity := after.Revision
	if identity == "" {
		identity = after.Version
	}
	if identity == "" {
		identity = "unknown"
	}
	if mode == "plain" {
		_, err := fmt.Fprintln(os.Stdout, identity)
		return err
	}
	previous := before.Revision
	if previous == "" {
		previous = before.Version
	}
	if _, err := fmt.Fprintf(os.Stdout, "%s: %s → %s (%s)\n  Installed: %s\n", tool, knownVersionValue(previous), identity, status, knownVersionValue(after.Path)); err != nil {
		return err
	}
	if reason != "" {
		_, err := fmt.Fprintln(os.Stdout, "  Reason:", reason)
		return err
	}
	return nil
}
