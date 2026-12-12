package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/wingstack-dev/xwing/internal/env"
)

// ageUnits extends Go's duration units with the day and week a retention window
// is normally written in, so --idle 7d and --older-than 4h both read naturally.
var ageUnits = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)(w|d|h|ms|us|ns|m|s)`)

// parseAge reads a duration that may use w and d alongside Go's own units, and
// accepts them combined, as in 1w2d or 3h30m. A bare zero asks for no window at
// all and is the one accepted value that carries no unit.
func parseAge(flag, value string) (time.Duration, error) {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0, fmt.Errorf("%s needs a duration such as 7d, 4h or 90m", flag)
	}
	if strings.HasPrefix(text, "-") {
		return 0, fmt.Errorf("%s %q must not be negative", flag, value)
	}
	if zero, err := strconv.ParseFloat(text, 64); err == nil && zero == 0 {
		return 0, nil
	}
	matches := ageUnits.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return 0, fmt.Errorf("%s %q: expected a duration such as 7d, 4h or 90m", flag, value)
	}
	var total time.Duration
	end := 0
	for _, m := range matches {
		if m[0] != end {
			return 0, fmt.Errorf("%s %q: expected a duration such as 7d, 4h or 90m", flag, value)
		}
		end = m[1]
		amount, err := strconv.ParseFloat(text[m[2]:m[3]], 64)
		if err != nil {
			return 0, fmt.Errorf("%s %q: %w", flag, value, err)
		}
		switch text[m[4]:m[5]] {
		case "w":
			total += time.Duration(amount * float64(7*24*time.Hour))
		case "d":
			total += time.Duration(amount * float64(24*time.Hour))
		default:
			unit, err := time.ParseDuration(text[m[2]:m[5]])
			if err != nil {
				return 0, fmt.Errorf("%s %q: %w", flag, value, err)
			}
			total += unit
		}
	}
	if end != len(text) {
		return 0, fmt.Errorf("%s %q: expected a duration such as 7d, 4h or 90m", flag, value)
	}
	return total, nil
}

// reclaimSummary leads the JSON stream as a single line, so a caller can `head -1`
// for the totals and read the item records that follow one at a time.
type reclaimSummary struct {
	Scanned   int   `json:"scanned"`
	Items     int   `json:"items"`
	Bytes     int64 `json:"bytes"`
	Applied   bool  `json:"applied"`
	Removed   int   `json:"removed"`
	Reclaimed int64 `json:"reclaimed_bytes"`
	Skipped   int   `json:"skipped,omitempty"`
	// Unreadable counts entries the pass could not read and left in place.
	Unreadable int `json:"unreadable,omitempty"`
}

// skippedRecord follows the items in JSON output, one per dependency tree a
// pass left alone.
type skippedRecord struct {
	Kind string `json:"kind"`
	env.SkippedInstall
}

const envReclaimHelp = `Recover disk from rebuildable environment data and exchange scratch.

Usage:
  xwing env reclaim [--idle <duration>] [--older-than <duration>] [--dependencies] [--apply] [-o pretty|json|plain]

Active and archived environments keep build output that their own tooling recreates.
reclaim reports that storage and, with --apply, removes it. Environments, worktrees,
branches, and authored files stay intact. Foreign entries in .exchange are
scratch; --apply removes them. Handoff envelopes, receipts, and artifacts stay intact.

Five kinds are reported:

  build-output      a directory named for generated content that the repository
                    also ignores, so a tracked directory sharing the name is
                    never a candidate; one holding a tracked file or a
                    repository is kept, and removal checks again
  scratch           a direct child of .exchange outside the handoff-owned
                    envelopes, receipts, and artifacts directories
  command-scratch   a completed owned env exec --scratch scope; active and
                    uncertain owners are preserved
  dependencies      a node_modules tree that a config.yaml dependency or the
                    repository's .xwing-env.yaml install command rebuilds from
                    a lockfile that remains, reported only with --dependencies
  orphan-candidate  a candidate tool tree whose environment no longer exists

