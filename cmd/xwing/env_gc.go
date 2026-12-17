package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

// gcSummary leads the JSON stream as a single line, so a caller can `head -1` for
// the totals and read the candidate records that follow one at a time.
type gcSummary struct {
	Scanned   int  `json:"scanned"`
	Eligible  int  `json:"eligible"`
	Blocked   int  `json:"blocked"`
	Applied   bool `json:"applied"`
	Archived  int  `json:"archived"`
	Deleted   int  `json:"deleted"`
	Reclaimed int  `json:"reclaimed"`
	// Unreadable counts environments whose manifest could not be read.
	Unreadable int    `json:"unreadable,omitempty"`
	Deferred   string `json:"deferred,omitempty"`
}

const envGCHelp = `Archive inactive environments, delete old archives that hold no unsaved work,
and reclaim environments whose creation was interrupted.

Usage:
  xwing env gc [--apply [--discard-orphaned]] [--defer-when-busy] [-o pretty|json|plain]

An active environment is due for archiving after maintenance.archive_after_days
(default 14) without activity: the latest of its creation, update and entry
times, its newest activity-log event other than agent.session presence
(registering or releasing a hold records one), and the newest commit on each
attached repository's HEAD. An agent running xwing inside the environment
counts as activity; one that only inspects it from elsewhere does not. Archiving
stops and removes owned candidate tools, then dehydrates the environment in
place under ~/.xwing/envs/<number>. Snapshots drop ignored node_modules at any
depth and known ignored build caches. Outside ignored node_modules, archives
keep repositories inside caches and declared generated directories. They also
keep tracked files, non-ignored untracked files, other ignored data, and extra
environment entries.
Restore rehydrates those worktrees in place (or moves a legacy
archive back from ~/.xwing/archives/<id>). Active commands, running managed
apps, external holds (xwing env hold / pin), and undeclared worktrees/ children
keep it active.

An archived environment is due for permanent deletion after
maintenance.delete_archive_after_days (default 30) since it was archived. Deletion uses the xwing env delete guards and additionally requires
every worktree to be clean, with no untracked files or unrecognized ignored data,
every attached branch's commits to be on a remote-tracking branch, no
external hold, and no activity-log event or file change inside the window; an
activity log or file it cannot read keeps the archive. Git
branches, source repositories, app logs and candidate runtime data remain.
Deletion accepts recognized ignored worktree paths and Git-ignored node_modules,
regular files directly under .state/, and extra directories at the root or under
.state/ that are empty or named .claude-scratch, .golangci-cache, .lintcache, .tmp
or .lint-cache. See xwing docs environments for the
worktree names, file patterns and root entries that block deletion.

An archive whose repository is gone, because a worktree's .git file names a
gitdir that no longer exists, is blocked as orphaned. A gitdir that still
exists, however damaged, keeps the other guards. The blocker reports how
many files deletion would lose. --discard-orphaned lets such due archives be
deleted while every other guard still applies, rechecking each under its lock
and printing each loss to stderr before removal; a worktree orphaned or
changed since the scan keeps its archive;
xwing env delete --discard-work removes one. The scheduled pass that
xwing env maintain --install-timer installs never discards them.

An active environment is due for reclaiming when every worktree it holds is
an unrecorded git worktree add that never finished: git's own "initializing"
lock is still in place 10 minutes after git wrote it. Checkout never completed,
so it holds no work; reclaiming unregisters those worktrees and removes the
environment as xwing env remove --force would. Holds and running commands
still block it, and a worktree locked with any other reason keeps the
environment.

gc lists due environments and why any are blocked, and changes nothing until
--apply. An archive or environment whose manifest is missing, unreadable or
malformed is listed as unreadable and never touched; with --apply, gc finishes
the other steps and then exits 1. Successful environment creation applies the same pass, silently
skipping blocked environments and assessing at most four due archives.

Flags:
  --apply             archive, delete and reclaim the eligible environments
  --discard-orphaned  also delete due archives whose repository is gone,
                      losing their files; a preview without --apply lists them
  --defer-when-busy   skip the pass when host load exceeds 80% of cores or
                      Sparkwing reports admitted or queued work
  -o <fmt>  output format: pretty|json|plain (json when piped)

JSON output leads with a one-line summary object, then one object per due
environment, then one unreadable object per environment it could not read.
`

