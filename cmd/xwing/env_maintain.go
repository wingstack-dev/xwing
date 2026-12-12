package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/bits"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/wingstack-dev/xwing/internal/config"
	"github.com/wingstack-dev/xwing/internal/env"
)

const gib = int64(1) << 30

// goCacheInUse spares cache entries a running build may hold: Go refreshes an
// entry's mtime when a build uses it, at most once an hour.
const goCacheInUse = 2 * time.Hour

// junkQuietPeriod keeps junk a lint or test run may still be writing.
const junkQuietPeriod = time.Hour

// containerMinAge spares containers an agent may still be using.
const containerMinAge = 24 * time.Hour

// maintainBackgroundCommand runs one detached maintenance pass; it is not a
// user-facing command.
const maintainBackgroundCommand = "__maintain"

const envMaintainHelp = `Keep the disk that parallel environment work fills in check.

Usage:
  xwing env maintain [--dry-run] [--prune-containers] [--defer-when-busy] [-o pretty|json|plain]
  xwing env maintain --install-timer | --remove-timer

One pass, safe to repeat:

  go cache    when the Go build cache (go env GOCACHE) exceeds
              maintenance.go_cache_max_gb (default 15), remove its least recently used
              entries until it holds 80% of that, so the cache stays warm and
              the next trim is not due at once. Entries used in the last two
              hours are kept, since a running build may hold them.
  storage     when envs, candidates and scratch under the Xwing home exceed
              maintenance.storage_max_gb (default 100), reclaim build output,
              exchange scratch and orphaned candidates largest first until
              storage holds 80% of the limit or no eligible items remain; if
              still above target, archive the oldest idle unheld environments
              in place (dehydrating snapshottable worktrees while preserving
              modified/untracked files, .exchange, .scratch, and .evidence)
              until storage holds 80% of the limit or no eligible environments
              remain; if still above target, delete archives least recently
              active first, only those that pass every env gc deletion guard,
              however recently archived. Each deletion is listed in the report.
              Every environment qualifies, however recently used; only storage
              and environments untouched for maintenance.storage_protect_hours
              (default 24) are touched.
              Completed command scratch is removed even below the limit; active
              and uncertain owners are preserved. Storage that cannot be read
              is listed as unreadable and the total shown as "at least"; below
              the limit that way, the limit state is unknown and only command
              scratch is reclaimed.
              Dependency installs require env reclaim --dependencies.
  junk        remove .lintcache, .lint-cache, .golangci-cache, .tmp and
              .claude-scratch from environment worktrees when Git ignores them,
              they hold no tracked file or repository, and nothing in them
              changed for an hour.
  pnpm store  at most once a week during an idle non-dry-run pass, run
              pnpm store prune when pnpm is installed and no pnpm process is
              running.
  idle        list active and archived environments untouched for
              maintenance.idle_days, with their size and the command that
              deletes each. Environments are never removed here. Background
              passes skip this walk.
  containers  list Docker containers named with maintenance.container_prefixes
              that were created, and if stopped have been stopped, more than a
              day ago. --prune-containers removes the stopped ones with their
              anonymous volumes; running ones are only listed.

When no scheduled timer is installed, Xwing also runs the pass in the background
at lowered CPU and I/O priority, never delaying the command and deferring while
the host is busy, after commands that
add disk (env set, create, add, attach, adopt, exec, refresh, repair; tool
install; app install, build, test, run) once maintenance.interval_hours have
passed or the Go cache has likely outgrown its limit. A lock keeps one pass at a
time, and a pass that finds another running exits 0; the last background report
is in ~/.xwing/maintain.log.

A pass without --dry-run exits 1 after finishing when any entry could not be
read, so the timer's log records it; the report says why and, for entries you
own, gives the chmod command that makes them readable.

With maintenance.free_space_warn_gb and an absolute maintenance.free_space_path
set, those same commands first print a warning to stderr when that filesystem
has fewer GiB free than the threshold, then run unchanged. An unreadable path
also warns. The warning is off by default.

Configure limits in ~/.xwing/config.yaml:

  maintenance:
    go_cache_max_gb: 15
    storage_max_gb: 100
    storage_protect_hours: 24
    idle_days: 7
    archive_after_days: 14        # gc archives an environment idle this long
    delete_archive_after_days: 30 # gc deletes clean pushed archives this old
    interval_hours: 6
    container_prefixes: [pg-, sw-pg-]
    free_space_warn_gb: 20       # off unless set
    free_space_path: /mnt/c
    disposable_ignored: [.t3/caches] # ignored directories this machine regenerates

Flags:
  --dry-run           report sizes and what a pass would remove, changing nothing
  --prune-containers  remove the stopped leftover containers
  --defer-when-busy   exit 0 without running when host load is high or Sparkwing
                      reports admitted or queued work, and run at lowered CPU
                      and I/O priority otherwise (used by background passes)
  --install-timer     schedule env gc --apply followed by this pass: a systemd
                      user timer on Linux, first 15 minutes after it starts, or
                      a launchd agent on macOS, first one interval after it
                      loads, then every interval_hours. Both run at low CPU and
                      idle or background I/O priority and never defer, so a
                      machine that is always busy still gets its pass. gc keeps
                      every held, running or dirty environment, and never
                      deletes an archive whose repository is gone. The agent
                      writes the last run to ~/.xwing/maintain-scheduled.log.
  --remove-timer      stop and remove that timer or agent
  -o <fmt>            output format: pretty|json|plain (json when piped)

JSON output leads with a one-line summary record, then one record per junk
directory, idle environment, container and unreadable entry, each with a kind
field. Text output lists at most 20 of each.
`

