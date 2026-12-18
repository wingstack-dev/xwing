# Changelog

The changelog records user-facing changes by commit. See
[VERSIONING.md](VERSIONING.md) for the stability contract and
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) for the format.

## How to read this

Each entry leads with a bold scope (`**cli:**`, `**env:**`, `**init:**`,
`**update:**`, `**release:**`, ...) so you can scan for the surface that affects
you. Breaking changes get an inline `(Breaking)` marker after the scope and a
link to a section under [docs/migrations/](docs/migrations/) — click through for
before/after and the upgrade steps the one-line summary can't fit.

What belongs here:

- User-facing behavior: new commands, flags, defaults, the `~/.xwing` layout,
  the `XWING_*` environment contract, removals.
- Breaking changes: any rename/removal of a CLI flag or subcommand, or of a
  covered environment variable listed in [VERSIONING.md](VERSIONING.md). Mark
  these entries `(Breaking)`.

What does **not** belong here:

- Internal refactors invisible to a user: changes inside `internal/*` that keep
  every command, flag, and environment variable identical.
- Per-commit narrative. Related commits consolidate into one user-facing line.

---

## [Unreleased]

- **env:** `env land` can use global verification for repositories without a committed landing policy. The fallback targets the default branch and pushes only when configured. A machine policy can disable fast-forward delivery across repositories.
- **env:** (Breaking) Reclaim and storage-budget maintenance skip held and pinned environments. Reclaim checks holds under the environment lock before removing each item. See [reclaim migration](docs/migrations/ignored-dependency-cleanup.md#reclaim-respects-holds-and-pins).
- **env:** (Breaking) `env reclaim --dependencies`, `env delete`, and archive expiry treat Git-ignored `node_modules` directories at any depth as disposable without a lockfile or install declaration. Reclaim keeps tracked files and drops the old skipped-install records. See [dependency cleanup migration](docs/migrations/ignored-dependency-cleanup.md#git-ignored-node_modules).
- **env:** (Breaking) Archives preserve unrecognized ignored data in snapshots and drop `node_modules` and known build caches when Git lists the directory or one of its parents as ignored. Archive cleanup keeps repositories inside caches and declared generated directories outside ignored `node_modules`, and cleans up full-tree archives only after saving them. See [archive cache cleanup](docs/migrations/archive-caches.md#cache-paths-removed-on-archive).
- **env:** `env gc` reports an inactive environment whose worktree is gone as blocked, naming the `xwing env prune` command that forgets it. Previously it listed such an environment as due, and `--apply` failed to archive it.
- **env:** `env delete` refuses a snapshot archive whose source repository exists but cannot be inspected, instead of skipping the check that its archived commits are on a branch.
- **env:** `env reclaim --apply`, junk removal and the storage pass measure each item again immediately before removing it and keep one that changed after the report, to the sub-second, or can no longer be read in full, so a file written between the report and removal survives, even within the same second.
- **env:** Reclaim, junk removal and deletion keep a build output or junk directory that lies inside another repository nested in the worktree, such as `vendor/dist` beside `vendor/.git`, and check again before removing it. Previously an outer repository that ignored `vendor/` let reclaim remove the nested repository's tracked files.
- **env:** `env gc` deletes an archive only after it has been quiet for the whole of `maintenance.delete_archive_after_days`: an activity-log event other than agent presence, or a file deletion would remove changed inside that window, restarts the wait, and an activity log or file it cannot read in full keeps the archive. Previously only the archive time counted, so a capture written into an old archive's `.scratch` was deleted with it.
- **env:** A Git ignore check that fails, rather than answering, keeps the worktree or archive it was judging. Previously a failed check could count an ignored directory holding the only copy of its data as nothing to keep.
- **env:** Deletion protects declared outputs and generated directories that hold a repository of any common version control system, including bare Git repositories.
- **env:** `env reclaim` and `env maintain` keep a build output or junk directory that holds a tracked file under any letter case or a repository of any common version control system, including a bare Git repository, and check both again, along with whether Git still ignores it, immediately before removing it. Because such a directory is now kept, a storage pass above its limit moves on to the next largest eligible build output, which can be one it previously left in place.
- **env:** A snapshot archive whose worktree removal fails partway keeps its snapshot instead of discarding it, so untracked files Git already removed are not lost; the error says how to finish the removal before restoring.
- **env:** The timer `env maintain --install-timer` installs no longer passes `--defer-when-busy`, which kept a continuously busy machine from ever running its pass; it relies on the low CPU and idle I/O priority it already sets. Reinstall the timer to pick this up. `--defer-when-busy` stays available for manual runs.

- **info:** Agent guidance describes Xwing commands and contracts using the documentation shipped with the tool.

- **init:** Install shell navigation in `~/.zshrc` for zsh or `~/.bashrc` for Bash, preserving an existing `~/.zshrc_profile` for zsh. Report the selected file and show how to reload it after changing the source export or shell loader.

- **build:** (Breaking) The Go module moved to `github.com/wingstack-dev/xwing`. Rebuild an existing installation from source once. See [migration](docs/migrations/module-path.md#go-module-path).

- **env:** Added deterministic `xwing env bundle` (`create`, `add`, `drop`, `status`) to stack independent member environments onto an integration branch with clean rollback on cherry-pick conflicts, structured member provenance in `.xwing`, `bundle.created`/`bundle.updated`/`bundle.member_dropped` events on both bundle and member environments, stale-member detection, and automatic `land` provenance propagation to bundled member environments when `xwing env land` succeeds on a bundle.
- **env:** Collapsed and parallelized Git inspection across `env list`, `env status`, `env health`, `env doctor`, and `env context`, stopped running legacy worktree migration on read-only paths (now explicit via `xwing env migrate`), enriched `xwing env list --sessions -o json` with additive `tickets`, `pull_requests`, `pinned`, and `holds` fields in a single manifest-and-holds pass with zero Git calls, persisted published PR URLs to `pull_requests` on `xwing env publish`, added harness-agnostic agent attribution (`XWING_AGENT_HARNESS`, `XWING_AGENT_SESSION`, and `AI_AGENT_SESSION_ID`), and recorded commit-bound `app.command` events on foreground `xwing app test`/`build`/`run` completions.
- **env:** Consolidated all evidence under `~/.xwing/evidence/` (`envs/<session-id>` for environment-owned evidence and `projects/<project>[/<work>]` for cross-environment, release, benchmark, and Sparkwing evidence via `xwing env evidence path --project <name> [--work <subpath>]`), symlinked `.evidence` into environment roots, and added a real `<env>/.scratch` directory (`xwing env scratch path` and `scratch_path` in JSON) that survives archive and restore until permanent deletion.
- **env:** (Breaking) Archiving now dehydrates snapshottable worktrees **in place** under `~/.xwing/envs/<number>` (preserving `.scratch`, `.exchange`, `.evidence`, and extra root files) instead of moving the directory to `~/.xwing/archives/<id>`. Added one-shot `xwing env migrate [--dry-run]` to move legacy `~/.xwing/archives/<id>` archives, flat `~/.xwing/evidence/<id>`, `~/evidence/<project>`, and legacy `.scratch` symlinks into the consolidated layout and removed dual-path runtime compatibility. Raised lazy lifecycle defaults to `maintenance.archive_after_days: 14` and `maintenance.delete_archive_after_days: 30`, added disk-pressure lazy archiving in `xwing env maintain` when storage stays above 80% of `maintenance.storage_max_gb`, and added `xwing env pin` / `xwing env unpin` (user hold `user`/`pin`) to protect environments from automatic archiving, disk-pressure reaping, and deletion. See [migration](docs/migrations/consolidated-storage-and-in-place-archive.md).
- **env:** (Breaking) Environment creation, attachment, adoption, entry, and execution (`env create`, `env add`, `env set`, `env attach`, `env adopt`, `env open`, `env enter`, `env exec`) no longer install configured `repositories.<alias>.dependencies` automatically by default. Pass `--install` on any of those commands to install declared dependencies, or run `xwing env refresh` / `xwing env repair` (or `xwing app install` for `.xwing-env.yaml`) explicitly. Inspecting a worktree whose `node_modules` is absent no longer spawns Node or the package manager, and skipping installation no longer emits `dependency_warnings`. See [migration](docs/migrations/opt-in-dependency-install.md).
- **env:** `env maintain` now skips same-device `pnpm` virtual stores during storage budget walks, bounds its hardlink-tracking memory, lowers CPU and I/O priority for background passes, defers with `--defer-when-busy` (used by scheduled timers and background passes) when host load exceeds 80% of cores or Sparkwing reports admitted or queued work, stops spawning detached background passes after interactive commands when a timer is installed, skips idle-environment walks in background passes, and runs `pnpm store prune` at most weekly when idle. Default `maintenance.go_cache_max_gb` is now `15`, and `maintenance.delete_archive_after_days` configures archive deletion.
- **env:** Added `xwing env evidence path` and `evidence_path` (`~/.xwing/evidence/<session-id>`) for environment-owned work evidence. Archiving enforces a 250 MiB per-archive cap by pruning raw media and archive blobs oldest-first while preserving summaries and screenshots; permanent deletion (`env delete` / `env remove`) removes the environment's evidence directory.
- **env:** Archiving (`env archive` / `env close` / automatic `env gc`) now stores clean or dirty repositories without unrecognized ignored files as treeless snapshots (preserving staged/unstaged diffs, untracked files, source symlinks, and pinning detached HEAD commits under `refs/xwing/archives/...`) instead of keeping full checked-out worktrees on disk. `env restore` recreates the worktree and reapplies the snapshot losslessly; existing full-tree archives remain readable and restorable.

- **app:** A managed run whose supervisor exits while xwing inspects it now reports its recorded exit instead of uncertain ownership or a lost exit code, in `app list` and `app show` and while `app stop` or `env close` waits for shutdown. On macOS this happened often, because each check runs `ps` several times.

- **env:** `maintenance.archive_after_days` (default 14) sets how long an environment may go without activity before gc archives it, and registering or releasing an external hold now counts as activity, so archiving waits a full window after the work holding an environment lets it go. A config file that exists but cannot be read makes `env gc` fail with the reason, and `env show` and the dashboard report it as an archiving blocker, rather than falling back to the default.

- **env:** `env reclaim`, `env gc` and `env maintain` no longer stop at the first entry they cannot read, and `env delete --session id:<id>` no longer fails because some other archive's manifest is unreadable; an archive directory without a manifest no longer breaks any listing. A directory they cannot list, such as one another user or a container owns, and an archive whose `.xwing` manifest is missing, unreadable or malformed are each listed once as `unreadable` with the reason, and with the `chmod` command that makes them readable when you own them; they are never removed or counted as empty. `gc` blocks deleting an archive with any part it cannot read, no candidate tree counts as orphaned while an active manifest is unreadable, and `env delete` is blocked for an ID that also has an archive directory. A size that skipped one is printed as `at least`, and `maintain` reports a partial total below its limit as `limit state unknown` instead of within the limit. Report-only passes still succeed; `reclaim --apply`, `gc --apply` and `maintain` finish and then exit 1. A maintenance pass that finds another running now exits 0. JSON adds `unreadable` counts, `"kind":"unreadable"` records, `storage.measured` and the idle record's `unreadable` count.

- **env:** Archiving drops each `node_modules` install that a `config.yaml` dependency or the repository's `.xwing-env.yaml` `install` command rebuilds from a lockfile, together with the install command's declared `outputs`; source, untracked work and state stay. `env restore` and switching into an archive name each missing install on stderr with the command that rebuilds it, and `env restore --install` reinstalls them. `env reclaim --dependencies` now finds installs an install command owns, such as a pnpm workspace's root `node_modules`, and lists every tree it skips with the reason, as `skipped` lines or `skipped-dependencies` JSON records after the items.

- **env:** Storage sizes in `env reclaim`, `env maintain` and its idle list estimate what deletion frees: files count their allocated blocks rather than their length, and a pnpm virtual store on the same device as its store counts as shared, because pnpm clones, reflinks or hard-links it from the store.

- **env:** An archive whose worktree names a gitdir that no longer exists is blocked as `orphaned`, with one blocker that reports how many files deletion would lose, instead of four git errors and a detached-HEAD guard. `env gc --apply --discard-orphaned` deletes due ones whose other guards pass, listing that loss, and `env delete --discard-work` deletes one; the scheduled pass never does. A detached HEAD in a repository that still exists keeps blocking deletion.

- **env:** `env maintain --install-timer` installs a launchd agent on macOS, and both the agent and the systemd timer now run `env gc --apply` before the maintenance pass.

- **env:** (Breaking) A new branch based on the default branch forks from the local tip when it holds commits `origin` lacks, and the result reports the count. It still forks from the fetched remote tip when the local branch is behind. When the two have diverged, `env add` and reference promotion stop and ask for `--base origin/<branch>` or `--base refs/heads/<branch>`, and `env set` leaves that repository pending with the same message; before, they forked from the remote tip and left the local commits out. `env adopt --copy` of the default branch starts at its local tip. Pretty `env add` output prints the refresh reason as a `note:` line. See the [migration](docs/migrations/default-base-selection.md).

- **tool:** Sparkwing candidates use the v0.74.0 run flags: `sparkwing run` gets `--no-update` instead of `--sw-no-update`, and `--detach` is refused like `--sw-detached`. Candidates also refuse `--route cloud` and `--route burst` (which leave the protected foreground owner) and `repos delete`, and the gate-index error now names `--index`. A repository whose `.sparkwing` pin is older than v0.74.0 needs `sparkwing pipeline upgrade` before a candidate run.

- **update:** Preserve installed build revision and dirty state when built with trimpath.

- **candidate:** A refused nested command now explains that a separately supervised runner can place it outside the protected process tree, and directs you to use the installed or published tool outside the candidate wrapper.

- **env:** A failed `git worktree add` during environment creation rolls back its partial worktree and forked branch. `env remove --force`, `env delete --discard-work` and rollback unregister a worktree that git left locked as `initializing` by an interrupted add; any other lock reason is still respected. `env gc` reclaims an environment holding only such interrupted adds once the lock is 10 minutes old, and its JSON summary gains a `reclaimed` count.

- **env:** Existing-environment commands consistently accept `--session`, including `attach`, `branch rename`, `copy`, `current`, `set` and `prune`. Repository selection is available for `open`, `prune` and `remove`, with explicit selection overriding the working directory.

- **env:** Candidate retirement releases dead owner records only after verifying that no recorded payload or owner-session processes remain. Environment creation leaves individual cleanup failures for `env gc --apply` to report.

- **env:** Removal and deletion accept clean reference worktrees switched to a branch outside Xwing when HEAD is fully merged into the cached upstream default branch. The branch remains available; unmerged commits and local edits stay protected.

- **cli:** Candidate install help and pinned-tools docs show direct installation outside `env exec --scratch` to avoid nested environment locks.

- **env:** Foreground `env exec --scratch` failures say `command exited` while preserving the payload status and cleanup errors.

- **env:** Deletion and gc accept ignored regenerable directories declared in a tracked manifest's top-level `generated` list, plus the exact Sparkwing paths `.sparkwing/.resolved.sum`, `.sparkwing/.tools/`, `.sparkwing/cache/` and `.sparkwing/jobs/.sparkwing/cache/`. Paths must stay contained, untracked and free of symlinks. Other data under ignored parents stays protected.

- **env:** Cleanup accepts ignored app-owned dependency installs and exact files declared in a tracked manifest's `commands.install.outputs`. Declared outputs must be untracked regular empty files contained in the repository. Other files under their ignored parents, tracked paths, symlinks and unrecognized installs stay protected. Blockers name the path to move or remove.

- **env:** `maintenance.free_space_warn_gb` with an absolute `maintenance.free_space_path` prints a stderr warning before commands that add disk when that filesystem has fewer GiB free than the threshold. The command still runs with unchanged output and exit status; a missing or unreadable path warns instead of failing. Off by default.

- **env:** `env exec --scratch` runs a foreground command with a private disposable `TMPDIR` on Linux/WSL. Verified completion removes it immediately, including read-only Go module caches the user owns; maintenance reclaims completed leftovers below the storage budget while preserving active and uncertain owners. Command scratch is included in the storage budget. Completion metadata stays until payload removal succeeds.

- **env:** The post-command maintenance trigger counts Go cache growth from the lowest disk usage seen since the last pass, so freeing other storage no longer hides cache growth until the next timer pass.

- **env:** `env publish` preflights member branches and required PR sections, pushes each branch, then delivers through `env land` or `gh pr create/edit` by committed `landing.delivery` or owner defaults. `landing.template` selects a PR template and `landing.required_sections` requires headings with content. `env doctor` reports commits absent from remote-tracking branches before a machine handoff.

- **candidates:** Serve Sparkwing dashboards through the owned local controller. Readiness uses `daemon status`; `dashboard open` prints a sign-in link.

- **tool:** Sparkwing candidates preserve the caller's D-Bus session address and runtime directory so their local runners can start through the systemd user manager. Readiness uses Sparkwing's service status receipt. Product homes and state remain private.

- **env:** Recognize app-owned dependency setup from `commands.install`; doctor checks for missing `node_modules` without requesting a duplicate installer.

- **env:** `xwing env hold register|release|list` records that work outside Xwing, such as an agent thread or schedule, still needs an environment. Each hold has an owner, a key, a label and optional detail, is idempotent to register and release, persists in `~/.xwing/holds/` and never expires. A held environment is skipped by automatic archiving and deletion, reported as `held` by `gc`, `delete --dry-run` (with a `holds` array), `show` and `doctor`, and refused by `archive`, `close`, `delete` and `remove`, including with `--force` and `--discard-work`. Removal guards every worktree inside the environment, recorded or not. Archive, close, delete and automatic archiving hold the environment lock from the hold check through stopping apps, archive hooks, candidate retirement and the final move or deletion, so a registration that arrives meanwhile waits and then holds the archive or fails because the environment is gone. Archive hooks therefore run under that lock. `info` reports `capability_epoch` 17.
- **env:** `xwing env list --sessions` lists every active and archived environment, including empty ones, as NDJSON `kind: "environment"` records with `id`, `number`, `name`, `ticket`, `status`, `path`, timestamps and `repositories` (`name`, `source`, `path`, `branch`). It reads without migration, activity or notice writes and fails on an unreadable manifest instead of printing a partial list. Plain output prints one ID per line. The default worktree rows are unchanged.
- **ci:** Migrate the gate to Sparkwing v0.68.2, keeping checks local and declaring the worktree lint cache. The Xwing verification command uses the v0.68 run interface.
- **env:** Agent presence no longer keeps an environment alive. `agent.session` events still appear in `xwing env activity` and `context`, but automatic archiving, `xwing env reclaim` and `maintain` idle reports ignore them when measuring inactivity. `xwing env gc`, the automatic lifecycle sweep, `health`, `doctor` and `activity` no longer record agent presence on the environments they inspect, so running them from a Claude Code or Codex session stops resetting every environment's idle clock and blocking automatic archives. An agent running any xwing command from inside an active environment appends an `agent.activity` event, at most hourly and only when nothing else was recorded, which does count as activity.
- **tool:** A Sparkwing candidate accepts the root flags `-C DIR`, `--profile NAME` and `-o FMT` (and their `=` forms) before the verb and checks the verb that follows them, so `x-sparkwing-<n> -C ../service run gate` runs and `-C ../service crons install` is refused. `--profile` stays refused anywhere. The candidate also refuses `cloud connect`, `cloud disconnect`, `repos add`, `repos remove`, `repos prune` and `repos update`, which write state outside the candidate.
- **env:** Permanent deletion and reference refresh and cleanup accept ignored build-output directories, scratch, TypeScript incremental build files and Terraform provider pins alongside managed dependencies. Build-output directories named `next-out/`, Next.js TypeScript shim files named `next-env.d.ts`, Sparkwing `.resolved.mod` pins, and ignored files inside an output directory whose contents (rather than the directory) are ignored are disposable too. Other ignored data, such as `.env`, still blocks deletion. Reclaim also reports ignored `.build-state/`, `next-out/`, `.lint-cache/` and maintenance scratch directories. Maintenance adds `.lint-cache/` to its scratch set. See the [deletion rules](internal/docs/pages/environments.md#deletion-rules) for the exact names.
- **env:** Archiving carries extra environment-root entries and undeclared `.state/` children into the archive and restore brings them back. Restore checks extra-entry destination collisions before moving any files. Permanent deletion accepts regular files directly under `.state/`, plus `.claude-scratch`, `.golangci-cache`, `.lintcache`, `.tmp` and `.lint-cache` directories or empty extra directories at the root or under `.state/`. Other extras stay guarded, including with `--discard-work`. Undeclared `worktrees/` children and `.state/` entries sharing a declared repository state's name still block archiving before any files move.
- **env:** `xwing env maintain` bounds `envs`, `archives`, and `candidates` under the Xwing home with `maintenance.storage_max_gb` (default 100). Above the limit, foreground and background passes reclaim build output, exchange scratch, and orphaned candidates largest first until storage holds 80% of the limit or no eligible items remain. Every environment qualifies, however recently used; only storage modified within `maintenance.storage_protect_hours` (default 24) is kept. Dependency installs require `reclaim --dependencies`. JSON and text reports include storage sizes and removal counts, with planned results under `--dry-run`.
- **env:** `xwing env reclaim` and storage-budget maintenance scan active and archived environments for ignored build output and exchange scratch. Reclaim reports foreign direct children of each environment's `.exchange` as `scratch` and removes them with `--apply`, using the same idle and storage-age windows as build output. Handoff `envelopes`, `receipts`, and `artifacts` stay intact.
- **update:** (Breaking) `xwing update` fetches `origin` and fast-forwards the source checkout to origin's default branch before building, when the tree is clean, on that branch, and has no commits of its own, without overwriting ignored files. A checkout behind origin that cannot move is reported with its commit count and the reason, and a missing origin or failed fetch is reported too; update then builds the current HEAD instead of silently reporting "already current". `--to` leaves the checkout alone. `--pull` is removed. See [migration](docs/migrations/update-source-sync.md).
- **env:** `xwing env maintain --install-timer` writes a minimal `PATH` into the service unit: the xwing binary's directory, the Go toolchain's `GOROOT/bin` (resolved through version-manager shims at install time), the directory holding `docker`, and `/usr/local/bin:/usr/bin:/bin`, instead of the whole interactive `PATH`. Run `--install-timer` again to rewrite an installed unit.
- **env:** New `xwing env maintain` bounds the disk parallel environments fill. It trims the shared Go build cache, least recently used first, to 80% of `maintenance.go_cache_max_gb` (default 40) once the cache exceeds it; removes `.lintcache`, `.golangci-cache`, `.tmp` and `.claude-scratch` from worktrees that ignore them; and lists environments idle for `idle_days` (default 7) and agent Docker containers created and stopped more than a day ago, removing stopped ones only with `--prune-containers`. Cache entries used in the last two hours are kept. `--dry-run` reports sizes and changes nothing. Commands that add disk start a detached pass every `interval_hours` (default 6) or when disk growth suggests the cache outgrew its limit, and `--install-timer` installs a systemd user timer that runs it. Limits live under `maintenance:` in `~/.xwing/config.yaml`.
- **env:** Automatic retirement now archives an environment after 2 days without activity instead of 14, and deletes an archive 7 days after archiving instead of 30. Deletion still requires clean worktrees and commits on a remote-tracking branch. The dashboard `due-soon` state now looks one day ahead instead of three.
- **env:** `xwing env reclaim` counts a hardlinked file's bytes once, and only when every link to it lies in the storage being reclaimed, in both `bytes` and `reclaimed_bytes`. A pnpm `node_modules` links nearly every file from the shared store, so its reported size drops to what removing it frees. A dependency install inside reported build output is no longer reported as a second item.
- **tool:** Candidates share one Sparkwing pipeline cache and one Playwright browser cache under `$XWING_HOME/candidates/.shared` instead of each holding a private copy, and `xwing tool list` reports both as shared resources. A candidate's existing private copy becomes a link to the shared cache at its next reinstall or removal. Install keeps the new build generation and the one it replaced and removes older ones. Reinstall and removal clear the candidate's scratch `TMPDIR` once no owned process remains.
- **env:** Refreshing an environment now adopts a dependency declaration that changed in the configuration, instead of staying pinned to the manager the environment was created with. Changing a root's `manager` and running `xwing env refresh` (or `repair`) moves the environment onto it. An install over a `node_modules` a different manager created now replaces that tree rather than layering on top, which previously left the older manager's full copy of every package on disk.
- **env:** `xwing env reclaim` gains `--older-than`, which keeps storage whose newest file is younger than the given window, so an artifact a build has just produced survives even inside an idle environment. Both it and `--idle` now read `w` and `d` alongside Go's duration units, combined where it helps: `7d`, `4h`, `1w2d`, `3h30m`. Each reported item carries the modification time the window was measured from.
- **env:** New `xwing env reclaim` reports and removes environment storage that a later command rebuilds: ignored build output, installs whose lockfile remains (`--dependencies`), and candidate tool trees whose environment is gone. Environments, worktrees, branches, and authored files stay intact, so disk comes back without losing an environment. `--idle` bounds which environments are considered (default 168h) and nothing is removed without `--apply`.
- **env:** Dependency roots now accept `manager: pnpm` alongside `npm`. pnpm installs with `pnpm install --frozen-lockfile` and reports its content-addressable store as the shared cache, so worktrees that share a lockfile hard-link one copy of the dependency tree instead of each holding their own. `lockfile` defaults to `pnpm-lock.yaml` under pnpm, root detection recognizes both lockfiles and names the manager each implies, and archiving treats a pnpm `node_modules` as managed data.
- **cli:** Every session-scoped command now infers the enclosing environment when `--session` is absent, including candidate-tool, rename, close, delete, restore, and whole-session remove commands. Explicit selectors still target another environment; permanent deletion still requires its immutable-ID confirmation.
- **env:** Session-scoped `add`, `status`, `refresh`, `enter`, `exec`, and `policy` commands now use the enclosing environment when `--session` is absent. Pass `--session` to act on another environment; destructive operations retain their confirmation and force guards.
- **cli:** `xwing switch` now only navigates and records entry. It no longer fetches repositories, prepares dependencies, or prints candidate installer hints. Run `xwing env refresh` to reconcile the enclosing session; human output announces that work before it starts and when it finishes.
- **ui:** The dashboard shows when an active environment archives automatically and when an archive is deleted automatically, on catalog cards and the environment overview, and flags an archive whose deletion is blocked with its reasons. The state filter gains `cleanup-blocked` and `due-soon`. **Clean up** previews what `xwing env gc` would archive, delete, and skip, and applies it after typing `APPLY`. **Keep active** records activity on an environment so automatic archiving waits its full period again.
- **ui:** The dashboard environment overview lists agent sessions from the activity log with first and last sightings and a copyable resume command, and each repository's commit subjects past its base, apart from manifest fields. Catalog search matches the same fields as `xwing switch`, including notes, agent session IDs, and commit subjects, with its fuzzy matching, and lists better matches first with the selected sort breaking ties.
- **ui:** The dashboard environment overview lists linked tickets and pull requests with their titles and links, and the note journal newest first. It adds a ticket, pull request, or note and refreshes titles and finds pull requests, reporting failed title lookups as warnings on the action result. Environment cards show every linked ticket key and the first title of an unnamed environment.
- **env:** (Breaking) Retire environments by age instead of by landing. `env land` leaves the environment active and no longer archives or schedules archiving; its result drops `archived`, `archive_path`, `cleanup_deferred`, and `archive_requested`, and `--keep` is removed. Environment creation and `xwing env gc --apply` archive an active environment after 14 days without activity (manifest times, activity-log events, and HEAD commits) and permanently delete any archive 30 days after it was archived when its worktrees are clean and its commits are on a remote-tracking branch. `env gc` lists what is due and why anything is blocked; its `--archived`, `--fetch`, and `--grace` flags and its merged or ticket-done reclaim are removed. `landing.archive` and `landing.retention_days` are removed from `.xwing-env.yaml`, archives record `archived_at`, and `xwing info` drops `reclaimable`. `xwing switch` previews, `env show`, `env context`, and `env doctor` report the automatic archive or deletion date, and the switch `HEALTH` column flags an archive whose deletion is blocked. See [migration](docs/migrations/environment-lifecycle.md).
- **env:** `env land` names the merge to perform when the target branch moved past the candidate, instead of reporting a bare `git merge-base` failure.
- **env:** Attribute an agent session to the environment a command selects by reference, such as `--session`, `--join`, or `xwing switch`, not only to the environment enclosing the working directory. Archived environments record and report agent sessions too, including from a working directory under the archive. Listing environments attributes none.
- **env:** An active or archived environment that was never entered reports its creation time as `last_entered_at`, so `xwing switch` shows an age instead of `-` and orders it by creation among recently used environments. New environments record it when created.
- **cli:** The `xwing switch` preview lists the commit subjects and agent sessions that search reads from Git and the activity log, under a divider that separates them from the manifest.
- **env:** `env adopt --branch` and `--pr <number>` accept `--repo <name|path>`, and a failed branch adoption names the repository taken from the current directory. `env adopt` links pull requests opened from the adopted branch and the ticket its name leads with.
- **env:** `env set` inside an environment accepts `--current` and `--offline` while adding links, and its creation-only error names the flags to drop. A bare `--pr` number becomes a GitHub URL for the current repository or the environment's only GitHub repository. `env refresh` links a ticket named by a branch when a configured tracker or lookup confirms it.
- **env:** Record ticket and pull-request titles when they are linked. Ticket titles come from a tracker's `show` command, Linear's API for `kind: linear` trackers when `LINEAR_API_KEY` is set, or bitwing; pull-request titles come from `gh`. `env refresh` fills missing titles and links pull requests opened from attached branches, and `env links --refresh [--all]` refetches titles. `env links` output includes titles.
- **cli:** `xwing switch` searches ticket and pull-request titles and recent commit subjects on each branch, and shows the first title for an unnamed environment.
- **env:** Record which AI agent session works in an environment. Events carry an optional `agent` (`harness` and `session`) detected from `CLAUDE_CODE_SESSION_ID`, `CODEX_THREAD_ID`, or `AI_AGENT`, and an agent's first command inside an environment appends one `agent.session` event. `xwing env activity` shows the agent on each event, and `xwing env context` adds `agent_sessions` to its JSON and lists them with a `claude --resume` or `codex resume` hint. The dashboard server drops agent identity so browser actions are not attributed to the agent that started it.
- **cli:** Fix `xwing switch` picker filtering, which matched nothing once a query was typed. Xwing now ranks picker rows itself on each keystroke, and queries search the handle, status, notes, pull requests, repository base branches, references, and pending repositories in addition to names, tickets, sources, and branches. Every term must match; exact values rank first. The dashboard search covers the same fields.
- **cli:** Detect an interactive terminal with a tty check instead of a character-device test, so a command reading from `/dev/null` fails with its guidance message rather than printing a prompt and consuming stdin. Affects the unknown-tracker prompt, the join-or-create picker, update confirmation, and default output-format detection.
- **dashboard:** Show labeled Created and Last activity dates on active and archived environment cards and details, with exact UTC timestamps and relative ages. Last activity uses the latest recorded environment update or entry.

- **lifecycle:** Add separate Stop apps, Archive, and Delete permanently choices, including deletion from archives. `env delete` previews changes, requires immutable-ID confirmation, and preserves source repositories, branches, app logs, and candidate runtime data. Explicit discard applies to member worktrees; ownership and reference guards remain enforced.

- **archive:** Restore completed worktree and metadata moves when archival fails before its manifest is committed. Failed rollback records retained paths; committed archives report their location and preserve unknown active-root data if cleanup fails.

- **dashboard:** Add Close/Reopen controls, multi-select repository and state filters, branch/ticket/age filters, removable chips, saved URL state, and five ordering options. `env close` stops owned apps and candidate services, retires launchers, and archives work while retaining modified files and runtime data.

- **ui:** Add a lime-accented dashboard with dark and light themes for environment health, repositories, app URLs and logs, and candidate tools. Browser actions create and manage environments, attach repositories, start and stop declared commands, and install or remove candidates through the CLI.
- **cli:** Add `serve start`, `stop`, `restart`, `status`, `logs`, and foreground `run`. The loopback dashboard reports process ownership, readiness, and build identity. Managed lifecycle requires Linux.

- **Workflow (Breaking):** Replace `links.tickets` with tracker definitions and owner rules. Ticket adoption discovers remote branches; repository attachment uses owner branch patterns, and landing honors delivery policy. See [migration guidance](docs/migrations/tracker-owner-config.md).
- **env:** (Breaking) `env set` includes detached references for configured repositories by default. `--references none` or a comma-separated alias list controls selection. Attachment promotes references in place, refresh advances clean references, and cleanup preserves local reference work. See [migration](docs/migrations/reference-worktrees.md).

- **cli:** Accept `--output` wherever `-o` is accepted, in both the separated and the `=` form, resolved by the same parser that rejects an unknown mode. `env set` now validates its output mode before it changes anything.
- **env:** `env land` ends a ticket-backed landing by naming the ticket, its
  current status and the command to close it, and says when the status could
  not be read; the JSON result carries `ticket` and `ticket_status`. Landing
  merges code; closing the ticket stays a separate decision.

- **env:** `env land` ends a ticket-backed landing by naming the ticket, its
  current status and the command to close it, and says when the status could
  not be read; the JSON result carries `ticket` and `ticket_status`. Landing
  merges code; closing the ticket stays a separate decision.

- **env:** `env gc --apply` deletes each reclaimed worktree's local branch when the repository's merge target already contains it, and names them in `branches_deleted`. A branch holding commits the merge target does not keeps its place.
- **env:** `env remove` deletes a removed worktree's local branch when the repository's merge target already contains it, and reports what became of each branch (`branch_fate` in JSON). A branch holding commits the merge target does not keeps its place; `--keep-branch` keeps every branch.
- **cli (Breaking):** Replace `xwing env browse` with top-level `xwing switch`: no argument opens the picker most recently used first with the current environment marked, an argument jumps to a matching environment or filters the picker, `-` returns to the environment you left, and `--repo` lands in a worktree. Shell integration records `XWING_PREVIOUS`. [Migration](docs/migrations/environment-switch.md#env-browse-to-switch).
- **env (Breaking):** Accept `--output` during creation and expose archive help; archive output is structured JSON on pipes, or its path with `--output plain`. [Migration](docs/migrations/grouped-cli.md).
- **init:** Migrate legacy generated shell-loader statements in place, preserving surrounding shell control flow.
- **cli (Breaking):** Group application commands under `app`, environment work under `env`, and profiles/shell setup under `config`; remove old spellings. [Migration](docs/migrations/grouped-cli.md).
- **app:** Declare local ports and cross-repository environment bindings; `app run` starts environment-owned applications and reuses matching active runs.
- **env:** Pretty creation output includes the environment number and checkout path.

- **candidates (Breaking):** Protect candidate execution and installer cleanup with a retained Linux owner and process handles. Fence legacy managed launchers through `xwing init`; format 2 records require a compatible manager. Candidate execution and installer hooks on macOS now refuse until protected ownership is available. [Migration](docs/migrations/candidate-process-owner.md#protected-owner-and-record-format).
- **candidate services:** Accept confirmed process exit during shutdown ownership checks instead of reporting a missing executable as uncertain ownership.
- **runs:** Start declared commands as owned detached processes with retained, searchable logs; inspect and stop runs through `xwing runs`. Active runs protect their environments from cleanup. Failed starts leave other runs manageable.
- **commands:** Ignore ancestor state directories when detecting an environment so commands work in ordinary main checkouts beneath the Xwing home.
- **candidate services (Breaking):** Use `serve start|stop|restart|status|logs` for Sparkwing candidates. Start preserves running processes/options; receipts report readiness and artifact comparison, and read-only routes avoid runtime creation. See [migration](docs/migrations/candidate-service-lifecycle.md#serve-lifecycle).

- **development:** Declare Xwing application commands and gate-verified landing policy for this repository.
- **update (Breaking):** Move the read-only comparison to `update --check` with common status/exit codes. Version reports include local source context; actual updates emit structured before/after receipts. Remove `version --check`. See [migration](docs/migrations/update-check.md).

- **docs:** Describe `xwing docs --web` as serving the pages on localhost and printing the URL, in root help, the completion scripts, the docs index footer and the overview page. Extend the honesty gate to the printed help and the `main` package comment, check each help `Commands:` block against the dispatch it documents in both directions, and pin the `--web` description across every surface a reader reaches.

- **env:** Refuse worktrees on the repository default branch so it remains available in the source checkout; use it as a base for a task branch instead.

- **dashboards:** Enable candidate Sparkwing dashboards on loopback with owned startup, status, and shutdown plus private runtime state.
- **landing:** Verify from committed source policy before fast-forwarding and optional push, then archive fully landed environments with configurable retention and conservative worktree cleanup that preserves receipts and runtime data.
- **commands:** Declare repository argv commands in `.xwing-env.yaml`, discover them with `xwing commands`, and run install/build/test/run or explicit custom commands with project profiles and literal argument forwarding.
- **cli:** Environment entry and context advertise declared candidate installers
  before installation, with bounded actions and safe configuration warnings.
  Plain entry stdout remains a single path; discovery never runs install hooks.
- **project config (Breaking):** Read human project declarations from `.xwing-env.yaml` with strict YAML validation. Existing `.xwing-env.json` files must be converted and removed. CLI JSON output and internal state formats are unchanged. See [migration](docs/migrations/project-manifest-yaml.md).
- **gate:** Run cheap validation in a one-core preflight before admitting broad verification, preserving every existing check.
- **tools:** Build session candidates through repository-owned `.xwing-env.json` install hooks, publish namespaced launchers with source provenance, and inspect private runtime paths without changing stable pins. Failed builds retain the previous generation; candidate removal retains runtime data. Launchers retain a verified manager snapshot so temporary Xwing builds remain usable. Candidate invocations preserve the caller's project directory and relative arguments.
- **doctor:** Report `source.core-worktree` when a repository's config sets `core.worktree`, which makes the primary checkout resolve somewhere else.
- **cli:** `adopt`, `set`, `doctor`, `health`, `context`, `links` and the environment finder read the repository named on the command line, taking their git environment from one constructor that drops the repository-binding `GIT_*` variables.
- **info:** `binary` names the executable answering the call rather than the `go install` destination. A new `installed` field names the xwing this machine resolves as installed, and the human rendering shows it only when it is a second build. `next_steps` leads with `xwing init` on a machine with no home and omits it once there is one.
- **env:** Reuse npm's configured download cache, including project and environment overrides, without reinstalling healthy dependencies when the cache path changes.
- **env:** Apply configured copy includes and exclusions to `env add` and `env create --repo`, including `.envrc`, while preserving existing destination files.
- **update:** Rebuild a dirty executing binary or dirty source even when the commit matches; only clean matching builds skip installation.
- **build:** Native builds and updates stamp exact linked-worktree identity; ignored generated editor rules no longer mark clean source dirty.
- **version (Breaking):** Report structured executing-build identity and add read-only `version --check` against the local update checkout. Text callers must use `--output plain`; see [migration](docs/migrations/version-output.md).

- **Tools:** Prevent concurrent installs from colliding while promoting a tool revision.

- **Project config:** Reject readonly shell assignments before changing exports, resolve commands from the selected PATH, preserve output bytes across events, and terminate child groups on cancellation.
- **Project config:** Render project environment help in the selected output mode and reject malformed output options before returning help.
- **Project config (Breaking):** Move project environment ownership to `xwing config env`, with Bash/zsh loading, read-only inspection, literal profile resolution and machine-local storage. Remove `bitwing config env` without a shim. See [migration](docs/migrations/project-env-xwing.md).


### Changed

- **cli (Breaking):** list-shaped `-o json` output is NDJSON -- one complete,
  independently parseable object per line, with no enclosing array. `xwing
  recent -o json` was 171518 bytes on a single line across 278 environments,
  so the only sizing tool a caller has could not cut it: `head` on a
  single-line array yields a fragment that parses as nothing. `env list`
  (33990 bytes), `env find`, `activity`, `handoff list`, `links`, `tool list`
  and `docs` were the same shape. Migration is mechanical -- decode a line at a
  time, drop the `[0]` indexing -- and no field was renamed. An empty listing
  is empty output rather than `[]`. Single-value verbs (`show`, `current`,
  `health`, `context`, `info`, `handoff show`, `profile show`) are unchanged,
  as are `-o human` and `-o plain`.
- **cli (Breaking):** `xwing docs -o json` is an index. Each record carries
  `slug`, `title`, and `blurb`; `body` is gone from the listing, which drops it
  from 28890 bytes to 1841. Those three fields are exactly what the pretty
  listing has always printed -- the pretty renderer is the specification, and
  the JSON path no longer re-decides it and decides "everything". Read a page
  in full with `xwing docs <slug>`, unchanged in every mode.
- **internal:** Source comments trimmed to contracts and non-obvious why. No
  behavior, flag, path, or output change.
- **lint:** pre-commit now enforces the comment policy over `cmd`, `internal`,
  and `.sparkwing`; surviving why-comments carry `// safety:` or `// hack:`
  tags. No behavior, flag, path, or output change.
- **cli:** The stale-binary notice prints at most once an hour per source
  checkout instead of on every invocation. A stamp file under the Xwing home
  records the last print and is read before any git call, so a suppressed
  notice costs nothing and an unwritable home only means the notice repeats.
  `xwing info` still reports staleness on every call. Command output now uses
  plain hyphens where it used em dashes.
- **env:** `xwing env add --help` documents every flag it accepts. `--session`,
  `--repo`, `--branch` and `--base` were parsed but only named in the usage
  line, so a reader could not tell that `--base` takes a local branch, a remote
  branch, or a commit, or that `--branch` defaults to the session name. A
  second repository joining a group session forks from the group branch by
  passing `--base`. Parsing and defaults are unchanged.

### Fixed

- **tool:** the Sparkwing candidate launcher no longer adds `--sw-local-only` to
  `sparkwing run`. Sparkwing retired that flag, so every candidate run failed
  as an unknown runner flag.
- **env:** `xwing env remove` no longer gets stuck on a checkout whose source
  repository was deleted or moved. Git cannot open such an orphan, so both the
  single-worktree and `--session` forms failed with a raw `git rev-parse` error
  before removing anything, and `prune` refused because the directory still
  existed. They now refuse by naming the missing source and pointing at
  `--force`, which deletes the orphaned directory outright since there is
  nothing left in git to unregister. The single-worktree form also stops
  reporting `..` as the repo of a checkout that lives under `~/.xwing/envs`.
- **init:** `xwing init` recognises any uncommented profile line that runs
  `xwing shell-init` -- a bare eval, or the command passed to a loader helper
  such as `_load_cached_zsh_script xwing-shell-init xwing shell-init zsh` --
  and reports `shell_action: present` instead of appending a second, unguarded
  eval. A profile that loads the integration behind a `command -v xwing` guard
  now stays byte-identical. Commented-out lines still do not count, so a
  profile with only a disabled eval gets the append. The `XWING_SOURCE_DIR`
  export follows the same rule.
- **cli:** `xwing activity` and `xwing handoff list` order records by the
  instant they carry, not by the timestamp string. RFC3339Nano trims trailing
  zeros, so `.6Z` sorted after `.677178Z` and an older record could lead a
  newest-first listing. Records sharing an instant keep a stable order.

### Added

- **env:** `xwing env remove` and `xwing env prune` accept a bare environment
  number (`498` or `#498`), the `<number>` in `~/.xwing/envs/<number>`. It
  resolves to that session's single worktree; a session holding several
  worktrees, or none, is refused with the paths or the `--session` form to use
  instead. Before this, `xwing env remove 498` looked for
  `~/.xwing/worktrees/498` and failed with "no environment at" even though
  `--session 498` already understood the number. `env list -o json` now carries
  that number as a `number` field (absent for older environments retained in
  place) so a caller never has to parse it out of the path.
- **env:** `xwing env gc` retires sessions whose work is finished. A session is
  reclaimable when every worktree it holds is clean and either every branch is
  already contained in its repository's default branch, or -- when `bitwing` is
  installed -- its ticket is done or canceled; an absent or failing tracker
  answers "unknown", which never reclaims anything. Merge is judged against the
  refs the last freshness refresh left behind, so a scan makes no network call
  (`--fetch` refreshes them first). It lists and changes nothing until
  `--apply`, which removes each clean worktree and archives the manifest under
  `~/.xwing/archives/<id>`; a dirty worktree is refused, never forced.
  `--grace` (default 24h) protects a session used more recently than that.
  `-o json` leads with a one-line summary, then one session per line. `xwing
  info` gains a `reclaimable` count, derived from manifests without running
  git, so four hundred dead sessions are visible before they dominate every
  discovery command.

- **dependencies:** `xwing env add` and `xwing doctor` name an npm package root
  the config does not cover. The scan is bounded in depth, skips `node_modules`
  and dot directories, and stops at a declared root. `env add` prints the
  `config.yaml` stanza to paste on stderr and `doctor` reports
  `dependencies.unconfigured`. Neither writes the config or changes an exit
  status, so the first npm-backed check in a new session no longer fails on a
  missing dependency tree without saying what to add.

- **cli:** `xwing profile list` takes `-o`, which it had no machine-readable
  mode for at all. JSON is one profile per line carrying `name` and
  `repositories` -- the two columns the table has always printed.

- **dependencies:** Repository aliases may declare nested npm package roots.
  Xwing now creates real per-worktree installs backed by a shared npm content
  cache, validates them against the lockfile and Node/npm identity, and exposes
  actionable missing or stale state through status and doctor. Dependency setup
  is best-effort during create, add, enter, and exec, so a missing toolchain or
  failed registry request leaves a usable Git environment with an explicit
  `dependency_warnings` result instead of a nonzero incomplete-session verdict.

- **handoff:** Added a private exchange directory to every session and the
  provider-neutral `xwing handoff` commands for immutable envelopes,
  attachments, acceptance/rejection receipts, and superseding handoffs.

- **adopt:** Added `xwing adopt <branch>` and `xwing adopt --pr <number|url>`
  to bring existing branches and GitHub pull requests into numbered
  environments, with safe jump, takeover, and `-cp` conflict choices.

- **observability:** Added `.xwing-state/` generated state, append-only
  lifecycle events, `activity`, compact `health`, read-only `doctor`, and a
  bounded `context` projection for agents and scripts.

- **branches:** Added `xwing branch rename` to safely rename a session
  worktree's local branch and update its manifest without touching remotes.

- **links:** Added `xwing links` to resolve environment tickets and pull
  requests through explicit URLs, configurable ticket templates, and GitHub
  references, with pretty/plain/JSON output plus guarded open and copy actions.

- **session ergonomics:** Added mutable environment names, scriptable
  `xwing current` output, `profile create --from-current`, and agent-mode
  metadata. Profiles can carry opt-in enter, refresh, and archive hooks.
- **finder actions:** Finder previews now call out actionable repository health
  and bind keys for editing, refreshing, archiving, and copying the root path.

- **finder:** Environments now have stable sequential human handles (`#001`),
  accepted by `find`, `show`, and `enter`. Finder rows use labeled, deduplicated
  metadata plus created/last-used columns, hide generated branches and opaque
  IDs, and provide a structured preview with exact details. Relative time is
  the default; `finder.time_format: absolute` switches row columns to dates.

- **workspace:** New work environments now use their stable sequential number
  at `~/.xwing/envs/<number>`, while keeping the opaque immutable ID inside the
  manifest. Immutable internal lookups and no-ticket `set` calls avoid repeated
  full catalog scans, making metadata-only creation nearly instant.

- **workspace:** Added opaque work environments under `~/.xwing/envs/<number>`
  with human-editable `.xwing` YAML manifests. The top-level `set`, `show`,
  `find`, `recent`, `refresh`, `edit`, `add`, and `enter` commands provide a
  searchable multi-repository workflow alongside the composable `env`
  command group. JSON and explicit `--new`/`--join` modes
  keep creation deterministic for agents.
- **profiles:** `~/.xwing/config.yaml` can name local repositories and reusable
  profiles with repository membership, freshness, and copy rules. Profile
  creation preserves successful worktrees, records failed members as pending,
  warns with a nonzero exit, and lets `xwing refresh` resume setup.
- **copy:** `xwing cp` safely copies configured or explicit local artifacts
  from primary checkouts, with dry-run, no-clobber defaults, accumulated
  exclusions, and non-overridable protection for `.git` and `.xwing`.
- **archive:** `xwing archive` and `restore` preserve inactive environments and
  their Git worktrees under `~/.xwing/archives`; `find --all` includes them.

- **env:** `xwing env prune <path-or-id>` reclaims the record of a worktree
  whose checkout is already gone: it forgets the repository in the session
  manifest that still lists it and prunes the source repository's worktree
  registration. It is the retry half of `env remove`. A removal interrupted
  between deleting the checkout and updating the manifest leaves a session
  describing a repository nothing can enter, and `remove` refuses that state
  ("no environment at <path>") because there is genuinely nothing left to
  remove -- so retrying `remove` could never finish the job. Prune is idempotent:
  a path no session records succeeds and reports `pruned: false`, so a caller
  retrying after a crash never has to know whether it was the one that cleaned
  up. A checkout that still exists is refused, because forgetting a live
   worktree would strand it -- present on disk, invisible to discovery, and
   holding its branch.

- **env:** Stopping xwing now stops the git work xwing started. Interrupt and
  termination signals cancel every git child, so a caller that stops a session
  removal does not leave a `git worktree remove` deleting files behind it. A
  git call whose output pipes are held open by something that outlived it now
  fails after a bounded wait instead of hanging forever. The git children stay
  in xwing's own process group on purpose: an orchestrator that must guarantee
  quiescence kills that group, and a child in a group of its own would escape
  it. Nothing changes for an ordinary run, and a library caller that binds no
  cancellation behaves exactly as before.

- **env:** `xwing env remove --session <id|name|ticket>` removes a whole
  session: every repository worktree it holds, its manifest, and its directory.
  The path form can only name a worktree, so a session created before a failed
  first `add` had no path to name and could never be reclaimed. The session form
  refuses the whole session, removing nothing, when any worktree is dirty. It
  also unregisters worktrees the session holds in git but never recorded, so a
  process that died mid-`add` cannot leave a branch checked out forever.

- **env:** Adding a repository to a session is now all-or-nothing. A failure
  after git created the worktree but before the session recorded it -- wiring,
  refresh, or the manifest write -- removes that worktree and frees its branch
  instead of leaving a checkout the session does not know about.

- **env:** Session JSON now includes Xwing's authoritative environment path,
  so coordinators can honor custom `XWING_HOME` roots without reconstructing
  Xwing's private disk layout.

- **env:** Environments now have immutable session identities independent of
  repositories. Named and ticket-associated sessions can start empty, contain
  several repository worktrees, and be discovered from any contained checkout.
  New branches fetch and fork from the remote default tip, while visible
  `off`, `fetch`, `rebase`, and `stash-rebase` policies control ongoing
  freshness and protect dirty or published branches by default. Existing
  repo-and-branch environments migrate in place with their state, caches, and
  tool pins intact.

- **agent discovery:** `info --for-agent` remains compatible while emitting
  current, one-wake context; structured `info` includes `capability_epoch`.

- **tool:** `xwing tool` keeps every installed revision of a tool side by side
  at `<store>/<tool>/revs/<commit>/<tool>`, with a `<tool>/current` symlink a
  release moves instead of a binary a release overwrites. `xwing tool install`
  builds a commit into the store and flips the pointer, `xwing tool list` shows
  what is there and what holds it, and `xwing tool gc` reclaims revisions
  nothing references. The store is at `$XWING_TOOLSTORE`, default
  `~/.xwing/toolstore`; nothing here writes to `$GOBIN`, so the binaries on
  PATH are untouched.
- **env:** `xwing env create --pin` records the store's current revision of
  every tool for the new environment and writes a shim directory beside its
  state dir. Put that directory ahead of `~/.go/bin` on PATH and the
  environment resolves those revisions for its whole life, so a release cannot
  swap a tool under work already in progress. A pin always resolves the
  released `current` pointer, never the environment's own build. `xwing tool
  pin` retrofits an existing environment and `xwing tool resolve` reports what
  one will actually run. Opt-in: an environment created without `--pin`
  behaves exactly as before.
- **cli:** `xwing docs` reads the documentation compiled into the binary, so it
  describes the build you are running. `xwing docs` lists the pages,
  `xwing docs <slug>` prints one, `-o json` emits the set for other tools, and
  `xwing docs --web` serves them over HTTP on an ephemeral 127.0.0.1 port until
  interrupted — a browsable surface with no daemon to manage.

### Changed

- **env:** Xwing no longer creates out-of-root `node_modules` symlinks, which
  Turbopack rejects. Existing unconfigured links are left untouched. To migrate,
  declare the package root under the repository's `dependencies` and refresh so
  Xwing safely unlinks only the old entry and creates a real worktree-local
  install, or remove and manage that dependency tree yourself.

- **guidance:** Xwing now describes environments as an optional, human-led
  choice for isolated, resumable, ticket-backed, group-backed, ticketless, and
  multi-repository work. Discovery explicitly leaves checkout, checks, review,
  merge, and release decisions with the collaborating lead agent.

- **env:** Session and fetch locks now record their owning process and unique
  acquisition token. A slow live refresh can no longer be mistaken for an
  abandoned lock after five minutes on Darwin, Linux, or Windows, crashed
  owners remain recoverable, and an old release callback cannot remove a
  replacement holder's lock. Stale ownerless locks from an older Xwing release
  fail closed with recovery guidance because their owner cannot be proven
  dead. `env find` now enforces its documented `--repo` requirement, and
  `env migrate --help` returns normal command help.

- **cli:** (Breaking) `-o` now names the wing-family canon `pretty|json|plain`,
  and an unrecognised value is rejected at parse time with an error listing the
  three valid ones. Before, `-o bogus` was accepted and rendered as though
  nothing had been asked for, so a typo silently produced the wrong shape. An
  explicit `-o ""` is rejected too, so `-o "$FMT"` with `FMT` unset fails
  instead of quietly switching shape with the audience; omitting `-o` still
  detects it. `-o human` keeps working as an undocumented alias for `pretty`;
  it appears in no help text. See
  [docs/migrations/output-mode-canon.md](docs/migrations/output-mode-canon.md).

### Fixed

- **cli:** `xwing adopt` now changes the calling shell's directory to the
  environment it created or jumped to, like `set`, `find`, `recent`, and
  `enter` already did — the zsh integration from `xwing shell-init` did not
  intercept it, so the environment was built correctly but never entered.
  Because that integration captures stdout to feed `cd`, `-o plain` now writes
  the environment summary to stderr; stdout is still the single path line
  scripts parse.

- **env:** `xwing env find --repo` no longer requires permission to create the
  global session-index lock. Repository discovery prefers a validated cache and
  falls back to a bounded, read-only manifest scan in restricted agent
  sandboxes while continuing to report corrupt or unreadable metadata.

- **env:** A repository that could not be set up is now recorded in the pending
  ledger as an absolute path, resolved where the environment was created, so a
  configured relative alias path or a bare repository name keeps its meaning.
  `xwing refresh` retries only that path (or a configured alias), which stops a
  refresh run from another directory silently adopting an unrelated same-named
  repository and reporting the environment ready. An explicit `xwing refresh`
  or `xwing env refresh` now exits nonzero while any member is still pending,
  keeping usable worktrees in place; best-effort dependency setup still exits
  zero with `dependency_warnings`.

- **discovery:** Root help, `xwing env` help, embedded documentation, and the
  README now consistently name `~/.xwing/envs/<number>` as the canonical
  current session path. The active `xwing env` command group is described as a
  composable session surface rather than a legacy-only compatibility layer;
  older opaque-session and worktree layouts remain readable in place.

- **info:** `xwing info`, including `-o json`, now reads modern sessions and
  legacy worktrees without invoking in-place migration or acquiring a state
  lock. Legacy inventory remains counted, while `xwing env migrate` and
  management commands retain the existing explicit compatibility behavior.

- **init:** `xwing init` now reports whether zsh navigation was installed and
  prints the exact activation command when the current shell still needs to
  load it. Workspace creation also warns when it can only print the new root
  because the parent-shell integration is not active, preventing a successful
  `set` from looking as though it changed directories when it could not.

- **env:** removing a worktree now reports a partial-deletion error if its
  session manifest cannot be updated, instead of claiming success while stale
  repository membership remains visible.

- **cli:** `xwing docs --web` no longer silently drops a page slug or an
  explicit `-o`. `xwing docs overview --web` used to serve the index and
  ignore the slug, and `xwing docs --web -o json` used to ignore the format;
  both now exit non-zero with an error naming what conflicts. A piped
  `xwing docs --web` still serves, because only a `-o` you wrote is a
  contradiction.
- **docs:** a bullet wrapped onto a second source line renders as one list
  item. The continuation line read as a paragraph, so the rendered page split
  the bullet in two and nested a `<p>` inside the `<ul>` — visible on the
  Environments page's list of wired artifacts.
- **docs:** a link target that resolves offsite is no longer rendered as an
  anchor. `//host` passed the site-local check and then resolved offsite in the
  browser, and so did every other spelling of the same authority: `/\host`,
  `/\/host`, and either of those written with a leading space or an embedded
  tab. The check now judges the target a browser will resolve rather than the
  characters it was written with, which is what the renderer's own contract
  claimed all along.

- **docs:** the README no longer presents the unimplemented runtime verbs and
  the secrets workflow as shipped behavior. Its design sections are bracketed
  by `<!-- design:begin -->` / `<!-- design:end -->`, and a test now fails the
  build when any documentation page outside the roadmap — or any part of the
  README outside those markers — names a command the binary does not dispatch.

- **update:** `xwing update` (and the staleness nudge behind every command)
  now runs git against the checkout it was pointed at even when xwing is
  invoked from inside a git hook: the repository-binding `GIT_*` variables a
  hook exports (`GIT_DIR`, `GIT_INDEX_FILE`, ...) are scrubbed before spawning
  git or `go install`, instead of silently redirecting them to the hook's own
  repository.
- **build:** restored `bin/check-changelog.sh`, `bin/check-surface.sh`, and
  `bin/gen-surface.sh`, and stopped `.gitignore` from swallowing them. The
  versioning gates were wired into the pre-commit gate and documented in
  VERSIONING.md, but `/bin/` was ignored as build output, so the scripts could
  never be committed: `sparkwing run gate` failed at its `changelog` step with
  `exit 127` and the five steps after it never ran, while their tests skipped
  silently. The ignore now covers `bin/`'s contents (`/bin/*`) with `!/bin/*.sh`
  re-including the scripts, since git cannot re-include a file whose parent
  directory is excluded.
- **update:** the breaking-change readout only counts `(Breaking)` on a
  CHANGELOG list item. Prose or fenced code under `[Unreleased]` that merely
  names the marker no longer reads as a breaking entry.
- **build:** the changelog gate now also sees untracked files, so a brand-new
  file on a covered surface requires its entry immediately instead of slipping
  through until it is `git add`ed. The surface gate's `(Breaking)` check is
  bullet-anchored for the same reason.

### Added

- **cli:** `xwing info` orients a stranger in one command: the installed build
  (and whether it is stale against `$XWING_SOURCE_DIR`), the xwing home with
  its `worktrees/` and `state/` roots, the environment count, and next steps.
  `-o json` emits the bare object for scripts; `xwing info --for-agent` prints
  a paste-ready CLAUDE.md snippet carrying the implemented command list, the
  `XWING_*` environment contract, the
  `~/.xwing/worktrees/<repo>/<branch>` path contract, and the build/test loop.
- **release:** Versioning policy for xwing. [VERSIONING.md](VERSIONING.md)
  defines the covered surfaces (CLI flags/subcommands and the `XWING_*`
  environment contract — xwing has no JSON config file) and what counts as a
  breaking change on each; this CHANGELOG and [docs/migrations/](docs/migrations/)
  are the human-readable detail. A `bin/check-changelog.sh` gate, wired into the
  pre-commit gate, fails a commit that touches a covered surface without adding
  an `[Unreleased]` entry.
- **release:** Surface-snapshot gate. A deterministic snapshot of the covered
  surface — the top-level command list plus the `XWING_*` environment variables
  the binary reads (AST-scanned from source) — is committed under
  [.apisnapshot/](.apisnapshot/) and regenerated with `bash bin/gen-surface.sh`.
  `bin/check-surface.sh` (wired into the pre-commit gate) fails a commit that
  changes the surface without regenerating the snapshot, that changes it without
  a CHANGELOG entry, or that structurally breaks it (a command or environment
  variable removed/renamed) without a `(Breaking)` marker and a
  `docs/migrations/` section. It catches structural breaks an unmarked commit
  would otherwise sneak past the commit-message gate.
- **cli:** `xwing update` reads the commit range between the installed binary
  and the target checkout, classifies each commit (feature / fix / breaking),
  and gates a breaking change behind a `[y/N]` prompt before installing. New
  flags: `--to <commit>` installs a specific commit (may go backward), `--yes`
  proceeds without the prompt, `--pull` fast-forwards the checkout first. A
  breaking update refuses to apply unattended (no TTY, no `--yes`). The old →
  new version is reported after installing. `update` defaults to
  `$XWING_SOURCE_DIR` (else `~/code/xwing`); `--dir <repo>` overrides.

### Changed

- **update:** `xwing update --to <commit>` builds the target revision in a
  throwaway detached `git worktree` instead of moving the source checkout to a
  detached HEAD. The checkout and its HEAD are never modified, so building an
  arbitrary rev is safe on a checkout that is shared or has local work.
- **init:** `xwing init` is unified, idempotent, and self-healing — it ensures
  the `~/.xwing` state directories exist and adds the `XWING_SOURCE_DIR` shell
  export, topping up only what is missing and never clobbering an existing
  value; `--force` rewrites the managed export from defaults.
- **update:** A staleness nudge — every command (except the ones that fix or
  report the version themselves, or run unattended) prints a one-line reminder
  to stderr when the installed binary is behind its `$XWING_SOURCE_DIR`
  checkout.
- **env:** `xwing env create` provisions an isolated per-environment state
  directory under `~/.xwing/state/<repo>/<branch>` alongside the worktree, so
  parallel environments cannot corrupt shared operator state.

### Added (earlier)

- **env:** `xwing env` creates and manages git-worktree development
  environments (`create` / `list` / `remove`) under `~/.xwing/worktrees`, wiring
  in the gitignored dev artifacts (node_modules, `.env` files) a fresh checkout
  lacks so the environment is immediately runnable.
