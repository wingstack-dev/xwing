# Environments

When isolation is useful, create an opaque environment from the current
repository. Ticket metadata is optional, and a mutable name may represent a
work group or a ticketless investigation without Xwing interpreting an external
tracker:

```
xwing env set --description "ticketless investigation"
xwing env set --ticket project-ref --description "Redis stability update"
xwing env set --profile acme
xwing env adopt --branch feature/existing-work
xwing env adopt --pr https://github.com/acme/service/pull/123
xwing env show
xwing env current --path
xwing env rename --session '#103' --name redis-stability
xwing config profile create --name acme-local --from-current
xwing env links
xwing env branch rename --name feature/redis-stability
xwing env activity --since 2h
xwing env health
xwing env doctor
xwing env context -o json
xwing switch
xwing switch 103
xwing switch -
```

New environments live at `~/.xwing/envs/<number>`. Their root contains a
human-editable YAML `.xwing` manifest and one directory per repository
worktree. Tickets, pull requests, and description notes are searchable
append-only metadata; notes retain their timestamps. Profiles in
`~/.xwing/config.yaml` provide reusable repository lists, freshness defaults,
copy include/exclude rules, and optional repository dependency setup:

```yaml
repositories:
  app:
    path: ~/code/app
    dependencies:
      - path: web
        manager: npm
```

Each dependency path is repository-relative. `manager` accepts `npm` or `pnpm`
and defaults to `npm`, `lockfile` defaults to that manager's own name
(`package-lock.json` or `pnpm-lock.yaml`), and `runtime` to `node`.

`xwing env add` and `xwing env doctor` look for a package root the config does
not declare, and name the manager its lockfile implies.

A refresh re-reads these declarations, so changing a root's `manager` in the
config and refreshing moves an existing environment onto the new manager: the
declaration is adopted, its install receipt is dropped, and the next install
uses the new manager's lockfile and shared store. Installing over a tree a
different manager created replaces it rather than layering on top, so the
previous manager's copy of every package leaves the disk. They scan a bounded depth below the repository root, skip
`node_modules` and dot directories, and stop at a declared root. `env add`
prints the stanza to paste on stderr; `doctor` reports it as a
`dependencies.unconfigured` finding. Neither writes the config, and neither
fails when the scan finds nothing to read.

A valid `commands.install` in `.xwing-env.yaml` owns setup below its command
working directory. Those roots do not need a second installer in `config.yaml`.
Doctor reports `dependencies.app-missing` when their `node_modules` is absent or
unreadable and directs you to `xwing app install`. When present, it reports
`dependencies.app-managed`; this checks presence, not lockfile freshness.
Explicit dependency entries retain their lockfile and tool-identity checks.

`adopt` requires an explicit ticket, branch, or pull request. Branch names and PR
numbers use `--repo <name|path>` or else the current repository; a full GitHub PR
URL matches a configured repository by its origin.

Inside an environment, `env set --ticket`, `--pr`, and `--description` add links
and notes to it; `--current` and `--offline` are accepted there. A bare pull-request
number becomes a URL for the current repository, or for the environment's only
GitHub repository. Existing checkouts
offer jump, safe takeover, `-cp` copy, and cancel actions. Takeover never moves
a dirty worktree; non-interactive callers choose with `--jump`, `--takeover`,
or `--copy`.

New worktrees fetch and fork `origin/<default-branch>` onto a shared
`xwing/<short-id>` branch name. `--current` starts the current repository from
its current HEAD. A failed fetch is fatal unless `--offline` explicitly permits
the cached remote ref. Multi-repository creation preserves successful members,
records failed members as pending, and `xwing env repair` retries them. Missing
repositories, Git/worktree failures, and copy failures exit nonzero and use the
machine-readable `warnings` field. A pending member keeps the absolute path it
resolved to when the environment was created, so retrying it from a different
directory can never adopt a same-named repository found there. `refresh` keeps
the usable worktrees and exits nonzero while any member is still pending.

`env create` captures global copy rules, and `env add` captures the repository's
rules when first adding it. `env create --repo` uses the same copy setup.
These commands copy the default local environment files, including `.envrc`,
and configured includes from the primary checkout, honoring exclusions and
preserving existing destination files. Repeating `env add` uses the captured
copy rules.

`xwing env copy --path .` copies the configured artifact set from the primary checkout.
Existing destinations are skipped unless `--force` is used; `--dry-run`
previews the operation. Explicit paths bypass configured exclusions, but `.git`
and `.xwing` are always protected.

`xwing env archive` dehydrates an inactive environment in place under
`~/.xwing/envs/<number>` (storing snapshottable worktrees as treeless snapshots
and keeping `.scratch`, `.exchange`, and `.evidence` intact). Use `xwing switch
--all` or `xwing env restore --session <id>` to rehydrate it in place; run
`xwing env migrate [--dry-run]` once to move older `~/.xwing/archives/<id>`
archives, flat `~/.xwing/evidence/<id>` directories, and `~/evidence` project
directories into the consolidated layout. Archiving drops ignored `node_modules`
at any depth and known ignored build caches. Restore prints each
missing rebuildable install on stderr with the command that rebuilds it.
`xwing env restore --session <id> --install` reinstalls them: declared
dependencies through their package manager and the rest through `xwing app
install`. Restore prints only the environment path on stdout either way, and
exits nonzero with the restored environment in place when an install fails.