// maintainOptions selects what a pass may change.
type maintainOptions struct {
	DryRun          bool
	PruneContainers bool
	DeferWhenBusy   bool
	SkipIdle        bool
}

// pnpmPruneInterval spaces automatic pnpm store prune passes.
const pnpmPruneInterval = 7 * 24 * time.Hour

// maintainReport is everything one pass found and did.
type maintainReport struct {
	DryRun     bool
	Deferred   string
	GoCache    *env.CacheTrim
	GoCacheMax int64
	Storage    *env.StorageTrim
	StorageMax int64
	Junk       []env.Reclaimable
	JunkBytes  int64
	Deletions  []storageDeletion
	Idle       []env.IdleEnvironment
	Containers []env.Container
	Removed    map[string]bool
	Unreadable []env.Unreadable
	Warnings   []string
	PnpmPruned bool
}

// maintainSummary leads the JSON stream; one record per junk directory, idle
// environment and container follows it.
type maintainSummary struct {
	Kind       string           `json:"kind"`
	DryRun     bool             `json:"dry_run"`
	Deferred   string           `json:"deferred,omitempty"`
	GoCache    *env.CacheTrim   `json:"go_cache,omitempty"`
	GoCacheMax int64            `json:"go_cache_max_bytes"`
	Storage    *env.StorageTrim `json:"storage,omitempty"`
	StorageMax int64            `json:"storage_max_bytes"`
	Junk       int              `json:"junk"`
	JunkBytes  int64            `json:"junk_bytes"`
	Idle       int              `json:"idle"`
	Containers int              `json:"containers"`
	Unreadable int              `json:"unreadable,omitempty"`
	Warnings   []string         `json:"warnings,omitempty"`
	PnpmPruned bool             `json:"pnpm_pruned,omitempty"`
}

type idleRecord struct {
	Kind string `json:"kind"`
	env.IdleEnvironment
}

type containerRecord struct {
	Kind string `json:"kind"`
	env.Container
	Removed bool `json:"removed"`
}

// maintainListLimit bounds each list in text output; JSON carries every record.
const maintainListLimit = 20

