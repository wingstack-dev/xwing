# Xwing

Xwing creates local development sessions with one or more Git worktrees. Keep
related branches together, run project commands, and return to the same
workspace later. Sessions can carry a ticket or a name.

## Prerequisites

- Go 1.25 or newer and Git.
- Optional: `fzf` for the interactive session picker, `gh` for GitHub pull
  requests, and zsh or Bash for shell navigation.

## Install

From the Xwing source checkout, run:

```sh
go run ./cmd/build --install
```

Add `GOBIN` to your PATH, or add `$(go env GOPATH)/bin` if `GOBIN` is unset.

## First session

Use a local Git repository with at least one commit. This example uses
`"$HOME/code/demo"`. Substitute your checkout's path.

```sh
xwing init
xwing env create --name first
xwing env add --session first --repo "$HOME/code/demo" --branch feature/try
xwing env list --sessions
xwing env remove --session first
```

`xwing init` reports the startup file it configures. Open a new shell to use
shell navigation. The last command removes the worktree and its merged example
branch. Pass `--keep-branch` to retain the branch.

## Tests

From the Xwing source checkout, run:

```sh
go test ./...
```

See [contributor guidance](DELIVERY.md) for the full gate.

## Reference

Use `xwing --help` for the command list and `xwing docs` for the guides embedded
in your build. `xwing docs <slug>` prints a guide.

## Browser dashboard

Run `xwing serve start`, then open the reported loopback URL. The dashboard uses
lime accents with dark and light themes. Search environments by the fields
`xwing switch` matches, including agent session IDs and commit subjects. Inspect
recorded agent sessions with their resume commands, branch commits, repository
branches and health, open app URLs, read logs, and inspect candidate provenance.
See when each environment archives automatically and when each archive is
deleted automatically, filter for archives whose deletion is blocked, keep an
environment active, and preview and apply `xwing env gc` from the catalog.
Create, rename, refresh, repair, archive, restore, or remove environments. Add
repositories, tickets, pull requests, and notes, refresh link titles, start and
stop declared commands, and install, rebuild, or remove candidate tools from the
same view.

`xwing serve status` reports the listener and running build. Use
`xwing serve restart` after rebuilding and `xwing serve stop` to stop the managed
server. Managed lifecycle requires Linux. `xwing serve run` serves in the foreground.
Read [Dashboard](internal/docs/pages/dashboard.md) for behavior and limits.

Close controls offer stopping apps, archiving for reopening, or permanent
workspace deletion. Archived workspaces can also be deleted. Deletion previews
local work and requires confirmation, while preserving source repositories, Git
branches, app logs, and candidate runtime data.
The catalog combines repository, state, branch, ticket, and age filters with
newest, oldest, updated, last-used, and name ordering. Filters stay in the URL.

## Repository commands

Declare project commands in `.xwing-env.yaml`:

```yaml
project: example-app
profiles: [local]
commands:
  install: {argv: [npm, ci]}
  build: {argv: [npm, run, build]}
  test: {argv: [npm, test, --]}
  run: {argv: [npm, run, dev, --]}
  check-types:
    argv: [npm, run, typecheck]
    dir: web
    description: Check frontend types
```

```sh
xwing app commands --path /absolute/checkout
xwing app install --path /absolute/checkout
xwing app test --session 3 --repo app -- --watch
xwing app run --command check-types --path /absolute/checkout --dry-run
```

The common verbs require matching declarations. Custom commands use
`xwing app run --command NAME`. Each declaration has required `argv`, optional
project-relative `dir`, and optional `description`. Arguments after `--` stay
literal. Commands inherit the selected project profile and its required-value
checks. Discovery finds the nearest manifest without crossing the Git root.

Commands run in the foreground unless the project declares an `app` or you
request `--detach`.
`xwing app install` performs declared application setup.
`xwing tool install --session ... --repo ...` publishes an isolated tool
candidate through its separate installer contract.
Read [Project application configuration](internal/docs/pages/project-config.md)
for selection flags, bounded command discovery, output, and language examples.

## Local applications

Projects can declare `app` ports and environment bindings in `.xwing-env.yaml`.
Inside an environment, `xwing app run` starts the current repository's declared
application. From the environment root, or with `--session` and no `--repo`, it
starts all declared applications; `--all` does the same from a repository.
Matching active runs are reused. `xwing app list` shows their URLs;
`xwing app logs --run NAME --follow` reads output and `xwing app stop --all`
stops them. Application networking is enabled for the `local` profile by default.