`xwing switch` is the picker. With no argument it lists every environment,
most recently used first; `xwing switch 103`, `xwing switch redis-stability`,
or `xwing switch project-ref` jumps straight there; `xwing switch -` returns to
the environment you left; `--repo <name>` lands in that repository's worktree.
An argument that matches nothing exactly filters the picker instead. Rows lead
with `*` on the current environment, then the stable `#001`-style handle, last
use, health, ticket, name, and each repository with its branch. Relative time
(`7d ago`) is the default; `finder.time_format: absolute` in
`~/.xwing/config.yaml` switches to dates. The preview pane carries the opaque
ID, exact timestamps, full repository paths and branches, references, and note
history. Health reports dirty, behind, incomplete, missing, and refresh-failed
states. The picker binds `ctrl-e` to edit, `ctrl-r` to refresh, `ctrl-a` to
archive, and `ctrl-y` to copy the root path. The shell function from
`xwing config shell-init` performs the directory change and records the
environment you left in `XWING_PREVIOUS`. Switching records entry but does not
fetch or prepare dependencies. Run `xwing env refresh` to reconcile the
enclosing environment's repositories and declared dependencies.

Names are mutable aliases; stable numbers and opaque IDs never change.
`xwing env current` exposes the enclosing handle, ID, or root for scripts. Profiles
can be captured from a working environment with `profile create --from-current`
and may carry enter, refresh, and archive hooks. Hooks run only when the user
passes `--run-hooks`. `xwing env set --agent` records that the session is intended
for automation and retains deny-by-default published-branch rewriting.

`xwing env links [--session environment]` resolves attached work into navigable URLs. Full
HTTP(S) references pass through unchanged, ticket prefixes use templates under
`trackers.<PREFIX>.link` in the config, and `owner/repository#42` uses
`links.default_host`. Plain output emits one URL per line; JSON retains each
reference and its resolution state. `--copy` uses the clipboard, while
`--open` confirms before opening several tabs unless `--yes` is supplied.
Resolved links also appear in the finder preview.

Linking a ticket or pull request records its title, which search, the finder
preview, and link output show. Ticket titles come from the tracker's `show`
command, from Linear's API for a `kind: linear` tracker without `show` when
`LINEAR_API_KEY` is set, and otherwise from `bitwing ticket show`. Pull-request
titles come from `gh`. `xwing env refresh` and `env adopt` fill missing titles,
record pull requests opened from attached branches, and link a ticket key that
leads a branch name's last segment when its prefix is a configured tracker or a
lookup returns a title; `xwing env links --refresh [--all]`
refetches titles for one or every active environment. A failed lookup warns and
keeps the recorded title; `env set --offline` skips lookups.

`xwing env branch rename --name <new-name>` renames the current repository's checked-out
local branch and synchronizes the session manifest. Use `--repo <name>` from
the environment root or to target another member. Remote pushes and deletion
remain separate, explicit Git operations.

Generated state is stored under `.xwing-state/`, separate from the editable
manifest. Its append-only `events.jsonl` records lifecycle activity without
capturing environment values or command output; reserved operations,
snapshots, and logs directories establish the later runtime contract.
Events recorded under an AI agent carry its harness and session ID. An agent's
first command inside an environment, or that selects an active or archived
environment by reference such as `--session`, appends an `agent.session` event;
listing environments, `gc`, `health`, `doctor`, and `activity` attribute none.
A command an agent runs from inside an active environment also appends an
`agent.activity` event when nothing else was recorded there in the last hour.
`activity` reads the journal, `health` emits compact status, `doctor` explains
repository consistency problems, and `context` projects identity,
repositories, links, health, recent events, and `agent_sessions` for agents and
scripts.

The `xwing env` commands below are the active composable surface for creating,
populating, discovering, refreshing, and removing development sessions.

A development environment is a stable session containing zero or more
repository worktrees. It may be ticket-backed, group-backed through its name,
or ticketless. A unit of work can span several repositories without duplicating
environment identity, and investigation can begin in an empty named session.

New sessions use `~/.xwing/envs/<number>` as their canonical user-facing
path. Their immutable random IDs live in the manifest; names and optional
ticket associations are discovery metadata, not filesystem identity. Older
sessions under `~/.xwing/envs/<id>` and `~/.xwing/sessions/<id>` remain readable
in place.

## Create and populate a session

```
xwing env create --name <session-or-group> [--ticket <key>] [-o json]
xwing env create --repo <path-or-name> --branch <branch> [--base <ref>] [--install] [-o json]
xwing env add [--session <id|name|ticket>] --repo <path-or-name> [--branch <branch>] [--base <ref>] [--install]
xwing env find --repo <path-or-name> [-o json]
xwing env list [--sessions] [-o json]
xwing env status [--session <id|name|ticket>] [--refresh] [-o json]
xwing env refresh [--session <id|name|ticket>] [-o json]
xwing env enter [--session <id|name|ticket>] [--repo <path-or-name>] [--install] -o plain
xwing env exec [--session <id|name|ticket>] [--repo <path-or-name>] [--install] [--scratch] -- <command> [args...]
xwing env evidence path [--session <id|name|ticket>] [-o pretty|json|plain]
xwing env evidence path --project <name> [--work <subpath>] [-o pretty|json|plain]
xwing env scratch path [--session <id|name|ticket>] [-o pretty|json|plain]
```