func cmdEnvMaintain(args []string) error {
	if helpRequested(args) {
		fmt.Print(envMaintainHelp)
		return nil
	}
	var out string
	var opts maintainOptions
	var install, remove bool
	rest, err := extractFlags(args, map[string]*string{"o": &out}, map[string]*bool{
		"dry-run": &opts.DryRun, "prune-containers": &opts.PruneContainers,
		"defer-when-busy": &opts.DeferWhenBusy,
		"install-timer":   &install, "remove-timer": &remove,
	})
	if err != nil {
		return err
	}
	if err := rejectEnvPositionals("maintain", rest); err != nil {
		return err
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	limits := cfg.Maintenance.WithDefaults()
	switch {
	case install && remove:
		return errors.New("--install-timer and --remove-timer are mutually exclusive")
	case install:
		return installMaintainTimer(os.Stdout, limits)
	case remove:
		return removeMaintainTimer(os.Stdout)
	}
	if !opts.DryRun {
		release, err := lockMaintenance()
		if errors.Is(err, errMaintenanceBusy) {
			fmt.Fprintln(os.Stderr, "xwing: another maintenance pass is running; this pass is skipped")
			return nil
		}
		if err != nil {
			return err
		}
		defer release()
	}
	if opts.DeferWhenBusy {
		lowerMaintainPriority()
	}
	report := runMaintenance(context.Background(), limits, opts)
	if err := printMaintainReport(os.Stdout, report, out); err != nil {
		return err
	}
	if !opts.DryRun && len(report.Unreadable) > 0 {
		return unreadableError(len(report.Unreadable))
	}
	return nil
}

// runMaintenance performs one pass. Each part degrades to a warning so one
// unavailable tool never stops the rest.
func runMaintenance(ctx context.Context, limits config.Maintenance, opts maintainOptions) maintainReport {
	return runMaintenanceWithBusyCheck(ctx, limits, opts, defaultMaintainBusyCheck)
}

func runMaintenanceWithBusyCheck(ctx context.Context, limits config.Maintenance, opts maintainOptions, busyCheck func(context.Context) string) maintainReport {
	now := time.Now()
	report := maintainReport{
		DryRun: opts.DryRun, GoCacheMax: int64(limits.GoCacheMaxGB) * gib,
		StorageMax: int64(limits.StorageMaxGB) * gib, Removed: map[string]bool{},
	}
	if opts.DeferWhenBusy && busyCheck != nil {
		if reason := busyCheck(ctx); reason != "" {
			report.Deferred = reason
			return report
		}
	}
	warn := func(format string, a ...any) { report.Warnings = append(report.Warnings, fmt.Sprintf(format, a...)) }

	if dir, err := goCacheDir(ctx); err != nil {
		warn("go cache: %v", err)
	} else if trim, err := env.TrimGoCache(dir, report.GoCacheMax, report.GoCacheMax*4/5, now.Add(-goCacheInUse), opts.DryRun); err != nil {
		warn("go cache: %v", err)
	} else {
		report.GoCache = &trim
	}

	junk, err := env.JunkItems(now, junkQuietPeriod)
	if err != nil {
		warn("junk: %v", err)
	}
	for _, item := range junk {
		if !opts.DryRun {
			removed, err := env.RemoveJunk(item, now.Add(-junkQuietPeriod))
			if err != nil {
				warn("junk: %s: %v", item.Path, err)
			}
			if !removed || err != nil {
				continue
			}
		}
		report.Junk = append(report.Junk, item)
		report.JunkBytes += item.Bytes
	}
	storageTarget, protect := report.StorageMax*4/5, time.Duration(limits.StorageProtectHours)*time.Hour
	trim, err := env.TrimStorage(now, report.StorageMax, storageTarget, protect, opts.DryRun)
	report.Storage = &trim
	if err != nil {
		warn("storage: %v", err)
	}
	if trim.Before > report.StorageMax && trim.After > storageTarget {
		var failures []error
		report.Deletions, failures = trimStorageByDeleting(now, storageTarget, protect, opts.DryRun, &trim)
		for _, failure := range failures {
			warn("storage: %v", failure)
		}
	}

	var idleUnreadable []env.Unreadable
	if !opts.SkipIdle {
		idle, unreadable, err := env.IdleEnvironments(now, time.Duration(limits.IdleDays)*24*time.Hour)
		if err != nil {
			warn("idle environments: %v", err)
		}
		report.Idle = idle
		idleUnreadable = unreadable
	}
	report.Unreadable = env.MergeUnreadable(trim.Unreadable, idleUnreadable)

	if report.Containers, err = env.LeftoverContainers(ctx, now, containerMinAge, limits.ContainerPrefixes); err != nil {
		warn("containers: %v", err)
	}
	if opts.PruneContainers && !opts.DryRun {
		for _, c := range report.Containers {
			if c.Running {
				continue
			}
			if err := env.RemoveContainer(ctx, c); err != nil {
				warn("containers: %v", err)
				continue
			}
			report.Removed[c.ID] = true
		}
	}

	prevStamp, _ := readMaintainStamp()
	pnpmPrunedAt := prevStamp.PnpmPrunedAt
	if !opts.DryRun && now.Sub(pnpmPrunedAt) >= pnpmPruneInterval {
		attempted, pruned, err := prunePnpmStoreIfIdle(ctx)
		if attempted {
			pnpmPrunedAt = now
		}
		if err != nil {
			warn("pnpm store: %v", err)
		} else if pruned {
			report.PnpmPruned = true
		}
	}

	if !opts.DryRun {
		stamp := maintainStamp{At: now, PnpmPrunedAt: pnpmPrunedAt}
		if report.GoCache != nil {
			stamp.GoCache, stamp.GoCacheBytes = report.GoCache.Dir, report.GoCache.After
		}
		stamp.DiskUsed = diskUsed(stampDiskPath(stamp))
		if err := writeMaintainStamp(stamp); err != nil {
			warn("stamp: %v", err)
		}
	}
	return report
}

// storageDeletion is an archive the storage budget deleted, or would delete
// in a dry run.
type storageDeletion struct {
	Kind      string `json:"kind"`
	SessionID string `json:"session_id"`
	Number    int    `json:"number,omitempty"`
	Name      string `json:"name,omitempty"`
	Path      string `json:"path"`
	Bytes     int64  `json:"bytes"`
	Deleted   bool   `json:"deleted"`
}

// trimStorageByDeleting deletes archives, least recently active first, until
// storage reaches target. Only archives that pass every automatic deletion
// guard qualify, whatever maintenance.delete_archive_after_days says, and none
// archived or active within protect.
func trimStorageByDeleting(now time.Time, target int64, protect time.Duration, dryRun bool, trim *env.StorageTrim) ([]storageDeletion, []error) {
	order, err := env.StorageDeletionOrder(now, protect)
	if err != nil {
		return nil, []error{err}
	}
	var deletions []storageDeletion
	var failures []error
	for _, s := range order {
		if trim.After <= target {
			break
		}
		if !env.AssessStorageDelete(s, now, protect).Eligible() {
			continue
		}
		d := storageDeletion{Kind: "storage_delete", SessionID: s.ID, Number: s.Number, Name: s.Name, Path: env.SessionStoragePath(s), Bytes: env.ArchiveStorageBytes(s)}
		if !dryRun {
			if err := deleteArchiveForStorage(s, now, protect); err != nil {
				failures = append(failures, fmt.Errorf("delete #%03d: %w", s.Number, err))
				continue
			}
			d.Deleted = true
		}
		trim.After = max(trim.After-d.Bytes, 0)
		trim.Deleted++
		deletions = append(deletions, d)
	}
	return deletions, failures
}

func deleteArchiveForStorage(s env.Session, now time.Time, protect time.Duration) error {
	_, err := deleteEnvironment(s, s.ID, func() (env.DeleteReport, error) {
		return env.PreviewDelete("id:"+s.ID, false)
	}, func(r *env.Retirement) error {
		return r.CheckStorageDelete(now, protect)
	}, func(r *env.Retirement) (env.DeleteReport, error) {
		return r.StorageDelete(now, protect)
	})
	return err
}

func defaultMaintainBusyCheck(ctx context.Context) string {
	return maintainBusyReason(ctx, hostLoad1, runtime.NumCPU(), querySparkwingQueue)
}

type sparkwingQueuePayload struct {
	Resources []struct {
		Held float64 `json:"held"`
	} `json:"resources"`
	Holders         []json.RawMessage `json:"holders"`
	Waiters         []json.RawMessage `json:"waiters"`
	ExpectedClearMS int64             `json:"expected_clear_ms"`
}

func maintainBusyReason(
	ctx context.Context,
	loadFn func() (float64, bool),
	numCPU int,
	queueFn func(context.Context) ([]byte, error),
) string {
	if numCPU > 0 && loadFn != nil {
		if load1, ok := loadFn(); ok && load1 > float64(numCPU)*0.8 {
			return fmt.Sprintf("host load %.2f exceeds 80%% of %d cores", load1, numCPU)
		}
	}
	if queueFn != nil {
		data, err := queueFn(ctx)
		if err == nil && len(data) > 0 {
			var q sparkwingQueuePayload
			if json.Unmarshal(data, &q) == nil {
				if q.ExpectedClearMS > 0 || len(q.Waiters) > 0 {
					return "sparkwing has queued work"
				}
				if len(q.Holders) > 0 {
					return "sparkwing has admitted work"
				}
				for _, r := range q.Resources {
					if r.Held > 0 {
						return "sparkwing has admitted work"
					}
				}
			}
		}
	}
	return ""
}

func querySparkwingQueue(ctx context.Context) ([]byte, error) {
	bin, err := exec.LookPath("sparkwing")
	if err != nil {
		home, herr := os.UserHomeDir()
		if herr != nil {
			return nil, err
		}
		candidate := filepath.Join(home, ".local", "bin", "sparkwing")
		if _, serr := os.Stat(candidate); serr != nil {
			return nil, err
		}
		bin = candidate
	}
	qctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return exec.CommandContext(qctx, bin, "queue", "list", "-o", "json").Output()
}

func prunePnpmStoreIfIdle(ctx context.Context) (attempted, pruned bool, err error) {
	if _, err := exec.LookPath("pnpm"); err != nil {
		return false, false, nil
	}
	// safety: require an explicit idle verdict from pgrep; missing pgrep or errors fail closed.
	pgrep, err := exec.LookPath("pgrep")
	if err != nil {
		return false, false, nil
	}
	if err := exec.CommandContext(ctx, pgrep, "-x", "pnpm").Run(); err == nil {
		return false, false, nil
	} else {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			return false, false, nil
		}
	}
	pctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(pctx, "pnpm", "store", "prune").CombinedOutput(); err != nil {
		return true, false, fmt.Errorf("pnpm store prune: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return true, true, nil
}

func goCacheDir(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "go", "env", "GOCACHE").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOCACHE: %w", err)
	}
	dir := strings.TrimSpace(string(out))
	if dir == "" || dir == "off" || !filepath.IsAbs(dir) {
		return "", fmt.Errorf("no build cache (GOCACHE=%q)", dir)
	}
	return dir, nil
}

