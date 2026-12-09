// Command xwing provides optional local development sessions.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
	"github.com/wingstack-dev/xwing/internal/processowner"
	"github.com/wingstack-dev/xwing/internal/staleness"
)

const Version = "0.1.0"

func main() {
	if len(os.Args) == 2 && os.Args[1] == processowner.HelperArgument {
		os.Exit(processowner.Main())
	}
	// safety: binding git's cancellation to the signals a caller can send makes stopping xwing
	// stop the git work too; otherwise a worktree removal outlives it and keeps
	// deleting files an orchestrator was told are gone.
	stopping, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	env.BindCancellation(stopping)
	projectCommandContext = stopping

	if len(os.Args) < 2 {
		if err := printRootHelp(nil); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(2)
	}
	if rootHelpInvocation(os.Args[1:]) {
		if err := printRootHelp(os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		return
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	if versionArgs, ok := versionInvocation(os.Args[1:]); ok {
		cmd, args = "version", versionArgs
	} else if updateArgs, ok := updateInvocation(os.Args[1:]); ok {
		cmd, args = "update", updateArgs
	}

	if cmd == "__run-supervise" {
		if err := superviseApplicationRun(args); err != nil {
			fmt.Fprintln(os.Stderr, "supervisor:", err)
			os.Exit(1)
		}
		return
	}
	if cmd == maintainBackgroundCommand {
		if err := runMaintainBackground(); err != nil {
			fmt.Fprintln(os.Stderr, "maintenance:", err)
			os.Exit(1)
		}
		return
	}
	if cmd == switchFilterCommand {
		if err := cmdSwitchFilter(args); err != nil {
			fmt.Fprintln(os.Stderr, "switch filter:", err)
			os.Exit(1)
		}
		return
	}
	observing := sessionCatalogInvocation(cmd, args) || envMigrateDryRunInvocation(cmd, args)
	if !observing {
		recordAgentPresence(cmd)
	}
	warnLowFreeSpace(os.Stderr, cmd, args)
	var err error
	switch cmd {
	case "serve":
		err = cmdServe(args)
	case "app":
		err = cmdApp(args)
	case "env":
		err = cmdEnv(args)
	case "switch":
		err = cmdSwitch(args)
	case "config":
		err = cmdConfig(args)
	case "init":
		err = cmdInit(args)
	case "tool":
		err = cmdTool(args)
	case "info":
		err = cmdInfo(args)
	case "docs":
		err = cmdDocs(args)
	case "update":
		err = cmdUpdate(args)
	case "version", "--version", "-v":
		err = cmdVersion(args)
	case "help", "-h", "--help":
		usage(os.Stdout)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", cmd)
		usage(os.Stderr)
		os.Exit(2)
	}
	// safety: deletion previews must not write version-notice state.
	if !observing && (cmd != "env" || len(args) == 0 || args[0] != "delete") {
		nudgeIfStale(cmd)
	}
	maintainIfDue(cmd, args)
	if err != nil {
		var status *updateExit
		if errors.As(err, &status) {
			if status.err != nil {
				fmt.Fprintln(os.Stderr, "error:", status.err)
			}
			os.Exit(status.code)
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		var projectExit projectCommandExitError
		if errors.As(err, &projectExit) {
			os.Exit(int(projectExit))
		}
		var exited *candidateExitError
		if errors.As(err, &exited) {
			if exited.signal != 0 {
				signal.Reset(exited.signal)
				if syscall.Kill(os.Getpid(), exited.signal) == nil {
					for {
						time.Sleep(time.Second)
					}
				}
			}
			os.Exit(exited.code)
		}
		os.Exit(1)
	}
}

// recordAgentPresence attributes the enclosing environment to the detected agent
// session and counts the command as activity there. Attribution is best effort
// and must never change a command's output.
func recordAgentPresence(cmd string) {
	switch cmd {
	case "help", "-h", "--help", "version", "--version", "-v":
		return
	case "serve":
		// safety: the dashboard server and the commands it runs act for the browser's
		// user, not for the agent that happened to start it.
		env.ForgetAgent()
		return
	}
	agent := env.DetectAgent(os.Getenv)
	if agent == nil {
		return
	}
	if dir, err := os.Getwd(); err == nil {
		_ = env.RecordAgentWork(dir, agent, time.Now())
	}
}

// recordArchivedAgentPresence attributes an archived environment that a command
// resolved by reference, which env.FindSession does for active ones.
func recordArchivedAgentPresence(s env.Session) {
	_ = env.RecordAgentPresence(env.SessionStoragePath(s), env.DetectAgent(os.Getenv))
}

// nudgeStaleSkip keeps setup and machine-readable delegation free of notice writes.
var nudgeStaleSkip = map[string]bool{
	"update": true, "version": true, "--version": true, "-v": true,
	"help": true, "-h": true, "--help": true, "config": true,
	"init": true, "info": true,
	"serve": true,
	// safety: delegation must not write notice state before a read-only child.
	"tool": true,
}

// nudgeIfStale prints a one-line stderr hint when the running binary is behind the
// checkout named by $XWING_SOURCE_DIR, at most once an hour per checkout. It
// detects, never acts, and stays on stderr so JSON on stdout is never corrupted.
// The throttle is read before the git calls, so a suppressed notice costs nothing.
func nudgeIfStale(cmd string) {
	dir := env.SourceDir()
	now := time.Now()
	if !nudgeDue(cmd, dir, func() bool { return staleness.NoticeDue(env.Home(), dir, now) }) {
		return
	}
	commit, _, dirty := buildVCS()
	if msg := staleness.Check("xwing", dir, commit, dirty); msg != "" {
		fmt.Fprintln(os.Stderr, msg)
		staleness.MarkNoticed(env.Home(), dir, now)
	}
}

// nudgeDue reports whether cmd should pay for a staleness check against dir. due
// is consulted last so a skipped command never reads the throttle.
func nudgeDue(cmd, dir string, due func() bool) bool {
	if nudgeStaleSkip[cmd] || dir == "" {
		return false
	}
	return due()
}

func helpRequested(args []string) bool {
	return len(args) > 0 && (args[0] == "-h" || args[0] == "--help")
}

func envMigrateDryRunInvocation(cmd string, args []string) bool {
	if cmd != "env" || len(args) < 2 || args[0] != "migrate" {
		return false
	}
	for _, arg := range args[1:] {
		if arg == "--dry-run" {
			return true
		}
	}
	return false
}

// outputFlag is resolved inside the parser rather than at each call site, so a
// typo is rejected before any work runs and a later command cannot forget to check.
const outputFlag = "o"

// extractFlags pulls recognized value flags out of args in any position and
// collects recognized boolean flags; anything left over is returned as positional
// rest. A bound outputFlag is resolved to its canonical mode, so callers see only
// pretty, json, plain, or the empty string meaning "detect the audience".
//
// -o and --output are one flag: binding the short spelling accepts the long one,
// so no command can ship accepting only half of it.
func extractFlags(args []string, flags map[string]*string, bools map[string]*bool) (rest []string, err error) {
	if p, ok := flags[outputFlag]; ok {
		flags["output"] = p
	}
	norm := func(a string) string { return strings.TrimLeft(a, "-") }
	// safety: an absent -o and an explicitly empty one both leave the bound string empty, so
	// only the parser can tell them apart.
	sawOutput := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			key := norm(a)
			if eq := strings.IndexByte(key, '='); eq >= 0 {
				if p, ok := flags[key[:eq]]; ok {
					*p = key[eq+1:]
					sawOutput = sawOutput || (key[:eq] == outputFlag || key[:eq] == "output")
					continue
				}
			}
			if p, ok := bools[key]; ok {
				*p = true
				continue
			}
			if p, ok := flags[key]; ok {
				if i+1 >= len(args) {
					return nil, fmt.Errorf("flag --%s needs a value", key)
				}
				*p = args[i+1]
				sawOutput = sawOutput || (key == outputFlag || key == "output")
				i++
				continue
			}
			return nil, fmt.Errorf("unknown flag %q", a)
		}
		rest = append(rest, a)
	}
	if p, ok := flags[outputFlag]; ok && sawOutput {
		mode, err := resolveExplicitMode(*p)
		if err != nil {
			return nil, err
		}
		*p = mode
	}
	return rest, nil
}

// writtenValue returns the value a caller typed for a flag, in their spelling, or
// "" when absent. extractFlags canonicalizes what it binds, so an error built from
// the bound value could quote a word the caller never used. Later spellings win.
func writtenValue(args []string, flag string) string {
	matches := func(key string) bool {
		if key == flag {
			return true
		}
		return flag == outputFlag && key == "output"
	}
	written := ""
	for i, a := range args {
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		key := strings.TrimLeft(a, "-")
		if eq := strings.IndexByte(key, '='); eq >= 0 {
			if matches(key[:eq]) {
				written = key[eq+1:]
			}
			continue
		}
		if matches(key) && i+1 < len(args) {
			written = args[i+1]
		}
	}
	return written
}

func usage(w io.Writer) {
	fmt.Fprint(w, `xwing - optional local development sessions for isolated or resumable work

Use Xwing when isolation, resume, or multi-repository coordination helps. A
human-led Claude or Codex session may also choose an ordinary checkout, a
short-lived branch, or direct work on main. Xwing sessions may be ticket-backed,
named for a group, or ticketless, and may contain zero or more repositories.
The canonical root for new sessions is ~/.xwing/envs/<number>; older layouts
remain discoverable in place.

Usage:
  xwing <command> [flags]

Commands:
  serve       Manage the local environment dashboard
  app         Install, build, test, run, and inspect applications
  env         Create, navigate, inspect, and land environments
  switch      Jump to an environment, or pick one
  tool        Build and run private candidate tools
  config      Manage settings, profiles, and shell integration
  init        Prepare local Xwing state
  info        Inspect this installation and its environments
  docs        Read embedded documentation
  version     Report the executing build
  update      Rebuild and reinstall Xwing

Use "xwing <command> --help" for more information.
`)
}
