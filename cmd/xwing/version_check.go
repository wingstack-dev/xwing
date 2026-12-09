package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/gitenv"
)

type versionReport struct {
	Tool       string        `json:"tool"`
	Version    string        `json:"version"`
	Commit     string        `json:"commit,omitempty"`
	BuildTime  string        `json:"build_time,omitempty"`
	Dirty      bool          `json:"dirty"`
	Executable string        `json:"executable"`
	Check      *versionCheck `json:"check,omitempty"`
}

type versionCheck struct {
	Strategy     string `json:"strategy"`
	SourcePath   string `json:"source_path"`
	SourceCommit string `json:"source_commit,omitempty"`
	SourceDirty  *bool  `json:"source_dirty,omitempty"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	Ahead        int    `json:"ahead"`
	Behind       int    `json:"behind"`
	Remote       string `json:"remote"`
}

func cmdVersion(args []string) error {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var mode, dir string
	var help bool
	fs.StringVar(&mode, "o", "", "pretty | json | plain")
	fs.StringVar(&mode, "output", "", "pretty | json | plain")
	fs.StringVar(&dir, "dir", "", "source checkout to display")
	fs.BoolVar(&help, "help", false, "show help")
	fs.BoolVar(&help, "h", false, "show help")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("version: unexpected argument %q", fs.Arg(0))
	}
	explicit, dirSet := false, false
	fs.Visit(func(f *flag.Flag) {
		explicit = explicit || f.Name == "o" || f.Name == "output"
		dirSet = dirSet || f.Name == "dir"
	})
	if explicit {
		mode = strings.ToLower(mode)
		switch mode {
		case "pretty", "json", "plain":
		default:
			return fmt.Errorf("unknown output format %q; valid formats: pretty, json, plain", mode)
		}
	} else {
		mode = defaultVersionMode()
	}
	if dirSet && dir == "" {
		return fmt.Errorf("--dir requires a nonempty checkout path")
	}
	if help {
		text := "xwing version [--dir <checkout>] [-o pretty|json|plain]\n\nReport the executing CLI and configured local source checkout. Source inspection\nis read-only. Use xwing update --check for a status word and comparison exit\ncode. Plain version prints the executing build string.\n"
		if mode == "json" {
			return json.NewEncoder(os.Stdout).Encode(struct {
				Kind string `json:"kind"`
				Text string `json:"text"`
			}{"help", text})
		}
		_, err := fmt.Fprint(os.Stdout, text)
		return err
	}
	report, err := currentVersionReport(dir, dirSet)
	if err != nil {
		return err
	}
	if mode == "json" {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	if mode == "plain" {
		_, err = fmt.Fprintln(os.Stdout, versionString())
		return err
	}
	return writeVersionCard(os.Stdout, report)
}

func currentVersionReport(dir string, explicit bool) (versionReport, error) {
	commit, buildTime, dirty := buildVCS()
	executable, err := os.Executable()
	if err != nil {
		return versionReport{}, err
	}
	report := versionReport{Tool: "xwing", Version: Version, Commit: commit, BuildTime: buildTime, Dirty: dirty, Executable: executable}
	if !explicit {
		dir = env.SourceDir()
	}
	result := checkVersionSource(dir, commit, dirty)
	report.Check = &result
	return report, nil
}

func writeVersionCard(w io.Writer, report versionReport) error {
	dirtyLabel := "unknown"
	if canonicalBuildRevision(report.Commit) {
		dirtyLabel = strconv.FormatBool(report.Dirty)
	}
	if _, err := fmt.Fprintf(w, "%s\n  Installed: %s\n  Revision: %s\n  Build dirty: %s\n", versionString(), report.Executable, knownVersionValue(report.Commit), dirtyLabel); err != nil {
		return err
	}
	if c := report.Check; c != nil {
		if _, err := fmt.Fprintf(w, "  Local source: %s\n  Source revision: %s\n", knownVersionValue(c.SourcePath), knownVersionValue(c.SourceCommit)); err != nil {
			return err
		}
		if c.SourceDirty != nil {
			if _, err := fmt.Fprintf(w, "  Source dirty: %t\n", *c.SourceDirty); err != nil {
				return err
			}
		}
		if _, err := fmt.Fprintf(w, "  Comparison: %s\n", updateComparison(report).Status); err != nil {
			return err
		}
		if c.State != "unavailable" {
			if _, err := fmt.Fprintf(w, "  Source commits: %d ahead, %d behind\n", c.Ahead, c.Behind); err != nil {
				return err
			}
		}
		if reason := updateComparison(report).Reason; reason != "" {
			_, err := fmt.Fprintln(w, "  Reason:", reason)
			return err
		}
	}
	return nil
}

func knownVersionValue(value string) string {
	if value == "" {
		return "unknown"
	}
	return value
}

func checkVersionSource(dir, installed string, installedDirty bool) versionCheck {
	c := versionCheck{Strategy: "local_checkout", SourcePath: dir, State: "unavailable", Remote: "not_checked"}
	abs, err := filepath.Abs(dir)
	if err != nil {
		c.Reason = "cannot resolve source path"
		return c
	}
	c.SourcePath = abs
	body, err := versionModuleBytes(filepath.Join(abs, "go.mod"))
	if err != nil || !versionSourceModule(string(body), "github.com/wingstack-dev/xwing") {
		c.Reason = "source is not a xwing checkout"
		return c
	}
	if promisor, err := versionGit(abs, "config", "--get-regexp", `^remote\..*\.promisor$`); promisor != "" {
		c.Reason = "partial-clone checks are unavailable without risking an object fetch"
		return c
	} else if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			c.Reason = "source Git configuration unavailable"
			return c
		}
	}
	c.SourceCommit, err = versionGit(abs, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		c.Reason = "source revision unavailable"
		return c
	}
	top, err := versionGit(abs, "rev-parse", "--show-toplevel")
	actual, actualErr := filepath.EvalSymlinks(abs)
	gitTop, topErr := filepath.EvalSymlinks(top)
	if err != nil || actualErr != nil || topErr != nil || actual != gitTop {
		c.Reason = "source Git worktree does not match the configured checkout"
		return c
	}
	replacements, err := versionGit(abs, "replace", "--list")
	if err != nil || replacements != "" {
		c.Reason = "source replacement history is unsupported"
		return c
	}
	graftPath, err := versionGit(abs, "rev-parse", "--git-path", "info/grafts")
	if err != nil {
		c.Reason = "source graft configuration unavailable"
		return c
	}
	if !filepath.IsAbs(graftPath) {
		graftPath = filepath.Join(abs, graftPath)
	}
	if _, err = os.Stat(graftPath); err == nil || !os.IsNotExist(err) || os.Getenv("GIT_GRAFT_FILE") != "" {
		c.Reason = "source grafted history is unsupported"
		return c
	}
	if filters, err := versionGit(abs, "config", "--get-regexp", `^filter\..*\.(clean|process)$`); filters != "" {
		c.Reason = "source clean/process filters can execute commands during status"
		return c
	} else if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			c.Reason = "source Git configuration unavailable"
			return c
		}
	}
	entries, err := versionGit(abs, "ls-files", "--stage")
	if err != nil {
		c.Reason = "source index unavailable"
		return c
	}
	for _, entry := range strings.Split(entries, "\n") {
		if strings.HasPrefix(entry, "160000 ") {
			c.Reason = "submodule status can execute independently configured filters"
			return c
		}
	}
	hidden, err := versionGit(abs, "ls-files", "-v", "-z")
	if err != nil {
		c.Reason = "source index flags unavailable"
		return c
	}
	for _, entry := range strings.Split(hidden, "\x00") {
		if entry != "" && (entry[0] == 'S' || entry[0] >= 'a' && entry[0] <= 'z') {
			c.Reason = "source has assume-unchanged or skip-worktree entries; clean state cannot be established"
			return c
		}
	}
	status, err := versionGit(abs, "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		c.Reason = "source worktree status unavailable"
		return c
	}
	dirty := status != ""
	c.SourceDirty = &dirty
	if installed == "" {
		c.Reason = "executing binary has no stamped revision"
		return c
	}
	if !canonicalBuildRevision(installed) {
		c.Reason = "executing revision is not a full commit identity"
		return c
	}
	if installedDirty {
		c.Reason = "executing binary was built from uncommitted changes"
		return c
	}
	shallow, err := versionGit(abs, "rev-parse", "--is-shallow-repository")
	if err != nil || shallow != "false" {
		c.Reason = "source history is shallow or unavailable"
		return c
	}
	counts, err := versionGit(abs, "rev-list", "--left-right", "--count", installed+"..."+c.SourceCommit)
	if err != nil {
		c.Reason = "executing revision is unavailable in the source checkout"
		return c
	}
	fields := strings.Fields(counts)
	if len(fields) != 2 {
		c.Reason = "revision comparison unavailable"
		return c
	}
	c.Behind, err = strconv.Atoi(fields[0])
	if err != nil {
		c.Reason = "revision comparison unavailable"
		return c
	}
	c.Ahead, err = strconv.Atoi(fields[1])
	if err != nil {
		c.Reason = "revision comparison unavailable"
		return c
	}
	switch {
	case c.Ahead > 0 && c.Behind > 0:
		c.State = "diverged"
	case c.Ahead > 0:
		c.State = "source_ahead"
	case c.Behind > 0:
		c.State = "source_behind"
	default:
		c.State = "same_revision"
	}
	return c
}

func versionGit(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return versionGitContext(ctx, dir, args...)
}

// versionGitContext runs git with filesystem monitors, lazy fetches and replacement objects disabled.
func versionGitContext(ctx context.Context, dir string, args ...string) (string, error) {
	command := gitenv.CommandContext(ctx, dir, append([]string{"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false"}, args...)...)
	command.Env = append(command.Env, "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1")
	out, err := command.Output()
	return strings.TrimSpace(string(out)), err
}

func versionSourceModule(body, want string) bool {
	for _, line := range strings.Split(body, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "module" {
			continue
		}
		name := fields[1]
		if strings.HasPrefix(name, "\"") {
			decoded, err := strconv.Unquote(name)
			if err != nil {
				return false
			}
			name = decoded
		}
		return name == want
	}
	return false
}

func versionInvocation(args []string) ([]string, bool) {
	return outputCommandInvocation(args, "version", "--version", "-v")
}
func updateInvocation(args []string) ([]string, bool) { return outputCommandInvocation(args, "update") }
func outputCommandInvocation(args []string, commands ...string) ([]string, bool) {
	var leading []string
	for len(args) > 0 {
		for _, command := range commands {
			if args[0] == command {
				return append(leading, args[1:]...), true
			}
		}
		switch args[0] {
		case "-o", "--output":
			if len(args) < 2 {
				return nil, false
			}
			leading = append(leading, args[:2]...)
			args = args[2:]
		default:
			if !strings.HasPrefix(args[0], "-o=") && !strings.HasPrefix(args[0], "--output=") {
				return nil, false
			}
			leading = append(leading, args[0])
			args = args[1:]
		}
	}
	return nil, false
}

func defaultVersionMode() string {
	if term.IsTerminal(int(os.Stdout.Fd())) {
		return "pretty"
	}
	return "json"
}

func canonicalBuildRevision(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func versionModuleBytes(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("module declaration is not regular")
	}
	file, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err = file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("module declaration is not regular")
	}
	body, err := io.ReadAll(io.LimitReader(file, 1024*1024+1))
	if len(body) > 1024*1024 {
		return nil, fmt.Errorf("module declaration too large")
	}
	return body, err
}