func printMaintainReport(w io.Writer, r maintainReport, out string) error {
	if wantJSON(out) {
		encoder := json.NewEncoder(w)
		records := []any{maintainSummary{
			Kind: "summary", DryRun: r.DryRun, Deferred: r.Deferred, GoCache: r.GoCache, GoCacheMax: r.GoCacheMax,
			Storage: r.Storage, StorageMax: r.StorageMax,
			Junk: len(r.Junk), JunkBytes: r.JunkBytes, Idle: len(r.Idle), Containers: len(r.Containers),
			Unreadable: len(r.Unreadable), Warnings: r.Warnings, PnpmPruned: r.PnpmPruned,
		}}
		for _, item := range r.Junk {
			records = append(records, item)
		}
		for _, d := range r.Deletions {
			records = append(records, d)
		}
		for _, e := range r.Idle {
			records = append(records, idleRecord{"idle", e})
		}
		for _, c := range r.Containers {
			records = append(records, containerRecord{"container", c, r.Removed[c.ID]})
		}
		for _, record := range records {
			if err := encoder.Encode(record); err != nil {
				return err
			}
		}
		return encodeUnreadable(encoder, r.Unreadable)
	}
	if r.Deferred != "" {
		fmt.Fprintf(w, "deferred\t%s\n", r.Deferred)
		return nil
	}
	would := func(done, planned string) string {
		if r.DryRun {
			return planned
		}
		return done
	}
	more := func(kind string, n int) {
		if n > maintainListLimit {
			fmt.Fprintf(w, "%s\t... %d more; -o json lists every one\n", kind, n-maintainListLimit)
		}
	}
	if c := r.GoCache; c != nil {
		switch {
		case c.Removed == 0:
			fmt.Fprintf(w, "go cache\t%s\twithin limit %s\t%s\n", humanBytes(c.Before), humanBytes(r.GoCacheMax), c.Dir)
		default:
			fmt.Fprintf(w, "go cache\t%s -> %s\t%s %d of %d files over limit %s\t%s\n", humanBytes(c.Before), humanBytes(c.After),
				would("removed", "would remove"), c.Removed, c.Files, humanBytes(r.GoCacheMax), c.Dir)
		}
	}
	if s := r.Storage; s != nil {
		size, after := humanBytes(s.Before), humanBytes(s.After)
		if !s.Measured {
			size, after = "at least "+size, "at least "+after
		}
		deleted := ""
		if s.Deleted > 0 {
			deleted = fmt.Sprintf(", %s %d archives", would("deleted", "would delete"), s.Deleted)
		}
		switch {
		case s.Removed == 0 && s.Archived == 0 && s.Before <= r.StorageMax && !s.Measured:
			fmt.Fprintf(w, "storage\t%s\tlimit state unknown: %s could not be measured; limit %s\t%s\n",
				size, entryCount(len(s.Unreadable)), humanBytes(r.StorageMax), strings.Join(s.Dirs, ", "))
		case s.Removed == 0 && s.Archived == 0 && s.Before <= r.StorageMax:
			fmt.Fprintf(w, "storage\t%s\twithin limit %s\t%s\n", size, humanBytes(r.StorageMax), strings.Join(s.Dirs, ", "))
		case s.Archived > 0:
			fmt.Fprintf(w, "storage\t%s -> %s\t%s %d of %d items, %s %d environments%s; limit %s\t%s\n", size, after,
				would("removed", "would remove"), s.Removed, s.Items, would("archived", "would archive"), s.Archived, deleted, humanBytes(r.StorageMax), strings.Join(s.Dirs, ", "))
		default:
			fmt.Fprintf(w, "storage\t%s -> %s\t%s %d of %d items%s; limit %s\t%s\n", size, after,
				would("removed", "would remove"), s.Removed, s.Items, deleted, humanBytes(r.StorageMax), strings.Join(s.Dirs, ", "))
		}
	}
	for _, d := range r.Deletions {
		fmt.Fprintf(w, "storage\t%s archive #%03d %s\t%s\t%s\n", would("deleted", "would delete"), d.Number, d.Name, humanBytes(d.Bytes), d.Path)
	}
	junk := append([]env.Reclaimable(nil), r.Junk...)
	sort.Slice(junk, func(i, j int) bool { return junk[i].Bytes > junk[j].Bytes })
	for i, item := range junk {
		if i == maintainListLimit {
			break
		}
		fmt.Fprintf(w, "junk\t%s\t%s\t%s\n", would("removed", "would remove"), humanBytes(item.Bytes), item.Path)
	}
	more("junk", len(junk))
	for i, e := range r.Idle {
		if i == maintainListLimit {
			break
		}
		state := "active"
		if e.Archived {
			state = "archived"
		}
		size := humanBytes(e.Bytes)
		if e.Unreadable > 0 {
			size = "at least " + size
		}
		fmt.Fprintf(w, "idle\t#%03d %s\t%s %dd\t%s\t%s\n", e.Number, e.Name, state, e.IdleDays, size, e.Reclaim)
	}
	more("idle", len(r.Idle))
	for _, c := range r.Containers {
		next := "docker rm -v " + c.Name
		switch {
		case r.Removed[c.ID]:
			next = "removed"
		case c.Running:
			next = "running; docker rm -f -v " + c.Name + " if abandoned"
		case !r.DryRun:
			next += " (or --prune-containers)"
		}
		fmt.Fprintf(w, "container\t%s\t%s since %s\t%s\n", c.Name, c.State, c.Created, next)
	}
	printUnreadable(w, r.Unreadable)
	for _, warning := range r.Warnings {
		fmt.Fprintf(w, "warning\t%s\n", warning)
	}
	if r.PnpmPruned {
		fmt.Fprintln(w, "pnpm store\tpruned")
	}
	fmt.Fprintf(w, "junk %s %s in %d directories; %d idle environments; %d leftover containers%s\n",
		would("removed", "reclaimable"), humanBytes(r.JunkBytes), len(r.Junk), len(r.Idle), len(r.Containers), unreadableNote(len(r.Unreadable)))
	return nil
}