Two windows bound a pass, and storage is reported only when both hold. --idle
asks how long the environment has been untouched, measured the way automatic
archiving measures activity. --older-than asks how long the storage itself has
been untouched, measured from the newest file in it, so an artifact a build just
produced survives even in an idle environment. Removal measures each item again
and keeps one that changed after the report or can no longer be read in full. Orphaned candidate trees answer
to --older-than alone, because no environment resolves them. Completed command
scratch ignores both windows after ownership confirms cleanup.

Durations accept w and d alongside Go's units, combined where it helps: 7d, 4h,
1w, 90m, 1w2d, 3h30m.

With --dependencies, reclaim also lists each node_modules tree it found but
leaves alone, with the reason: no declaration or install command rebuilds it,
its lockfile is missing or untracked, the repository cannot be read, Git does
not ignore the whole directory or tracks a file in it, or a symlink or another
repository lies between it and its worktree. Removal repeats every check
against the worktree as it is then and keeps an install holding a repository.

Sizes count the blocks deletion frees, not file lengths. Files with further hard
links count only when every link is reclaimed, and a pnpm virtual store on the
same device as pnpm's store counts as shared, because pnpm clones, reflinks or
hard-links its files from that store.

Run xwing env repair or xwing app install to reinstall dependencies, or the
repository's own build.

An entry the pass cannot read, such as a directory owned by another user or an
archive without a readable manifest, is listed as unreadable with its reason and
kept; when you own it, the line gives the chmod command that makes it readable.
Without --apply the pass still succeeds. With --apply it removes everything else
it reported, then exits 1.

Flags:
  --idle <duration>        how long an environment must be idle (default: 7d)
  --older-than <duration>  how long the storage itself must be untouched
                           (default: 0, which accepts any age)
  --dependencies           also report installs a lockfile can rebuild
  --apply                  remove the reported storage
  -o <fmt>                 output format: pretty|json|plain (json when piped)