Use `xwing env evidence path` for work evidence produced by an environment
(`~/.xwing/evidence/envs/<session-id>`, symlinked into the environment root as
`.evidence` and exposed as `evidence_path` on session JSON). Use
`xwing env evidence path --project <name> [--work <subpath>]` for
cross-environment, release, benchmark (`<project>/benchmarks/`, exempt from
pruning), and Sparkwing project evidence under
`~/.xwing/evidence/projects/<project>[/<work>]`. Archiving enforces a 250 MiB
cap per archived environment by pruning raw media and archive blobs oldest-first
while preserving summaries, screenshots, and the `.evidence` symlink; permanent
deletion unlinks `.evidence` and removes the environment root (including
`.scratch`) and its evidence directory. Treeless snapshots preserve uncommitted
diffs, untracked files, retained ignored data, and pinned detached HEAD refs.
Archive cleanup includes `.vite`, `.turbo`, `.expo`, `.astro`, and `.parcel-cache`.
Git must list a cache directory or one of its parents as ignored. Files that
Git lists individually do not inherit the cache classification from a directory name.
Outside ignored `node_modules`, archives preserve repositories inside build
caches and declared generated directories. Retained ignored data blocks
automatic deletion. `xwing env restore` recreates
the worktrees and reapplies the snapshots. If removing the worktree fails partway,
the archive keeps the snapshot and says so; remove what is left of the worktree
and run `git worktree prune` in the source checkout before restoring.

Use `xwing env scratch path` for per-environment scratch files (one-off scripts,
probes, and temporary files) stored directly inside the environment root at
`<env>/.scratch` (exposed as `scratch_path` on session JSON). Per-environment
scratch works across macOS and Linux, survives archive and restore, is never
touched by `env reclaim` or `env maintain`, and is removed only on permanent
environment deletion (`env delete` or `env remove`).

Use `env exec --scratch -- <command>` for disposable foreground-command files on
Linux/WSL. It sets the child's `TMPDIR` to a private directory under
`<Xwing home>/scratch/<environment-id>/<run>/tmp`, outside the environment root.
The local command and its descendants stop before scratch is removed, including
on failure or interruption. Maintenance reclaims acknowledged completed leftovers
even below its storage budget. Running and uncertain owners are preserved.
Missing or corrupt owner records require manual inspection. Keep source, secrets,
evidence, and files used by remote jobs, containers or daemons outside this scope.
Ordinary `env exec` keeps its existing environment and process behavior.

Inside an environment, `add`, `status`, `refresh`, `enter`, `exec`, and
`policy` use that environment when `--session` is absent. Outside one, they
require `--session`; pass it from anywhere to target another environment.

`create` is idempotent by name and may return an existing session. `add`
accepts a primary checkout, a linked worktree, or a bare repository name under
the code directory. `find` returns every session containing that repository.
`list --sessions` returns every active and archived environment, including
empty ones, as `kind: "environment"` records with `id`, `number`, `name`,
`ticket`, `tickets`, `pull_requests`, `pinned`, `holds`, `status` (`active` or
`archived`), `path`, timestamps and `repositories` (`name`, `source`, `path`,
`branch`). It never migrates, runs Git, records activity or writes state, and
an unreadable manifest or hold file fails the command instead of shortening the
list. `info` reports `capability_epoch` 17 or later when it is available.
It uses a validated session index when possible and remains read-only in a
restricted agent sandbox by falling back to a bounded scan of session
manifests. Unreadable or malformed manifests fail explicitly rather than
looking like an empty result.

Adding a new branch fetches `origin` and forks the branch from `--base`,
defaulting to the fetched remote default tip. A local default branch that holds
unpushed commits wins instead, and the result reports how many the new branch
carries. If the local and remote default branches have diverged, the add stops
until you reconcile them or pass `--base origin/<branch>` or
`--base refs/heads/<branch>`. A base may be a local branch, a
remote branch, or a commit, and the session manifest records it. `--branch`
names the new branch and defaults to the session name. If the remote is
unavailable, the checkout remains usable from the last known base and reports
`stale: true` with a reason.

The older `xwing env create --repo <path-or-name> --branch <branch>` form
remains supported. It joins or creates the session named by the branch.

## Freshness policy

```
xwing env policy [--session <id|name|ticket>] --freshness off|fetch|rebase|stash-rebase
xwing env policy [--session <id|name|ticket>] --published deny|allow
xwing env refresh [--session <id|name|ticket>]
```

- `off` only inspects local state.
- `fetch` updates remote refs without rewriting the branch. This is the default.
- `rebase` rebases a clean, unpublished branch onto its remote base.
- `stash-rebase` makes an explicit temporary checkpoint, rebases, then restores
  dirty work.

A dirty worktree is skipped under `rebase`. A published branch is skipped
unless the session explicitly allows rewriting it. `enter`, `open`, and `exec`
refresh Git state without installing dependencies unless `--install` is passed;
explicit `refresh` and `repair` reconcile both Git state and declared dependencies.
`XWING_FRESHNESS` and `XWING_PUBLISHED` seed the defaults for new sessions.

## Reclaiming disk without deleting environments

```
xwing env reclaim [--idle <duration>] [--older-than <duration>] [--dependencies] [--apply] [-o json]
```