// errMaintenanceBusy means another pass holds the lock and is doing the work.
var errMaintenanceBusy = errors.New("another maintenance pass is running")

// lockMaintenance holds the one-pass-at-a-time lock until release.
func lockMaintenance() (func(), error) {
	dir := filepath.Join(env.Home(), "locks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "maintain.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errMaintenanceBusy
		}
		return nil, err
	}
	return func() { f.Close() }, nil
}

// maintainStamp records the last pass so the due check costs one small read
// and one statfs instead of a walk of the cache.
type maintainStamp struct {
	At           time.Time `json:"at"`
	GoCache      string    `json:"go_cache,omitempty"`
	GoCacheBytes int64     `json:"go_cache_bytes"`
	DiskUsed     uint64    `json:"disk_used_bytes"`
	PnpmPrunedAt time.Time `json:"pnpm_pruned_at,omitempty"`
}

func maintainStampPath() string { return filepath.Join(env.Home(), "maintain.json") }

func readMaintainStamp() (maintainStamp, bool) {
	var stamp maintainStamp
	data, err := os.ReadFile(maintainStampPath())
	if err != nil || json.Unmarshal(data, &stamp) != nil {
		return stamp, false
	}
	return stamp, true
}

func writeMaintainStamp(stamp maintainStamp) error {
	data, err := json.Marshal(stamp)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(env.Home(), 0o755); err != nil {
		return err
	}
	tmp := maintainStampPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, maintainStampPath())
}