func cmdEnvGC(args []string) error {
	if helpRequested(args) {
		fmt.Print(envGCHelp)
		return nil
	}
	var out string
	var apply, orphans, deferWhenBusy bool
	rest, err := extractFlags(args, map[string]*string{"o": &out}, map[string]*bool{"apply": &apply, "discard-orphaned": &orphans, "defer-when-busy": &deferWhenBusy})
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("gc", rest); err != nil {
		return err
	}
	if deferWhenBusy {
		if reason := defaultMaintainBusyCheck(context.Background()); reason != "" {
			if wantJSON(out) {
				return json.NewEncoder(os.Stdout).Encode(gcSummary{Applied: apply, Deferred: reason})
			}
			fmt.Fprintf(os.Stdout, "gc deferred: %s\n", reason)
			return nil
		}
	}
	return runEnvGC(os.Stdout, env.LifecycleOptions{Now: time.Now(), DiscardOrphaned: orphans}, apply, out)
}

func runEnvGC(w io.Writer, opts env.LifecycleOptions, apply bool, out string) error {
	report, passErr := lifecyclePass(opts, apply)
	if assessmentFailed(report, passErr) {
		return passErr
	}
	if n := gcUnreadable(report); apply && n > 0 {
		passErr = errors.Join(passErr, unreadableError(n))
	}
	if printErr := printGCReport(w, report, apply, out); printErr != nil {
		return errors.Join(passErr, printErr)
	}
	return passErr
}

// lifecyclePass assesses the environments due for automatic archiving or
// deletion and, with apply, performs the eligible steps.
func lifecyclePass(opts env.LifecycleOptions, apply bool) (env.LifecycleReport, error) {
	report, err := env.DueLifecycles(opts)
	if err != nil || !apply {
		return report, err
	}
	var failures []error
	for i := range report.Candidates {
		c := &report.Candidates[i]
		if !c.Eligible() {
			continue
		}
		var stepErr error
		switch c.Action {
		case env.LifecycleArchive:
			stepErr = autoArchiveEnvironment(c.SessionID, opts.Now)
		case env.LifecycleReclaim:
			_, stepErr = env.ReclaimInterruptedSession("id:"+c.SessionID, opts.Now)
		default:
			stepErr = autoDeleteEnvironment(c.SessionID, c.Number, opts.Now, c.Orphaned)
		}
		if stepErr != nil {
			c.Error = stepErr.Error()
			failures = append(failures, fmt.Errorf("%s #%03d: %w", c.Action, c.Number, stepErr))
			continue
		}
		c.Applied = true
	}
	return report, errors.Join(failures...)
}

func autoArchiveEnvironment(id string, now time.Time) error {
	session, err := env.LookupSession("id:" + id)
	if err != nil {
		return err
	}
	retirement, err := env.BeginRetirement(session.ID)
	if err != nil {
		return err
	}
	defer retirement.Release()
	if _, err := retireCandidateTools(retirement.Session); err != nil {
		return err
	}
	_, err = retirement.AutoArchive(now)
	return err
}

// autoDeleteEnvironment deletes an archive that is still due at now. orphaned
// lists its reported worktrees whose repository is gone, which deletion
// discards only while each loss is unchanged; the loss is printed to stderr
// once the locked check passes and before anything is stopped or removed.
func autoDeleteEnvironment(id string, number int, now time.Time, orphaned []env.OrphanedWorktree) error {
	session, err := env.InspectDeleteSession("id:" + id)
	if err != nil {
		return err
	}
	ready := func(r *env.Retirement) error {
		if err := r.CheckAutoDelete(now, orphaned); err != nil {
			return err
		}
		for _, o := range orphaned {
			fmt.Fprintf(os.Stderr, "discarding #%03d: %s\n", number, o.Loss)
		}
		return nil
	}
	_, err = deleteEnvironment(session, session.ID, func() (env.DeleteReport, error) {
		return env.PreviewOrphanedDelete("id:"+session.ID, orphaned)
	}, ready, func(r *env.Retirement) (env.DeleteReport, error) {
		return r.AutoDelete(now, orphaned)
	})
	return err
}

// gcUnreadable counts unreadable manifests and the due archives an unreadable
// part kept from deletion.
func gcUnreadable(report env.LifecycleReport) int {
	n := len(report.Unreadable)
	for _, c := range report.Candidates {
		n += len(c.Unreadable)
	}
	return n
}