Active and archived environments hold build output their own tooling recreates.
`reclaim` reports that storage and removes it with `--apply`, leaving the
environment, its worktrees, branches, and authored files intact. Direct children
of `.exchange` outside the handoff-owned `envelopes`, `receipts`, and `artifacts`
directories are reported as `scratch` across active and archived environments.
`--apply` removes them. Handoff data stays intact. Completed owned command scopes
are reported as `command-scratch` regardless of age or environment activity;
ownership is checked again before removal.

A directory is build output when its name is one Xwing recognizes as generated
and the repository also ignores it, so a tracked directory sharing that name is
never a candidate. One holding a tracked file under any letter case or a
repository (a `.git` directory or file, a bare Git repository, or Mercurial,
Jujutsu, Subversion, Bazaar, Darcs, Pijul or Fossil metadata) is kept, as is
one inside another repository nested in the worktree, whose files are that
repository's work even where the outer repository ignores them. Removal checks
all of that again. `--dependencies` additionally reports each `node_modules` tree
that a `config.yaml` dependency or the repository's `.xwing-env.yaml` `install`
command rebuilds from a lockfile that remains; `xwing env repair` or `xwing app
install` reinstalls it. An install command owns the trees under its working
directory whose lockfile is tracked. Every other `node_modules` tree it finds is
listed as skipped with the reason: nothing rebuilds it, its lockfile is missing
or untracked, the repository cannot be read, Git does not ignore the whole
directory or tracks a file in it under any letter case, or a symlink or another
repository lies between it and its worktree. Removal repeats every check
against the worktree as it is then, so a lockfile or install command removed
since the report keeps the install, and it also keeps an install holding a
repository of any kind named above. A candidate
tool tree whose environment no longer exists is always reported, because no
command resolves a launcher from it.

Two windows bound a pass, and storage is reported only when both hold.
`--idle` asks how long the environment has been untouched, measured the same way
automatic archiving measures activity, and defaults to 7d. `--older-than` asks
how long the storage itself has been untouched, measured from the newest file in
it, so an artifact a build has just produced survives even inside an idle
environment; it defaults to 0, which accepts any age. An orphaned candidate tree
answers to `--older-than` alone, because no environment resolves it.

Durations accept `w` and `d` alongside Go's own units, and combine where it
helps: `7d`, `4h`, `1w`, `90m`, `1w2d`, `3h30m`.

Sizes estimate what deletion frees. A file counts the blocks it occupies rather
than its length, a file with further hard links counts only once every link is
reclaimed, and a pnpm virtual store (`node_modules/.pnpm`) on the same device as
the store its `.modules.yaml` names counts as shared, because pnpm clones,
reflinks or hard-links those files from the store. On APFS such an install frees
only a fraction of its apparent size until pnpm prunes the store.

`reclaim`, `gc` and `maintain` keep going past an entry they cannot read and
list it once as `unreadable` with its path and reason: a
directory they cannot list, such as one owned by another user like a container's
data directory, and an archive directory whose `.xwing` manifest is missing,
unreadable or malformed, or names a different environment. An unreadable entry
is never removed and never counted as empty, `gc` blocks deleting an archive
with any part it cannot read, and while an active environment's manifest cannot
be read no candidate tree is reported as orphaned, since it may own one; a size that skipped one is a lower bound, printed as `at least`. When
you own the entry, the report gives the `chmod -R u+rwX` command that makes it
readable; Xwing never changes permissions to measure. An entry that disappears
during a scan is skipped silently. JSON adds an `unreadable` count to the
summary and one `"kind":"unreadable"` record per entry with `path`, `reason` and,
when you own it, `fix`. Passes that only report (`reclaim` and `gc` without
`--apply`, `maintain --dry-run`) succeed; `reclaim --apply`, `gc --apply` and
`maintain` finish the rest of the pass and then exit 1, so a scheduled run that
had to leave entries is recorded as failed.

## Disk maintenance

```
xwing env maintain [--dry-run] [--prune-containers] [-o json]
xwing env maintain --install-timer | --remove-timer
```

Parallel environments share one Go build cache, and Go only trims entries
unused for five days, so the cache can outgrow the disk. `maintain` keeps it
bounded without emptying it: once the cache exceeds `go_cache_max_gb` it removes
the least recently used entries until the cache holds 80% of that limit. Go
refreshes an entry's modification time when a build uses it, at most hourly, so
entries modified in the last two hours are kept because a running build may
hold them.

`maintain` also measures `envs`, `candidates`, and `scratch` under the Xwing
home, counting blocks the way reclaim does and each inode once. When storage exceeds `maintenance.storage_max_gb`
(default 100), it runs reclaim. Active and archived environments qualify, however
recently used; only storage modified within `maintenance.storage_protect_hours` (default
24) is kept. It removes build output, exchange scratch, and
orphaned candidates largest first until storage
holds 80% of the limit or no eligible items remain; if storage is still above
80%, it archives the oldest idle, unheld, untouched environments in place
(dehydrating snapshottable worktrees) until below target or none remain.
Dependency installs require
`xwing env reclaim --dependencies`. When part of the storage cannot be read, the
total counts what was read: a total already over the limit still runs reclaim,
and one below it is reported as `limit state unknown` and reclaims only
completed command scratch. `--dry-run` reports planned sizes and counts
without removing storage. JSON includes `storage` and `storage_max_bytes`
alongside `go_cache` and `go_cache_max_bytes`; `storage.measured` is false when
the total is a lower bound.