// stampDiskPath is where disk growth is measured: the cache's filesystem, which
// is the one a full cache fills.
func stampDiskPath(stamp maintainStamp) string {
	if stamp.GoCache != "" {
		return stamp.GoCache
	}
	return env.Home()
}

func diskUsed(path string) uint64 {
	var st unix.Statfs_t
	if unix.Statfs(path, &st) != nil {
		return 0
	}
	return (st.Blocks - st.Bfree) * uint64(st.Bsize)
}

// maintenanceDue reports whether a background pass should start. Without a
// stamp it records a baseline instead, so a fresh home (and every test home)
// waits one interval rather than starting a pass on its first command. Disk
// growth since the last pass bounds how large the cache can have become.
func maintenanceDue(now time.Time, limits config.Maintenance, used func(string) uint64) bool {
	stamp, ok := readMaintainStamp()
	if !ok {
		_ = os.MkdirAll(env.Home(), 0o755)
		stamp = maintainStamp{At: now}
		stamp.DiskUsed = used(stampDiskPath(stamp))
		_ = writeMaintainStamp(stamp)
		return false
	}
	if now.Sub(stamp.At) >= time.Duration(limits.IntervalHours)*time.Hour {
		return true
	}
	current := used(stampDiskPath(stamp))
	if current == 0 {
		return false
	}
	if stamp.DiskUsed == 0 || current <= stamp.DiskUsed {
		if stamp.DiskUsed == 0 || current < stamp.DiskUsed {
			stamp.DiskUsed = current
			_ = writeMaintainStamp(stamp)
		}
		return false
	}
	estimate := uint64(stamp.GoCacheBytes) + current - stamp.DiskUsed
	return estimate > uint64(limits.GoCacheMaxGB)*uint64(gib)
}