func printGCReport(w io.Writer, report env.LifecycleReport, apply bool, out string) error {
	summary := gcSummary{Scanned: report.Scanned, Applied: apply, Unreadable: gcUnreadable(report)}
	for _, c := range report.Candidates {
		switch {
		case c.Applied && c.Action == env.LifecycleArchive:
			summary.Archived++
		case c.Applied && c.Action == env.LifecycleReclaim:
			summary.Reclaimed++
		case c.Applied:
			summary.Deleted++
		}
		if c.Eligible() {
			summary.Eligible++
		} else {
			summary.Blocked++
		}
	}
	if wantJSON(out) {
		encoder := json.NewEncoder(w)
		if err := encoder.Encode(summary); err != nil {
			return err
		}
		for _, c := range report.Candidates {
			if err := encoder.Encode(c); err != nil {
				return err
			}
		}
		unreadable := report.Unreadable
		for _, c := range report.Candidates {
			unreadable = append(unreadable, c.Unreadable...)
		}
		return encodeUnreadable(encoder, unreadable)
	}
	for _, c := range report.Candidates {
		verb, detail := c.Action, "due "+c.DueAt
		switch {
		case c.Applied && c.Action == env.LifecycleArchive:
			verb = "archived"
		case c.Applied && c.Action == env.LifecycleReclaim:
			verb = "reclaimed"
		case c.Applied:
			verb = "deleted"
		case c.Error != "":
			verb, detail = "failed "+c.Action, c.Error
		case !c.Eligible():
			verb, detail = "blocked "+c.Action, strings.Join(c.Blockers, "; ")
		}
		fmt.Fprintf(w, "%s\t#%03d\t%s\t%s\t%s\n", verb, c.Number, c.Name, detail, c.Path)
		for _, o := range c.Orphaned {
			fmt.Fprintf(w, "  loses\t%s\n", o.Loss)
		}
	}
	unreadable := report.Unreadable
	for _, c := range report.Candidates {
		unreadable = append(unreadable, c.Unreadable...)
	}
	printUnreadable(w, unreadable)
	note := unreadableNote(summary.Unreadable)
	switch {
	case apply:
		fmt.Fprintf(w, "archived %d, deleted %d and reclaimed %d of %d environments%s\n", summary.Archived, summary.Deleted, summary.Reclaimed, summary.Scanned, note)
	case summary.Eligible == 0:
		fmt.Fprintf(w, "nothing to archive, delete or reclaim across %d environments%s\n", summary.Scanned, note)
	default:
		fmt.Fprintf(w, "%d of %d environments are due%s; re-run with --apply to archive, delete or reclaim them\n", summary.Eligible, summary.Scanned, note)
	}
	return nil
}

func cleanupArchivedAfterCreate() {
	if err := sweepLifecycle(os.Stderr, time.Now()); err != nil {
		fmt.Fprintf(os.Stderr, "archive cleanup: %v; environment creation succeeded\n", err)
	}
}

// sweepLifecycle applies due automatic steps after environment creation. A
// blocked environment is left for xwing env gc to explain, and a cursor bounds
// archive assessment so blocked archives do not starve later ones.
func sweepLifecycle(w io.Writer, now time.Time) error {
	cursorPath := filepath.Join(env.Home(), "archive-gc.cursor")
	data, err := os.ReadFile(cursorPath)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read cleanup cursor: %w", err)
	}
	report, passErr := lifecyclePass(env.LifecycleOptions{Now: now, ArchiveLimit: 4, AfterID: strings.TrimSpace(string(data))}, true)
	if assessmentFailed(report, passErr) {
		return passErr
	}
	for _, c := range report.Candidates {
		if c.Error != "" {
			passErr = nil
		}
		if c.Applied && c.Action == env.LifecycleArchive {
			fmt.Fprintf(w, "archive cleanup: archived #%03d after its idle window\n", c.Number)
		} else if c.Applied && c.Action == env.LifecycleReclaim {
			fmt.Fprintf(w, "archive cleanup: reclaimed #%03d, its creation was interrupted\n", c.Number)
		} else if c.Applied {
			fmt.Fprintf(w, "archive cleanup: deleted #%03d after its archive retention window with no unsaved work\n", c.Number)
		}
	}
	return errors.Join(passErr, saveArchiveCursor(cursorPath, report.NextCursor))
}

// assessmentFailed reports a pass that failed before assessing any
// environment, which has no summary to print and no cursor to advance.
func assessmentFailed(report env.LifecycleReport, err error) bool {
	return err != nil && report.Scanned == 0 && len(report.Candidates) == 0
}

func saveArchiveCursor(path, cursor string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".archive-gc-cursor-")
	if err != nil {
		return fmt.Errorf("create cleanup cursor: %w", err)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, writeErr := f.WriteString(cursor + "\n")
	closeErr := f.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("write cleanup cursor: %w", err)
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return fmt.Errorf("save cleanup cursor: %w", err)
	}
	return nil
}