It also removes `.lintcache`, `.lint-cache`, `.golangci-cache`, `.tmp` and
`.claude-scratch` from environment worktrees when Git ignores them, they hold no
tracked file or repository, and nothing in them changed for an hour. Environments idle for
`idle_days` are listed with their size and the `xwing env delete` preview that
reclaims each. Docker containers whose names start with a configured prefix are
listed once they were created, and if stopped have been stopped, more than a
day ago; `--prune-containers` removes the stopped ones with their anonymous
volumes.

Commands that add disk (`env set`, `create`, `add`, `attach`, `adopt`, `exec`,
`refresh`, `repair`, `tool install`, and `app install`, `build`, `test`, `run`)
start a detached pass once `interval_hours` have passed since the last one, or
when disk growth since then could have pushed the cache past its limit. The
check reads one small stamp file and the filesystem's usage, so it adds nothing
noticeable to the command, and a lock keeps one pass at a time; a pass that finds
another one running says so on stderr and exits 0. A home without a
stamp records a baseline first. The latest background report is in
`~/.xwing/maintain.log`. `--install-timer` also schedules `xwing env gc --apply`
followed by the pass every `interval_hours`: on Linux as a systemd user timer
whose first run is 15 minutes after it starts, and on macOS as the launchd agent
`~/Library/LaunchAgents/xwing-maintain.plist`, whose first run is one interval
after it loads and whose last run's output is in
`~/.xwing/maintain-scheduled.log`. Both run at low CPU priority with idle
(Linux) or background (macOS) I/O priority and never defer, so a machine that is
always busy still gets its pass; `--defer-when-busy` remains for manual runs. The
detached pass that commands start still defers while the host is busy. gc keeps
every held, running, dirty or
unpushed environment and every archive whose repository is gone.
`--remove-timer` removes either.

`free_space_warn_gb` and an absolute `free_space_path` make the same commands
print a warning to stderr before they run when that filesystem has fewer GiB
free than the threshold, such as a Windows drive under WSL. The command still
runs, and its output and exit status are unchanged. A missing or unreadable path
also produces a warning rather than an error. The warning is off by default.

```yaml
maintenance:
  go_cache_max_gb: 15
  storage_max_gb: 100
  idle_days: 7
  archive_after_days: 14
  delete_archive_after_days: 30
  interval_hours: 6
  container_prefixes: [pg-, sw-pg-]
  free_space_warn_gb: 20   # off unless set
  free_space_path: /mnt/c
```

## Automatic archiving and deletion

```
xwing env gc [--apply] [-o json]
```

An active environment with no activity for `maintenance.archive_after_days`
(default 14) is archived in place. Activity is the latest of its creation, update and
entry times, its newest activity-log event other than `agent.session` presence
(registering or releasing a hold or pin records one, so archiving waits a full window
after the work that held an environment lets it go), and the newest commit on each attached
repository's HEAD. Commands that change an environment, commits, and an agent
running xwing from inside it keep it active; an agent that only inspects it from
elsewhere does not. Archiving stops and removes owned candidate tools. Snapshots
keep modified and untracked files and retained ignored data. Archiving drops
ignored `node_modules` and known ignored build caches. Full-tree archives clean
up caches after the archive is saved, including install markers when an install
directory is removed. `.scratch`, `.exchange`, `.evidence`, extra root entries,
and undeclared `.state/` children stay in place. Restore rehydrates worktrees. Active
commands, running managed apps, external holds (`xwing env hold`), user pins
(`xwing env pin`), and undeclared `worktrees/`
children keep the environment active.

An archive is permanently deleted after `maintenance.delete_archive_after_days`
(default 30) since it was archived, whether it was
archived automatically, under disk pressure, or with `env close` or `env archive`, when deletion loses
no work. Every worktree must be clean with no untracked files or unrecognized
ignored data, every attached branch's commits must be on a remote-tracking
branch, no external hold may remain, and the `xwing env delete` guards must pass. Deletion keeps Git
branches, source repositories, app logs, and candidate runtime data.