JSON output leads with a one-line summary object, then one object per item,
then one skipped-dependencies object per tree left alone, then one unreadable
object per entry the pass could not read.
`

func cmdEnvReclaim(args []string) error {
	if helpRequested(args) {
		fmt.Print(envReclaimHelp)
		return nil
	}
	var out, idle, olderThan string
	var apply, deps bool
	rest, err := extractFlags(args,
		map[string]*string{"o": &out, "idle": &idle, "older-than": &olderThan},
		map[string]*bool{"apply": &apply, "dependencies": &deps})
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("reclaim", rest); err != nil {
		return err
	}
	window := env.DefaultReclaimIdle
	if idle != "" {
		if window, err = parseAge("--idle", idle); err != nil {
			return err
		}
	}
	var age time.Duration
	if olderThan != "" {
		if age, err = parseAge("--older-than", olderThan); err != nil {
			return err
		}
	}
	return runEnvReclaim(os.Stdout, env.ReclaimOptions{
		Now: time.Now(), Idle: window, OlderThan: age, Dependencies: deps,
	}, apply, out)
}

func runEnvReclaim(w io.Writer, opts env.ReclaimOptions, apply bool, out string) error {
	report, err := env.ReclaimableItems(opts)
	if err != nil {
		return err
	}
	summary := reclaimSummary{Scanned: report.Scanned, Items: len(report.Items), Bytes: report.Bytes, Applied: apply, Skipped: len(report.Skipped), Unreadable: len(report.Unreadable)}
	var failures []error
	removed := make([]bool, len(report.Items))
	if apply {
		for i, item := range report.Items {
			if err := env.Reclaim(item); err != nil {
				if entry, ok := env.UnreadableFrom(err); ok {
					report.Unreadable = env.MergeUnreadable(report.Unreadable, []env.Unreadable{entry})
					continue
				}
				failures = append(failures, fmt.Errorf("%s: %w", item.Path, err))
				continue
			}
			removed[i] = true
			summary.Removed++
			summary.Reclaimed += item.Bytes
		}
	}
	summary.Unreadable = len(report.Unreadable)
	if apply && len(report.Unreadable) > 0 {
		failures = append(failures, unreadableError(len(report.Unreadable)))
	}
	printErr := printReclaimReport(w, summary, report, removed, apply, out)
	return errors.Join(errors.Join(failures...), printErr)
}

// unreadableRecord follows a pass's other records in JSON output, one per
// entry it could not read.
type unreadableRecord struct {
	Kind string `json:"kind"`
	env.Unreadable
}

func encodeUnreadable(encoder *json.Encoder, entries []env.Unreadable) error {
	for _, entry := range entries {
		if err := encoder.Encode(unreadableRecord{Kind: "unreadable", Unreadable: entry}); err != nil {
			return err
		}
	}
	return nil
}

// printUnreadable lists at most maintainListLimit entries a pass could not
// read, each with the command that makes it readable when the user owns it.
func printUnreadable(w io.Writer, entries []env.Unreadable) {
	for i, entry := range entries {
		if i == maintainListLimit {
			fmt.Fprintf(w, "unreadable\t... %d more; -o json lists every one\n", len(entries)-i)
			break
		}
		fix := ""
		if entry.Fix != "" {
			fix = "; to make it readable: " + entry.Fix
		}
		fmt.Fprintf(w, "unreadable\t%s\t%s%s\n", entry.Path, entry.Reason, fix)
	}
}

// unreadableError fails a pass that changes files when it had to leave
// entries it could not read, so a scheduler records the run as failed.
func unreadableError(n int) error {
	return fmt.Errorf("%s could not be read; nothing unreadable was removed", entryCount(n))
}

func unreadableNote(n int) string {
	if n == 0 {
		return ""
	}
	return "; " + entryCount(n) + " could not be read"
}

func entryCount(n int) string {
	if n == 1 {
		return "1 entry"
	}
	return fmt.Sprintf("%d entries", n)
}

func printReclaimReport(w io.Writer, summary reclaimSummary, report env.ReclaimReport, removed []bool, apply bool, out string) error {
	if wantJSON(out) {
		encoder := json.NewEncoder(w)
		if err := encoder.Encode(summary); err != nil {
			return err
		}
		for _, item := range report.Items {
			if err := encoder.Encode(item); err != nil {
				return err
			}
		}
		for _, skipped := range report.Skipped {
			if err := encoder.Encode(skippedRecord{Kind: "skipped-dependencies", SkippedInstall: skipped}); err != nil {
				return err
			}
		}
		return encodeUnreadable(encoder, report.Unreadable)
	}
	for i, item := range report.Items {
		verb := "reclaimable"
		if apply {
			verb = "kept"
			if removed[i] {
				verb = "removed"
			}
		}
		where := item.Repo
		if where == "" {
			where = item.SessionID
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", verb, item.Kind, humanBytes(item.Bytes), where, item.Path)
	}
	for _, skipped := range report.Skipped {
		fmt.Fprintf(w, "skipped\t%s\t%s\t%s\t%s\n", env.ReclaimDependencies, skipped.Repo, skipped.Path, skipped.Reason)
	}
	printUnreadable(w, report.Unreadable)
	note := unreadableNote(summary.Unreadable)
	switch {
	case apply:
		fmt.Fprintf(w, "reclaimed %s from %d of %d items across %d environments%s\n",
			humanBytes(summary.Reclaimed), summary.Removed, summary.Items, summary.Scanned, note)
	case summary.Items == 0:
		fmt.Fprintf(w, "nothing to reclaim across %d environments%s\n", summary.Scanned, note)
	default:
		fmt.Fprintf(w, "%s reclaimable in %d items across %d environments%s; re-run with --apply to remove it\n",
			humanBytes(summary.Bytes), summary.Items, summary.Scanned, note)
	}
	return nil
}

func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%dB", n)
	}
	value, exponent := float64(n)/unit, 0
	for value >= unit && exponent < 3 {
		value /= unit
		exponent++
	}
	return fmt.Sprintf("%.1f%cB", value, "KMGT"[exponent])
}