// maintainTriggers are the commands that add disk.
var maintainTriggers = map[string]map[string]bool{
	"env":  {"set": true, "create": true, "add": true, "attach": true, "adopt": true, "exec": true, "refresh": true, "repair": true},
	"tool": {"install": true},
	"app":  {"install": true, "build": true, "test": true, "run": true},
}

func addsDisk(cmd string, args []string) bool {
	return len(args) > 0 && maintainTriggers[cmd][args[0]] && !helpRequested(args[1:])
}

// freeSpace reports the bytes an unprivileged writer can still use at path.
func freeSpace(path string) (uint64, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return 0, err
	}
	hi, lo := bits.Mul64(st.Bavail, uint64(st.Bsize))
	if hi != 0 {
		return math.MaxUint64, nil
	}
	return lo, nil
}

// freeSpaceWarning returns the advisory for a filesystem below its configured
// free space, or "" when the warning is off or space is ample.
func freeSpaceWarning(m config.Maintenance, free func(string) (uint64, error)) string {
	if m.FreeSpaceWarnGB <= 0 {
		return ""
	}
	if m.FreeSpacePath == "" {
		return "maintenance.free_space_warn_gb is set without maintenance.free_space_path; free space not checked"
	}
	if !filepath.IsAbs(m.FreeSpacePath) {
		return fmt.Sprintf("maintenance.free_space_path %q must be absolute; free space not checked", m.FreeSpacePath)
	}
	avail, err := free(m.FreeSpacePath)
	if err != nil {
		return fmt.Sprintf("cannot measure free space at %s: %v", m.FreeSpacePath, err)
	}
	// safety: whole-GiB division keeps a huge threshold from overflowing.
	if avail/uint64(gib) >= uint64(m.FreeSpaceWarnGB) {
		return ""
	}
	return fmt.Sprintf("%s has %.1f GiB free, below maintenance.free_space_warn_gb (%d)", m.FreeSpacePath, float64(avail)/float64(gib), m.FreeSpaceWarnGB)
}

// warnLowFreeSpace prints the free space advisory before a command that adds
// disk. The command runs regardless; a config error is left for the command to report.
func warnLowFreeSpace(w io.Writer, cmd string, args []string) {
	if !addsDisk(cmd, args) {
		return
	}
	cfg, err := config.Load()
	if err != nil {
		return
	}
	if msg := freeSpaceWarning(cfg.Maintenance, freeSpace); msg != "" {
		fmt.Fprintln(w, "xwing: warning:", msg)
	}
}

var maintainTimerLoadedCheck = defaultMaintainTimerLoaded

func defaultMaintainTimerLoaded() bool {
	if runtime.GOOS == "darwin" {
		return launchctl("print", launchdDomain()+"/"+maintainUnit) == nil
	}
	return systemctlUser("is-enabled", maintainUnit+".timer") == nil
}

func maintainTimerInstalled() bool {
	if runtime.GOOS == "darwin" {
		path, err := maintainAgentPath()
		if err != nil {
			return false
		}
		if _, err := os.Stat(path); err != nil {
			return false
		}
		return maintainTimerLoadedCheck()
	}
	dir, err := systemdUserDir()
	if err != nil {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, maintainUnit+".timer")); err != nil {
		return false
	}
	return maintainTimerLoadedCheck()
}