The archive must also have been quiet for the whole window: an activity-log
event other than `agent.session` presence, or a file deletion would remove
(in `.scratch`, `.exchange`, a worktree, `.state` or the environment's evidence)
whose modification time falls inside the last
`delete_archive_after_days`, restarts the wait, and gc names it. Archiving's
own writes count as well, so an archive can outlast its due time by as long as
archiving took. A file copied in with its old modification time preserved, as
`cp -p` or `rsync -a` do, is not seen as recent. An
activity log
or file Xwing cannot read in full keeps the archive, as does any Git check that
fails rather than answering. gc repeats every check under the environment's lock
immediately before deleting.

A worktree whose repository is gone, because its `.git` file names a gitdir that
no longer exists, blocks deletion as `orphaned`. A gitdir that still exists,
however damaged, keeps the other deletion guards. Its commits cannot be recovered,
so the blocker reports how many files deletion would lose and where. `xwing env
gc --apply --discard-orphaned` deletes the due ones whose other deletion guards
pass. It rechecks each archive under its lock, prints each loss to stderr
before removal, and keeps an archive whose orphaned worktrees changed since the
scan, and `xwing env delete --discard-work` deletes
one. Nothing deletes them automatically. A detached HEAD in a repository that
still exists keeps blocking deletion.

An active environment whose creation was interrupted is reclaimed when every
worktree it holds is an unrecorded `git worktree add` that never finished:
git's own `initializing` lock still stands 10 minutes after git wrote it.
Checkout never completed, so the environment holds no work; reclaiming
unregisters those worktrees and removes it as `env remove --force` would. Holds
and running commands still block it. `env remove --force` and
`env delete --discard-work` also unregister an interrupted add. `env show`,
`env context`, `env doctor` and the dashboard report the reclaim date in place
of the archive date. A worktree
locked with any other reason (`git worktree lock --reason`) stays protected.
git translates the `initializing` reason, so under a non-English locale an
interrupted add reads as a person's lock; unlock it with `git worktree unlock`.

`gc` lists due environments and why any are blocked, and changes nothing until
`--apply`. Successful environment creation applies the same pass, skipping
blocked environments without output and assessing at most four due archives.
`xwing switch` previews, `env show`, `env context`, and `env doctor` report each
environment's automatic archive or deletion date and its blockers. The switch
`HEALTH` column shows `held`, `dirty`, `unpushed`, `orphaned`, `running`, or
`blocked` for an archive whose deletion is blocked.

### External holds

```
xwing env hold register [--session <environment>] --owner <owner> --key <key> --label <text> [--detail <text>]
xwing env hold release [--session <environment>] --owner <owner> --key <key>
xwing env hold list [--session <environment>] [--owner <owner>]
```

An application that keeps work in an environment, such as an agent thread or a
schedule that may sit idle for days, registers a hold for each piece of work and
releases it when the work ends. The owner names the application instance and the
key names the work, so each owner and key is held and released independently.
Registering and releasing are idempotent. Holds live in `~/.xwing/holds/<id>.json`
on the owning machine and never expire.

While a hold remains, automatic archiving and deletion skip the environment, and
`env archive`, `env close`, `env delete` and `env remove` refuse it before
changing anything, even with `--force` or `--discard-work`. Removal applies to
any worktree inside the environment, recorded or not. Retirement holds the
environment's lock from the hold check until it finishes, so a registration
that arrives while apps stop, hooks run or candidate tools retire waits, then
holds the archive or fails because the environment is gone. `gc`, `env delete
--dry-run`, `env show` and `env doctor` name each hold with the command that
releases it. Release a hold whose application is gone with `xwing env hold
release`; `--session id:<immutable-id>` also releases a hold left on an
environment that no longer exists. `env reclaim` and `env maintain` still recover
build output and rebuildable installs from held environments.

### Integration bundles

```
xwing env bundle create --name <batch> --repo <repo> --from <env1,env2,...> [--base <ref>] [--branch <branch>] [--install] [-o pretty|json|plain]
xwing env bundle add [--session <bundle>] --from <env1[,env2,...]> [-o pretty|json|plain]
xwing env bundle drop [--session <bundle>] --member <env-ref> [-o pretty|json|plain]
xwing env bundle status [--session <bundle>] [-o pretty|json|plain]
```

Use `xwing env bundle` to stack commits from independent member environments
onto one deterministic integration branch for shared benchmarking, review,
testing, and landing.

`create` starts from `origin/<default>` (or `--base`), validates every member
environment is active, Git-clean, on a checked-out branch, free of merge
commits, and ahead of the base on `--repo`, then cherry-picks each member's
commits in order. On any cherry-pick conflict, `create` aborts the cherry-pick,
removes the new worktree, branch, and environment completely, and names the
conflicting member and commit.

`add` appends additional member environments onto an existing bundle and rolls
the bundle branch back to its previous HEAD on conflict. `drop` rebuilds the
bundle branch from its recorded base revision without the dropped member,
refusing to discard unrecorded manual commits and rolling back to the previous
HEAD if replaying the remaining members conflicts. `status` reports the bundle
base, members, commit counts, current HEAD, and warns when any member
environment has advanced or diverged since bundling.

Structured member provenance (`session_id`, `number`, `branch`, `base_revision`,
`head_revision`, `commits`, `cherry_pick_commits`) is recorded in the bundle
environment's `.xwing` manifest. `bundle.created`, `bundle.updated`, and
`bundle.member_dropped` events are appended to `.xwing-state/events.jsonl` on
both the bundle and member environments. When `xwing env land` succeeds on a
bundle environment, Xwing records a `bundle.landed` event on the bundle and a
`land` event with bundle provenance on each bundled member environment.

### Deletion rules

Inside a worktree, deletion accepts these paths only when Git ignores them:

- Scratch and cache directories named `.claude-scratch`, `.golangci-cache`,
  `.lintcache`, `.tmp` or `.lint-cache`.
- Build-output directories named `.build-state`, `.next`, `.terraform`, `build`,
  `coverage`, `dist`, `next-out`, `out` or `target`.
- Next.js TypeScript shim files named `next-env.d.ts`.
- TypeScript incremental build files ending in `.tsbuildinfo`.
- Sparkwing resolved module pins named `.resolved.mod`.
- Exact worktree-root paths `.sparkwing/.resolved.sum`, `.sparkwing/.tools/`,
  `.sparkwing/cache/` and `.sparkwing/jobs/.sparkwing/cache/`. The pin must be a
  regular untracked file. The other three must be directories with no tracked
  contents. All must be ignored, contained and free of symlinks, including inside
  directories. Other `.sparkwing/` data stays protected.
- Any ignored file inside a directory with one of the output names above, for a
  repository that ignores the directory's contents rather than the directory.
- Terraform provider pin files named `.terraform.lock.hcl`.
- Managed `node_modules` directories for declared dependencies.
- App-owned `node_modules` directories beside a tracked `package.json`, under
  a tracked npm or pnpm lockfile root covered by a valid `commands.install`.
  Nested packages must match a tracked `pnpm-workspace.yaml` package pattern
  under a tracked `pnpm-lock.yaml`; an npm lockfile root covers only its own
  `node_modules`.
  Exclusions apply. Only literal paths and single-level `*` patterns qualify.
  Unsupported patterns, invalid workspace declarations,
  hidden fixtures, symlinks and directories containing tracked paths stay guarded.
- Exact files declared in `commands.install.outputs` in a tracked application
  manifest. Paths are relative to the manifest directory, regardless of the
  command's `dir`. Each output must be an untracked regular empty file contained
  in the repository without symlink traversal. Directories, absolute paths,
  `..` segments and glob patterns do not qualify. Every other entry below an
  output's ignored parent stays guarded, including named build output. Blockers
  identify the path to move or remove.
- Exact directories declared in the tracked manifest's top-level `generated`
  list. Each must be ignored, contain no tracked paths, and remain inside the
  worktree without symlinks in its path or contents. Paths use `/` separators
  without globs, `..`, absolute paths or backslashes. The declaration covers the
  directory's contents, while siblings under an ignored parent stay protected.
  No install command is required. See [project configuration](project-config.md).

None of these paths may hold a repository (a `.git` directory or file, a bare
Git repository, or Mercurial, Jujutsu, Subversion, Bazaar, Darcs, Pijul or
Fossil metadata): one that does blocks deletion as unrecognized data, whichever
rule would otherwise discard it.

For example, an installer that creates an empty completion marker can declare:

```yaml
commands:
  install:
    argv: [sh, setup.sh]
    outputs: [.setup/ready]
```

The declaration permits `.setup/ready` only. Other files and directories under
`.setup` remain protected. Xwing reads the declaration and file state during
cleanup; it does not infer installer output from command names or arguments.

Directory names apply only to directories. Other ignored data, such as `.env`,
blocks automatic deletion and manual deletion without `--discard-work`.
References use the same ignored-data rule for refresh and cleanup, even with
`--discard-work`.

At the environment root, deletion accepts only the five scratch and cache
directory names above and empty extra directories. Other root entries stay
guarded even with `--discard-work`. Undeclared `.state/` directories follow the
same rule. Regular files directly under `.state/`, such as completion markers,
are disposable on deletion. Symlinks stay guarded. Undeclared `worktrees/`
children block archival, restoration and deletion before any files move.
An undeclared `.state/` entry that shares a declared repository state's name
blocks archiving before any files move.
Restore refuses an occupied destination for any extra entry, including a
`.state/` child, before moving files.

## Worktrees and state

Each new repository membership gets a worktree and isolated state directory
inside its session. `.env`, `.env.local`, `.env.development`,
`.env.development.local`, and `.env.test` are copied when present.

Xwing never symlinks `node_modules` from the primary checkout because tools
such as Turbopack require the dependency tree to stay inside the project root.
Environments stay lightweight by default: `env create`, `env add`, `env set`,
`env attach`, `env adopt`, `env open`, `env enter`, and `env exec` record
configured dependency declarations without installing them unless `--install` is
passed. When `--install` is passed or when you run `xwing env refresh` or
`xwing env repair`, Xwing creates a real worktree-local
install with the declared manager: `npm ci` for npm, `pnpm install
--frozen-lockfile` for pnpm. Each manager reports the location it shares between
projects -- npm's content cache, or pnpm's content-addressable store -- resolved
from the dependency directory, honoring `.npmrc` and `npm_config_cache` as an
ordinary invocation would. pnpm hard-links packages out of that store, so
worktrees that share a lockfile stop each holding their own copy of the
dependency tree. Status reports the resolved path; changing it does not
reinstall an otherwise healthy dependency tree. Existing
`~/.xwing/dependency-cache` data is left untouched. Readiness is keyed by the
lockfile digest plus the Node and manager versions. `status` and `doctor` diagnose missing or stale installs without invoking Node or the package manager when `node_modules` is absent;
`--install` on create, add, set, attach, adopt, open, enter, and `env exec` attempts to install or repair them. A failed setup under `--install`
does not invalidate the Git environment: these commands print a dependency
warning, exit zero, and use the distinct `dependency_warnings` JSON field where
they have JSON output. Consumers must inspect that field or repository
dependency status when readiness matters. `env exec --install` still runs the requested
command, which keeps Git and other dependency-free work available. Explicit
`refresh` and `repair` persist the same state and exit nonzero so automation can require
dependency readiness. Repositories without a dependency declaration keep
Xwing's low-ceremony Git-only behavior.

State remains outside the checkout, so caches and databases cannot dirty it.
Removing a worktree leaves state in place rather than silently destroying data.

`xwing info` reads existing worktrees under
`~/.xwing/worktrees/<repo>/<branch>` without changing them. Management commands
retain compatible in-place migration, and `xwing env migrate` requests it
explicitly. Migration preserves state directories, warm caches, and tool pins;
matching legacy branch names are grouped into one session so coordinated
cross-repository work becomes visible.

## Machine-readable status

Session status includes immutable identity, name, ticket metadata, policy, and
repository membership. Each repository reports its worktree and state paths,
branch, base, remote base, last successful fetch, base and head revisions,
ahead/behind counts, dirty and published state, staleness, dependency install
identity and status, and the last refresh result and reason.

`xwing env add --session <id|name|ticket> -o json` keeps the established `path`, `repo`, `branch`,
`created`, `state`, and optional `wired` fields and adds `session_id`,
`session_name`, `ticket`, `freshness`, `stale`, `base_revision`,
`refresh_result`, `refresh_reason`, optional `dependencies`, and optional
`dependency_warnings`. The ordinary `warnings` field is reserved for incomplete
session membership or copy failures that make creation exit nonzero.

This surface is pull-based: consumers ask Xwing for session state and Xwing
does not name or depend on them.

Every session also has a private exchange directory advertised as
`exchange_path` in JSON. Run `xwing docs handoffs` for its immutable envelopes,
attachments, and disposition receipts. Entries outside `envelopes`, `receipts`,
and `artifacts` are scratch that reclaim and maintain may remove.

## Tracker and owner rules

Configure `trackers.<PREFIX>` with `kind`, `link`, and optional `show` argv.
The argv substitutes `{key}`, `{prefix}`, and `{number}` without a shell and
returns a JSON object containing `title` and `status`. Links substitute `{key}`
and `{prefix}`. `links.default_host` supplies the pull-request host.

`owners.<origin-owner>` declares `branch`, `delivery`, and expected `tracker`.
Owner matching ignores case. Patterns accept `{ticket}`, `{prefix}`, `{number}`,
and `{slug}`. Patterns require `{ticket}` or `{number}` and accept at most one
`{slug}`. `env add` and `env attach` name ticket branches from the pattern,
using the tracker title or `--slug`. Ticket values become lowercase and slug
punctuation becomes hyphens. Without a title, the default is the ticket key.

An explicit `--branch` wins over committed `landing.branch_pattern`, owner
`branch`, and the default `{ticket}-{slug}`, in that order. `landing.branch`
remains the landing destination. `env land --delivery` wins over committed
`landing.delivery`, owner `delivery`, and `fast-forward`. A `pull-request` rule
refuses fast-forward delivery unless explicitly overridden. Committed
`landing.tracker` overrides owner `tracker`; a mismatch warns and proceeds.

`env adopt --ticket <key>` queries configured repositories' origin branches and
attaches one pattern match per repository. It reuses the unique ticket environment
or accepts `--join`. Ambiguous branches and occupied checkouts require explicit
branch adoption. A remote query failure is an error. No matches create an empty
environment with the ticket attached.

An unknown prefix prompts once for a JSON tracker stanza on a terminal and saves
it after validation. Noninteractive calls report the missing configuration.
The removed `links.tickets` mapping must be replaced by `trackers.<PREFIX>` with
`kind` and `link`; existing files remain unchanged when validation fails.

## Reference repositories

New environments created by `env set` include detached reference worktrees for
all configured repositories outside the attached member list. Use
`--references none` to omit them or `--references repo-a,repo-b` to select aliases.
Reference creation failures appear as warnings and leave attached work usable.
References use the default branch tip, with a cached tip when fetching fails.
They have no dependency installs or copied local files.

References are for reading and searching. This is an advisory role, not a
filesystem permission boundary. `env attach --repo <alias>` promotes a reference
at its existing path and HEAD, creates the task branch, and applies copy rules
and dependency declarations (pass `--install` to install dependencies immediately).
Existing files and uncommitted edits are preserved.

`env refresh` advances clean references only when the default branch is a
fast-forward. Freshness `off` leaves them at their recorded revisions. Local
edits, detached commits, ignored files, or hidden index entries stop refresh and
appear in `env doctor`. `env context` lists references separately from members.

References do not determine landing or archive readiness. Archiving and restoring
move them with the environment. Garbage collection and removal delete clean
references with their environment, but preserve local reference work even with
`--force`. A clean reference switched to a branch outside Xwing can be removed
when its HEAD is fully merged into the cached upstream default branch; the branch
is retained. Attach a reference before continuing work on it.

Restore an archived environment before removing one of its worktree paths directly.

## Selecting an environment

Commands that target an existing environment accept `--session <id|name|ticket>`.
The explicit selection wins over the working directory. Without it, commands use
the enclosing environment and ask for `--session` when run elsewhere. This also
applies to `attach`, `branch rename`, `copy`, `current` and metadata updates with
`set`. Creation flags cannot be combined with `set --session`.

`--repo` selects a repository for `exec`, `enter`, `open`, `branch rename`,
`copy`, `land`, `prune` and `remove`. `attach` and `add` use it for the repository
to attach. `remove --session <environment>` removes the whole environment.
Adding `--repo <name>` removes only that attached worktree. `prune` accepts the
same selectors for a missing worktree. Collection commands such as `list`, `gc`,
`maintain` and `reclaim` operate across environments.