Ports stay stable within each environment. A web application's backend URL can
refer to another repository's declared port, including during `xwing app build`.
No port edits are needed when two environments run together. Xwing refuses an
occupied existing assignment instead of changing URLs underneath running apps.
See [application configuration](internal/docs/pages/project-config.md#local-applications)
for the schema and limits, and the [CLI migration](docs/migrations/grouped-cli.md)
for the removed command spellings.

## Detached application runs

`xwing app run --detach --name api` starts the declared command in the current
environment and retains its logs. Use `xwing app list` to list runs, then
`xwing app logs --run api --search request --follow` to inspect output or
`xwing app stop --run api` to stop it. Runs own their process groups and hold
the environment open until stopped. Declared applications receive stable local ports and cross-repository URLs.
Applications keep control of readiness. Read [the run contract](internal/docs/pages/project-config.md#detached-application-runs)
for profile selection, log retention and filtering.

## Landing and retirement

`xwing env land --session 3 --repo app` runs the source branch's committed
`landing.verify` command in the candidate checkout, then fast-forwards the
declared target branch. Both checkouts must be clean. Candidate edits cannot
replace their own verification policy, and Git hooks remain active.
`landing.push: true` also pushes to origin; a failed push preserves the local
merge for retry. Use `--dry-run` to preview. Landing leaves the environment
active.

`xwing env publish --session 3` pushes attached branches, then delivers each
by its committed `landing.delivery` or owner default. Fast-forward uses `env land`.
Pull-request delivery creates or updates a PR through `gh`, checking headings in
`landing.required_sections`. Use `--repo app --body-file /absolute/pr-body.md`
for a filled PR body and `--dry-run` to preflight. See
[publishing configuration](internal/docs/pages/project-config.md#publishing-repository-branches).

Xwing retires environments lazily by age and disk pressure, not by landing. An
active environment with no activity for `maintenance.archive_after_days`
(default 14) is archived in place: activity is the latest of its creation,
update and entry times, its newest activity-log event other than `agent.session`
presence (a hold or pin being registered or released counts), and the newest
commit on each attached repository's HEAD. An agent running xwing inside the
environment counts as activity; one that only inspects it from elsewhere does
not. Archiving stops and removes owned candidate tools, dehydrates snapshottable
worktrees in place under `~/.xwing/envs/<number>`, drops rebuildable
`node_modules` installs, and keeps modified and untracked files, `.scratch`,
`.exchange`, `.evidence`, extra root entries, and undeclared `.state/` children.
Restore rehydrates those worktrees in place. Active commands, running managed apps, external holds
(`xwing env hold`), user pins (`xwing env pin`), and undeclared `worktrees/`
children keep the environment active.

An archive is permanently deleted after `maintenance.delete_archive_after_days`
(default 30) when deletion
loses no work: every worktree is clean with no untracked files or unrecognized
ignored data, every attached branch's commits are on a remote-tracking branch,
and the `xwing env delete` guards pass. Git branches, source repositories, app
logs, and candidate runtime data remain. Deletion accepts recognized ignored
worktree paths and managed dependencies, plus regular files directly under
`.state/`. Extra directories at the root or under `.state/` must be empty or
named `.claude-scratch`, `.golangci-cache`, `.lintcache`, `.tmp` or `.lint-cache`.
See the [deletion rules](internal/docs/pages/environments.md#deletion-rules)
for the worktree names, file patterns and root entries that stay guarded even
with `--discard-work`. An archive whose repository is gone is never deleted
automatically; gc reports what deletion would lose, `xwing env gc --apply
--discard-orphaned` removes the due ones whose other guards pass, and `xwing env
delete --discard-work` removes one.

Successful environment creation applies both rules, silently skipping blocked
environments and assessing at most four due archives per pass. `xwing env gc`
lists what is due and why anything is blocked; `--apply` performs it. `xwing
switch` previews, `xwing env show`, `env context`, and `env doctor` report when
an environment archives or deletes automatically, and the switch `HEALTH` column
flags an archive whose deletion is blocked (`held`, `dirty`, `unpushed`,
`orphaned`, `running`, or `blocked`). `xwing env restore --session <environment-id>` reactivates an
archive and clears its deletion date. Archiving stores repositories without
unrecognized ignored files as treeless snapshots in place (preserving
staged/unstaged diffs, untracked files, and detached-HEAD refs) instead of full
checked-out worktrees, keeps per-environment scratch (`xwing env scratch path`,
stored directly at `<env>/.scratch`), and caps environment-owned evidence
(`xwing env evidence path`, stored under `~/.xwing/evidence/envs/<session-id>`
and symlinked at `<env>/.evidence`) at 250 MiB by pruning raw media and archive
blobs oldest-first; permanent deletion unlinks `.evidence` and removes the
environment root (including `.scratch`) and its evidence directory. Cross-environment, release, benchmark (`<project>/benchmarks/`,
exempt from pruning), and Sparkwing project evidence lives under
`~/.xwing/evidence/projects/<project>[/<work>]` via `xwing env evidence path --project <name> [--work <subpath>]`. See
[environment lifecycle](internal/docs/pages/project-config.md#landing-and-environment-lifecycle).

---

## Optional work environments

When selected, Xwing creates opaque, searchable work environments under
`~/.xwing/envs/<number>`. Each root contains a human-editable YAML `.xwing`
manifest and zero or more repository worktrees:

```text
~/.xwing/envs/3/
├── .xwing
├── acme-ws/
└── acme-web/
```

```sh
xwing env set --description "ticketless investigation"
xwing env set --ticket WORK-42 --description "Redis stability update"
xwing env set --profile acme
xwing env set --ticket ENG-42 --pr 252            # inside an environment: add links
xwing env adopt --branch feature/existing-work
xwing env adopt --pr https://github.com/acme/service/pull/123
xwing env show
xwing env current --path
xwing env rename --session '#3' --name search-filters
xwing config profile create --name acme-local --from-current
xwing env links
xwing env links --open
xwing env branch rename --name feature/search-filters
xwing env activity --since 2h
xwing env health
xwing env doctor
xwing env context -o json
xwing env attach --repo infrastructure
xwing env repair
xwing env copy --path . --dry-run
xwing switch
xwing switch WORK-42
xwing switch -
```

Outside an environment, `set` creates one and includes the current Git
repository. Inside one it appends tickets, pull requests, and timestamped
description notes. Repeated tickets and pull requests are deduplicated; notes
are intentionally a journal. Ticket metadata is optional; a mutable name may
represent a group or investigation without Xwing interpreting it. `--profile`
adds the profile's configured local repositories and still includes the current
repository unless `--profile-only` is passed. New branches are named
`xwing/<short-id>` and fork from freshly fetched remote default branches, or
from a local default branch that holds unpushed commits; a diverged pair
leaves that repository pending with a warning;
`--current` bases the current repository on its present HEAD, and `--offline`
explicitly permits a cached base.
Worktrees must use a task branch; Xwing reserves the repository default branch
for the source checkout. The default branch can still be the worktree base.

`adopt` requires an explicit branch or pull request. A branch name or PR number
uses `--repo <name|path>` or else the current repository, and a failure names the
repository taken from the current directory; a full GitHub PR URL resolves its
repository from configured origin remotes. If the branch is
already checked out, choose to jump to its Xwing environment, safely take it
over, create the next `-cp` copy, or cancel. Scripts use `--jump`, `--takeover`,
or `--copy`. Takeover refuses dirty worktrees.

Profiles and repository aliases live in `~/.xwing/config.yaml`:

```yaml
repositories:
  acme-ws:
    path: ~/code/acme-ws
    default_branch: main
    dependencies:
      - path: web
        manager: npm                 # or pnpm
        # lockfile: package-lock.json # default; pnpm-lock.yaml under pnpm
        # runtime: node              # default

profiles:
  acme:
    repositories: [acme-ws, acme-web]
    freshness: rebase
    copy:
      include: [.envrc, "config/local/*"]
      exclude: [.terraform, "*.tfstate*"]
    hooks:
      enter: ["./dev/check-prerequisites"]
      refresh: ["./dev/sync-generated"]

finder:
  time_format: relative # relative or absolute

trackers:
  ENG:
    kind: linear
    link: https://linear.app/acme/issue/{key}
owners:
  acme:
    branch: "{prefix}-{number}-{slug}"
    delivery: pull-request
    tracker: ENG
links:
  default_host: https://github.com
```

Existing-environment commands accept `--session <id|name|ticket>` from any
directory. Explicit selection overrides the enclosing environment. Use `--repo`
for repository operations such as `exec`, `branch rename`, `copy`, `prune` and
`remove`. Without `--repo`, `remove --session` removes the whole environment.

Ticket-aware `env add` and `env attach` use owner branch patterns and tracker titles;
`--branch` and `--slug` override them. `env adopt --ticket <key>` discovers matching
remote branches across configured repositories. See the
[tracker and owner configuration guide](docs/migrations/tracker-owner-config.md)
for placeholders, committed policy precedence, and the `links.tickets` migration.

`xwing env links` collects every ticket and pull request attached to the current or
selected environment. Explicit HTTP(S) URLs are preserved, configured ticket
prefixes expand `{key}` and `{prefix}`, and references such as
`owner/repository#42` become pull-request URLs. Pretty output keeps unresolved
references visible; plain output emits one resolved URL per line and JSON
includes resolution state. `--copy` copies resolved URLs. `--open` opens them,
asking for confirmation when several tabs would be created (`--yes` is required
for unattended use).

Linking a ticket or pull request records its title. A tracker's `show` command
supplies ticket titles; a `kind: linear` tracker without one queries Linear's API
when `LINEAR_API_KEY` is set; other keys ask `bitwing ticket show`. Pull-request
titles come from `gh`. `xwing env refresh` and `env adopt` fill missing titles,
record pull requests opened from attached branches, and link a ticket key that
leads a branch name's last segment, such as `ENG-42` from `eng-42-fix`, when its
prefix is a configured tracker or a lookup returns a title. `xwing env links --refresh` refetches every
title for one environment, and `--refresh --all` does so for every active
environment. Lookups are best effort: failures print a warning, keep any recorded
title, and never fail the command. `env set --offline` skips them.

Rename the branch checked out by the repository containing the current
directory with `xwing env branch rename --name <new-name>`. From the environment root, or
to target another member, pass `--repo <name>`. Xwing validates collisions,
renames the local Git branch, and updates `.xwing` together; it never pushes the
new branch or deletes the old remote branch.

Generated operational state lives beside the editable manifest:

```text
.xwing-state/
├── events.jsonl
├── operations/
├── snapshots/
└── logs/
```

Xwing appends lifecycle events for creation, metadata changes, entry, refresh,
repository and branch changes, copies, hooks, foreground `app.command`
verification runs (`test`/`build`/`run`), archive, and restore. When xwing
runs under an AI agent, each event records the agent's harness and session ID
(`XWING_AGENT_HARNESS` with optional `XWING_AGENT_SESSION`, Claude Code's
`CLAUDE_CODE_SESSION_ID`, Codex's `CODEX_THREAD_ID`, or `AI_AGENT` with
optional `AI_AGENT_SESSION_ID`). The first command an agent runs inside an
environment, or that selects an active or archived environment by reference
such as `--session`, `--join`, or `xwing switch`, appends one `agent.session`
event even when it changes nothing. Listing environments, `xwing env gc`,
`health`, `doctor`, and `activity` attribute none, and presence alone never
counts as activity for automatic archiving. A command an agent runs from inside
an active environment appends an `agent.activity` event, at most hourly, which
does count.
`activity` filters that journal by time and limit and shows each event's agent. `health` provides compact status for
scripts; `doctor` explains missing sources and worktrees, branch mismatches,
dirty or behind repositories, missing remotes, a source repository bound by
`core.worktree`, invalid hooks, pending setup, and interrupted Git operations. `context` combines the session, resolved
links, health, ten recent events, and the agent sessions that worked there, with
a `claude --resume` or `codex resume` hint, without exposing environment
variables or log contents.

Each session also advertises a private `exchange_path`. `xwing env handoff` stores
provider-neutral JSON envelopes, copied attachments, and immutable disposition
receipts there, so a different agent can resume from concise judgment and live
repository facts without a transcript or mandatory ticket system. Entries outside
`envelopes`, `receipts`, and `artifacts` are scratch that reclaim and maintain
may remove. Run
`xwing docs handoffs` for the request schema and command examples.

Finder rows use stable `#001`-style environment numbers, relative created and
last-used columns, labeled ticket/PR/custom-branch metadata, and only the latest
unique note. Generated `xwing/<id>` branches and opaque IDs stay out of the row
but remain searchable and appear in the preview pane. Environment numbers are
accepted by commands (`xwing env open --session 2`, `xwing env show --session '#002'`). Set
`finder.time_format: absolute` to show calendar dates in finder columns.
The chooser preview highlights dirty, behind, incomplete, missing, and failed
repositories. Press `ctrl-e` to edit, `ctrl-r` to refresh, `ctrl-a` to archive,
or `ctrl-y` to copy the environment path.

`xwing env rename --session <environment> --name <name>` adds a memorable mutable alias without
changing the permanent number or opaque ID. `xwing env current` prints the short
handle and supports `--path`, `--id`, plain, and JSON output. Capture a useful
environment as a reusable profile with
`xwing config profile create --name <name> --from-current`.

Profiles may declare `enter`, `refresh`, and `archive` hooks. Hooks are copied
into the session manifest and never run implicitly; pass `--run-hooks` to the
corresponding command after reviewing them. `xwing env set --agent` marks an
environment for automation while retaining the safe default that published
branches may not be rewritten.

Profile creation is resumable. Successful worktrees remain when another
repository fails, `.xwing` records the pending repository and error, and
`xwing env repair` retries it. Missing repositories, Git/worktree failures, and
copy failures exit nonzero and appear in the JSON `warnings` field so agents
never mistake an incomplete environment for a ready one. A pending repository
is recorded as an absolute path, resolved where the environment was created, so
a refresh run from any other directory retries that repository and never adopts
a same-named one that happens to sit beside it. `xwing env repair` keeps the
worktrees it already has and exits nonzero while any member is still pending.

`xwing switch` opens an `fzf` picker, most recently used first, and prints the selected root;
`xwing switch <#n|name|ticket>` jumps without the picker and `xwing switch -` returns to the environment you left. Switching records entry but does not fetch or prepare dependencies. Run `xwing env refresh` to reconcile the enclosing environment's repositories and declared dependencies.
Other text searches environment metadata: the handle, ID, name, profile, status, tickets and pull requests with
their titles, notes, recorded agent session IDs, up to 50 commit subjects past each repository's base, and each repository, reference, and
pending repository's name, source, branch, and base. Every term must match, and exact values rank above prefixes,
substrings, and fuzzy matches. An unnamed environment shows its first ticket or pull-request title in the name column.
`xwing init` installs zsh or Bash integration so the printed path changes the parent
shell directory; `set`, `adopt`, and `open` change it the same way. Under that
integration the environment summary is written to stderr so stdout carries only
the path. Automation should use explicit `--new` or `--join` and JSON output; no
chooser is opened when stdin is not interactive.

`env create` captures global copy rules, and `env add` captures the repository's
rules when first adding it. `env create --repo` uses the same copy setup.
These commands copy the default local environment files, including `.envrc`,
and configured includes, honoring exclusions and preserving existing files.
Repeating `env add` uses the captured copy rules.

`xwing env copy --path .` copies the configured artifact set from a repository's primary
checkout without overwriting existing files. Global, profile, and repository
exclusions accumulate; an explicitly named path bypasses ordinary exclusions.
`.git` and `.xwing` are reserved and can never be copied. Use `--dry-run` to
preview and `--force` to overwrite.

`xwing env archive` dehydrates an environment in place under
`~/.xwing/envs/<number>` without deleting branches or files. Archived entries
are hidden from normal discovery; `xwing switch --all` restores a selected entry,
or use `xwing env restore --session <id>` explicitly. Restore names the
dependency installs archiving dropped; `--install` reinstalls them.

## Development sessions (`xwing env`)

Each newly created session uses the canonical user-facing path
`~/.xwing/envs/<number>`. Its immutable random ID lives in the manifest, and
older sessions under `~/.xwing/envs/<id>` or `~/.xwing/sessions/<id>` remain
readable in place. Its
human name and optional ticket association are metadata, so they may change
without changing identity. A session can start empty, then gain worktrees from
several repositories. Each worktree keeps its own branch, base, state, and
freshness record.

Adding a repository copies small `.env` files from the primary checkout when
present. It never links `node_modules` from another checkout: build tools such
as Turbopack reject a dependency tree outside the project filesystem root.

A configured repository may instead declare one or more package roots with
`dependencies`. Environments stay lightweight by default: `env create`, `env add`,
`env set`, `env attach`, `env adopt`, `env open`, `env enter`, and `env exec`
record those declarations without running a package manager unless you pass
`--install`. When you pass `--install` or run `xwing env refresh` / `xwing env repair`,
Xwing runs `npm ci` or `pnpm install --frozen-lockfile` in each root, creating a real per-worktree
`node_modules` while reusing the manager's configured content cache or store, including `.npmrc`
and `npm_config_cache` settings. The install record is keyed by the lockfile digest
and the current Node/manager versions. `status` and `doctor` report a missing or
stale install without invoking Node or the package manager when `node_modules` is absent.
Setup under `--install` is best-effort: Xwing keeps
the Git environment usable and prints a warning when the toolchain, lifecycle,
or registry is unavailable. These setup failures exit zero and appear
separately as `dependency_warnings` in JSON; consumers must inspect that field
or repository dependency status when readiness matters. `env exec --install` likewise
warns and runs the requested command, allowing Git and other dependency-free
work. An explicit `refresh` or `repair` reconciles declared dependencies, records
the same state, and returns nonzero so automation can require dependency readiness.
The declaration is optional; repositories without it receive no
dependency-install ceremony.

Mutable state lives beside the session manifest, outside every worktree, so
nothing untracked dirties a checkout. Legacy environments under
`~/.xwing/worktrees/<repo>/<branch>` and `~/.xwing/state/<repo>/<branch>` are
automatically indexed in place. Their paths, warm caches, and tool pins do not
move.

### Commands

```
xwing env create --name <name> [--ticket <key>] [--freshness <policy>] [-o json]
xwing env create --repo <path-or-name> --branch <branch> [--base <ref>] [--install] [-o json]
xwing env add [--session <id|name|ticket>] --repo <path-or-name> [--branch <branch>] [--base <ref>] [--install]
xwing env find --repo <path-or-name> [-o json]
xwing env status [--session <id|name|ticket>] [--refresh] [-o json]
xwing env policy [--session <id|name|ticket>] --freshness off|fetch|rebase|stash-rebase
xwing env refresh [--session <id|name|ticket>] [-o json]
xwing env enter [--session <id|name|ticket>] [--repo <path-or-name>] [--install] -o plain
xwing env exec [--session <id|name|ticket>] [--repo <path-or-name>] [--install] [--scratch] -- <command> [args...]
xwing env evidence path [--session <id|name|ticket>] [-o pretty|json|plain]
xwing env evidence path --project <name> [--work <subpath>] [-o pretty|json|plain]
xwing env scratch path [--session <id|name|ticket>] [-o pretty|json|plain]
xwing env list [--sessions] [-o json]
xwing env gc [--apply] [-o json]
xwing env hold register|release|list [--session <environment>] [--owner <owner>] [--key <key>] [--label <text>] [-o json]
xwing env bundle create --name <batch> --repo <repo> --from <env1,env2,...> [--base <ref>] [--branch <branch>] [--install] [-o pretty|json|plain]
xwing env bundle add [--session <bundle>] --from <env1[,env2,...]> [-o pretty|json|plain]
xwing env bundle drop [--session <bundle>] --member <env-ref> [-o pretty|json|plain]
xwing env bundle status [--session <bundle>] [-o pretty|json|plain]
xwing env reclaim [--idle <duration>] [--older-than <duration>] [--dependencies] [--apply] [-o json]
xwing env maintain [--dry-run] [--prune-containers] [--install-timer|--remove-timer] [-o json]
xwing env remove <path-or-id> [--force] [--keep-branch] [-o json]
xwing env remove --session <id|name|ticket> [--force] [--keep-branch] [-o json]
```

Use `env exec --scratch -- <command>` for disposable foreground-command files on
Linux/WSL. It sets the child's `TMPDIR` to a private directory under
`<Xwing home>/scratch/<environment-id>/<run>/tmp`, outside the environment root.
The local command and its descendants stop before scratch is removed, including
on failure or interruption. Maintenance reclaims acknowledged completed leftovers
even below its storage budget. Running and uncertain owners are preserved.
Missing or corrupt owner records require manual inspection. Keep source, secrets,
evidence, and files used by remote jobs, containers or daemons outside this scope.
Ordinary `env exec` keeps its existing environment and process behavior.

Inside an environment, `add`, `status`, `refresh`, `enter`, `exec`, and `policy` use that environment when `--session` is absent. Outside one, they require `--session`; pass it from anywhere to target another environment.

- **create** makes an empty ticket-less or ticket-associated session. Reusing a
  name is idempotent. The older `create --repo --branch` form remains supported
  and joins or creates the session named by the branch.
- **add** fetches `origin` before creating a new branch. A default-branch base
  starts at the fetched remote tip, not a possibly stale local checkout. When
  the local default branch holds unpushed commits it wins instead, and the
  result names how many the new branch carries. When the two have diverged, add
  stops and asks for `--base origin/<branch>` or `--base refs/heads/<branch>`.
  Offline adds still work from the last known base and report `stale: true`.
  `--branch` names the branch and defaults to the session name; `--base` forks
  it from any ref, so a second repository joins a group at the group branch
  rather than at the default branch.
- **find** is observational. It uses a validated local session index when one is
  available and falls back to a bounded scan of readable session manifests when
  a restricted agent cannot refresh the index or create Xwing's global lock.
  Unreadable or malformed session metadata remains an explicit error.
- **`--repo`** accepts a filesystem path. A bare name defaults to `~/code/<name>`.
  Pass an explicit path or configure a repository alias to use a different location.
  A path inside either a primary checkout or a linked worktree resolves to the
  same repository. **find** returns every session containing it.
- **enter** refreshes Git state first, then prints a worktree path for shell command
  substitution. **exec** does the same before builds, tests, and linting. Pass
  `--install` to either when you also want to install missing or stale configured dependencies.
- **policy** controls existing branches: `off`, `fetch`, `rebase` when clean,
  or `stash-rebase` with an explicit temporary checkpoint. Dirty worktrees are
  never rewritten by `rebase`; published branches are never rewritten unless
  `--published allow` is selected. Defaults are `fetch` and `deny` and may be
  seeded with `XWING_FRESHNESS` and `XWING_PUBLISHED`.
- **remove** takes a worktree path, an environment number (`498` or `#498`,
  the `<number>` in `~/.xwing/envs/<number>`, when that session holds exactly
  one worktree), or a `<repo>/<branch>` id, and refuses a worktree with
  uncommitted changes unless `--force` is passed. `--session`
  removes a whole session instead: every repository worktree it holds, its
  manifest, and its directory. That is the only form that can reclaim a session
  holding no worktree yet — the state a coordinator is left in when `create`
  succeeded and the first `add` failed — and it refuses the whole session,
  removing nothing, if any of its worktrees is dirty. It unregisters worktrees
  the session holds in git but never recorded too, because those are what keep
  a branch checked out. A checkout whose source repository was deleted or
  moved is an orphan git can no longer open; both forms refuse it by naming the
  missing source, and `--force` deletes the directory outright since there is
  nothing left in git to unregister. Removal also deletes each local branch the
  repository's merge target already contains and reports what became of every
  branch; containment is judged from the last fetch, a branch holding commits
  the merge target does not keeps its place, and `--keep-branch` keeps them all.
- **gc** lists environments inactive for `maintenance.archive_after_days`
  (default 14), which it archives in place, and
  archives older than `maintenance.delete_archive_after_days` (default 30), which it permanently deletes when no work would
  be lost, with the reason for each blocked one. It changes nothing until
  `--apply`. Environment creation runs the same pass. See
  [Landing and retirement](#landing-and-retirement).
- **hold** records that work outside Xwing, such as an agent thread, still needs
  an environment. Each owner and key registers and releases its own hold
  idempotently. While any hold remains, automatic cleanup and disk-pressure
  reaping skip the environment and `archive`, `close`, `delete` and `remove`
  refuse it, even with `--force`. Holds never expire; `hold list` shows them and
  `hold release` drops a stale one. See
  [external holds](internal/docs/pages/environments.md#external-holds).
- **pin / unpin** registers or releases a user hold (`user`/`pin`) so automatic
  archiving, disk-pressure reaping, and deletion skip the environment until
  unpinned.
- **list** prints one row per worktree. `--sessions` lists environments
  instead, one JSON object each, including empty and archived ones with
  `tickets`, `pull_requests`, `pinned`, `holds`, and each repository's source,
  path and branch. It reads without migrating, running Git, or recording
  activity, and fails rather than printing a partial list when a manifest or
  hold file is unreadable.
- **reclaim** reports ignored build output, foreign `.exchange` scratch entries,
  orphaned candidates, and with `--dependencies` the `node_modules` installs a
  declared dependency or the repository's install command rebuilds, listing the
  ones it skips and why, across active and archived environments. Sizes count
  the blocks deletion frees, treating hard links and a pnpm store on the same
  device as shared. `--apply`
  removes them. Handoff `envelopes`, `receipts`, and `artifacts` stay intact.
  `--idle` defaults to 7d. `--older-than` keeps recently modified storage and
  defaults to 0, which accepts any age.
- **maintain** trims the shared Go build cache, least recently used first, to
  80% of `maintenance.go_cache_max_gb` (default 15) once it exceeds that limit,
  reclaims build output, exchange scratch, and orphaned candidates largest first
  when `envs`, `candidates`, and `scratch` exceed `maintenance.storage_max_gb`
  (default 100), stopping at 80% of the limit or when no eligible items remain.
  Active and archived environments qualify, however recently used; only storage modified
  within `maintenance.storage_protect_hours` (default 24) is kept. Still above
  target, it archives the oldest idle environments in place, then deletes
  archives least recently active first, only those that pass every `env gc`
  deletion guard and were neither archived nor active within that window.
  Dependency installs require
  `reclaim --dependencies`. `--dry-run` reports planned sizes and counts. It
  removes `.lintcache`, `.lint-cache`, `.golangci-cache`, `.tmp` and `.claude-scratch` from
  worktrees that ignore them, unless they hold a tracked file or a repository, and lists idle environments and leftover agent
  Docker containers without removing them. Commands that add disk start it in
  the background every `interval_hours` (default 6) or when the cache has likely
  outgrown its limit; `--install-timer` schedules `env gc --apply` and the pass
  with a systemd user timer on Linux or a launchd agent on macOS, which run at
  low priority and never defer while the host is busy.
  `maintenance.disposable_ignored` lists ignored directories, such as
  `.t3/caches`, that this machine's tools regenerate, so they do not block
  automatic deletion. With
  `maintenance.free_space_warn_gb` and `maintenance.free_space_path` set,
  commands that add disk first warn on stderr when that filesystem is below the threshold and
  then run unchanged.
- **add** is all-or-nothing. A failure after the worktree exists but before the
  session records it removes that worktree, so a retry finds the branch free.

### Script against sessions

Use `--output json` for structured results. `xwing env create --output json`
reports the session and whether it was created. `xwing env add --output json`
reports the attached worktree, including its path, branch, and session ID.
See the [environment output contract](internal/docs/pages/environments.md#machine-readable-status)
for field details.

### Inspect the installed build

`xwing info` reports your build, its source checkout, and the Xwing state
paths. Use `xwing info --for-agent` for script and agent guidance.

### Staying current

`go install` puts the binary on PATH, but it stops tracking source once a later
merge lands and nobody reinstalls — the tool you run is no longer the code that
was built. `XWING_SOURCE_DIR` points at your local xwing checkout; every run
compares the binary's build commit against that checkout's HEAD, printing a
one-line hint to stderr when the binary has fallen behind:

```
xwing: binary is 1 commit behind /path/to/xwing (abc123 → def456) — run: xwing update
```

`XWING_SOURCE_DIR` defaults to `~/code/xwing`. Set it to the absolute path of
your Xwing checkout if you keep the source elsewhere. `xwing init` adds the
default export and navigation loader to `~/.zshrc` for zsh or `~/.bashrc` for
Bash, as selected by `$SHELL`. It uses `~/.zshrc_profile` when setting up
zsh and that file already exists. For other or unset shells it uses the zsh
default. Repeat setup safely. To reset an existing profile export to the
default, pass `--force`.

## Project application profiles

Use `xwing config env init`, `inspect`, and `exec` for project application configuration. `source .env-load <profile>` supports Bash and zsh. Values remain in central machine-local files; tracked `.xwing-env.yaml` declares profiles and required variables. This differs from `xwing config profile`, which selects session repositories. See [the project configuration guide](internal/docs/pages/project-config.md).

`XWING_PROJECT_ENV_STATE` is exported shell restoration state. It can contain original credential values and is reported only as set/unset. Do not log or commit it.

## Dependencies

- `gopkg.in/yaml.v3` reads the existing YAML environment and profile manifests.
- `golang.org/x/term` distinguishes actual terminals from redirected output for version reports without platform-specific ioctl code.
- `golang.org/x/sys` provides operating system calls for process management and filesystem operations.

## Version checks

`xwing version` identifies the executing binary. `xwing update --check` compares
the native install target with local source without fetching or installing. Read
`xwing docs version-checks` for states, source selection and output options.

### Native development builds

From the repository root, `go run ./cmd/build --out /tmp/xwing` records exact Git
identity for ordinary and linked worktrees. Bootstrap with
`go run ./cmd/build --install`; later `xwing update` uses the same build metadata.
The embedded revision and dirty-state stamp survives `-trimpath` and symbol
stripping, so update checks can read it without executing the installed binary.
See `xwing docs version-checks` for dirty-state and source-selection semantics.

## Worktree tool candidates

Declare a native installer in `.xwing-env.yaml`, then run
`xwing tool install --session <environment> --repo <repository>`.
`xwing tool list --session <environment>` shows the namespaced launcher, build
identity, private runtime paths and shared caches. Candidates share one Sparkwing
pipeline cache and one Playwright browser cache under
`$XWING_HOME/candidates/.shared`, apart from the host user's caches. Install keeps
the current and previous build generations. See `xwing docs pinned-tools` for the
contract.

Protected candidate execution and installer hooks currently require Linux.
Existing artifact inspection remains available on macOS; ordinary environment
management and project builds are separate operations. After updating Xwing,
run `xwing init` to fence older managed launchers, then reinstall candidates
reported as `refresh_required`. Artifacts and runtime data are retained.
See [the owner migration](docs/migrations/candidate-process-owner.md).

### Candidate services

A Sparkwing candidate can run its own dashboard with
`x-sparkwing-7 serve start`. It reports a private loopback URL and log path.
Use `serve status` to inspect it, `serve stop` to stop it, and `serve restart` for explicit replacement. Repeated start preserves the running process and effective options. `serve logs` returns a bounded tail.
`--addr 127.0.0.1:4344` selects a local port; the default selects an available one.

The dashboard keeps a matching admission daemon alive, and foreground candidate
commands reuse it. Both processes belong to the immutable candidate build.
Reinstall and removal stop them before changing the candidate and refuse
uncertain ownership. Once the runtime is verified idle, they clear its scratch
`TMPDIR`. Other runtime data and build generations remain after removal.
Protected runs use a private owner that verifies descendant cleanup before
acknowledging completion. Owner loss or incomplete cleanup remains an error;
saved process-group numbers are never a fallback shutdown target.

### Native update destination inputs

`GOBIN` selects the install directory. Otherwise Go user configuration (`GOENV`,
or the OS user-config directory's `go/env`) and distribution configuration under
`GOROOT` supply defaults, followed by `GOPATH` and its first `bin` directory.
`GOENV=off` disables the user file. When these facts cannot identify the Go
distribution behind a wrapper, `update --check` reports unknown without running
Go. `GIT_GRAFT_FILE` requests custom history and makes source comparison unknown.
`info` lists these inputs and whether each is set, without printing values.

### Reference repositories

New environments created by `env set` include detached reference worktrees for
all configured repositories outside the attached member list. Use
`--references none` to omit them or `--references repo-a,repo-b` to select aliases.
Reference creation failures appear as warnings and leave attached work usable.
References use the default branch tip, with a cached tip when fetching fails.
They have no dependency installs or copied local files.

References are for reading and searching. This is an advisory role, not a
filesystem permission boundary. `env attach --repo <alias>` promotes a reference
at its existing path and HEAD, creates the task branch, and applies dependency
and copy rules. Existing files and uncommitted edits are preserved.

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


## Optional integrations

Xwing can look up ticket titles through an installed Bitwing CLI and check
an installed Sparkwing CLI's work queue before deferring maintenance. It
skips these checks when the corresponding CLI is unavailable. Candidate
runtime profiles are available for Bitwing and Sparkwing. Installers for other tools can use the build-only profile.

## License

MIT. See [LICENSE](LICENSE).