// maintainIfDue starts a detached pass after a command that adds disk. It never
// waits for the pass or reports its failure, so the command's own result and
// timing are unchanged. When a scheduled timer is installed, the timer owns
// maintenance instead of spawning extra passes during interactive work.
func maintainIfDue(cmd string, args []string) {
	if !addsDisk(cmd, args) || maintainTimerInstalled() {
		return
	}
	cfg, err := config.Load()
	if err != nil || !maintenanceDue(time.Now(), cfg.Maintenance.WithDefaults(), diskUsed) {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	log, err := os.OpenFile(filepath.Join(env.Home(), "maintain.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer log.Close()
	child := backgroundMaintainCommand(self)
	// safety: the child must not hold the caller's stdout, or a shell capturing
	// this command's output would wait for the whole pass.
	child.Stdout, child.Stderr = log, log
	child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if child.Start() == nil {
		_ = child.Process.Release()
	}
}

// runMaintainBackground is the detached pass; a held lock means another pass
// is already doing the work.
func runMaintainBackground() error {
	lowerMaintainPriority()
	release, err := lockMaintenance()
	if err != nil {
		return nil
	}
	defer release()
	// safety: truncating only under the lock never cuts into a pass still writing.
	_ = os.Stdout.Truncate(0)
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	fmt.Printf("maintenance started %s\n", time.Now().Format(time.RFC3339))
	report := runMaintenance(context.Background(), cfg.Maintenance.WithDefaults(), maintainOptions{
		DeferWhenBusy: true,
		SkipIdle:      true,
	})
	return printMaintainReport(os.Stdout, report, "plain")
}

const maintainUnit = "xwing-maintain"

func systemdUserDir() (string, error) {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "systemd", "user"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "systemd", "user"), nil
}

func maintainUnits(exe, path, xwingHome string, intervalHours int) (service, timer string) {
	envLines := fmt.Sprintf("Environment=\"PATH=%s\"\n", path)
	if xwingHome != "" {
		envLines += fmt.Sprintf("Environment=\"XWING_HOME=%s\"\n", xwingHome)
	}
	service = fmt.Sprintf(`# Installed by xwing env maintain --install-timer
[Unit]
Description=xwing disk maintenance

[Service]
Type=oneshot
Nice=10
IOSchedulingClass=idle
ExecStart=-"%s" env gc --apply -o plain
ExecStart="%s" env maintain -o plain
%s`, exe, exe, envLines)
	timer = fmt.Sprintf(`# Installed by xwing env maintain --install-timer
[Unit]
Description=xwing disk maintenance every %d hours

[Timer]
OnActiveSec=15min
OnUnitActiveSec=%dh
Unit=%s.service

[Install]
WantedBy=timers.target
`, intervalHours, intervalHours, maintainUnit)
	return service, timer
}

// timerPath is the PATH the timer unit runs with. The interactive PATH carries
// whatever the login shell collected, such as WSL's /mnt/c entries, and the
// pass only needs xwing, go, git and docker.
func timerPath(exe, goBin, dockerBin string) string {
	var dirs []string
	seen := map[string]bool{}
	for _, dir := range []string{filepath.Dir(exe), goBin, dockerBin, "/usr/local/bin", "/usr/bin", "/bin"} {
		if dir != "" && !seen[dir] {
			seen[dir] = true
			dirs = append(dirs, dir)
		}
	}
	return strings.Join(dirs, ":")
}

// goToolchainBin names the real toolchain directory through GOROOT, because a
// version-manager shim such as asdf's needs its own environment, which a
// systemd unit does not have.
func goToolchainBin() string {
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return ""
	}
	root := strings.TrimSpace(string(out))
	if root == "" {
		return ""
	}
	return filepath.Join(root, "bin")
}

// dockerBin names the directory holding docker, which Docker Desktop installs
// outside the system directories.
func dockerBin() string {
	path, err := exec.LookPath("docker")
	if err != nil {
		return ""
	}
	return filepath.Dir(path)
}

func installMaintainTimer(w io.Writer, limits config.Maintenance) error {
	if runtime.GOOS == "darwin" {
		return installMaintainAgent(w, limits)
	}
	dir, err := systemdUserDir()
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	service, timer := maintainUnits(exe, timerPath(exe, goToolchainBin(), dockerBin()), os.Getenv("XWING_HOME"), limits.IntervalHours)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, body := range map[string]string{maintainUnit + ".service": service, maintainUnit + ".timer": timer} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			return err
		}
	}
	cleanupUnits := func() {
		for _, name := range []string{maintainUnit + ".timer", maintainUnit + ".service"} {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	if err := systemctlUser("daemon-reload"); err != nil {
		cleanupUnits()
		return err
	}
	if err := systemctlUser("enable", "--now", maintainUnit+".timer"); err != nil {
		cleanupUnits()
		return err
	}
	fmt.Fprintf(w, "installed %s.timer (every %dh) running %s env maintain\n", maintainUnit, limits.IntervalHours, exe)
	return nil
}

func removeMaintainTimer(w io.Writer) error {
	if runtime.GOOS == "darwin" {
		return removeMaintainAgent(w)
	}
	dir, err := systemdUserDir()
	if err != nil {
		return err
	}
	_ = systemctlUser("disable", "--now", maintainUnit+".timer")
	for _, name := range []string{maintainUnit + ".service", maintainUnit + ".timer"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := systemctlUser("daemon-reload"); err != nil {
		return err
	}
	fmt.Fprintf(w, "removed %s.timer\n", maintainUnit)
	return nil
}

func systemctlUser(args ...string) error {
	out, err := exec.Command("systemctl", append([]string{"--user"}, args...)...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl --user %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
