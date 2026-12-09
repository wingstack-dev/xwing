# Pinned tools

A stable tool installation can change when it is rebuilt. Pins retain a selected
commit for an environment. Session candidates separately build work in progress
and run it with private product state.

The tool store fixes that by never overwriting anything. Each build goes to its
own directory, named for the commit it was built from, and a `current` symlink
says which one a new environment should take. A release moves the symlink. An
environment that already recorded a revision keeps resolving that revision for
the rest of its life.

```
<store>/<tool>/revs/<commit>/<tool>   the binary
<store>/<tool>/revs/<commit>/refs/    one file per environment holding it
<store>/<tool>/current                symlink to revs/<commit>
```

The store is `$XWING_TOOLSTORE`, default `~/.xwing/toolstore`. The commit is the
identity every wing tool already reports from `version`, so there is no second
version number to keep straight.

## Releasing into the store

```
xwing tool install --repo <path-or-name> [--rev <ref>] [--tool <name>] [--no-promote]
xwing tool list [--tool <name>]
```

`install` builds `./cmd/<tool>` from the checkout by redirecting `GOBIN` at the
tool's own `go install`, so there is one build path and not two. It writes the
revision, then moves `current`. Nothing is written to `~/.go/bin`.

Two things it refuses:

- A checkout with uncommitted changes. A build from a modified tree has no
  commit to file it under, so it cannot be a revision at all.
- A build whose recorded commit is not the one asked for, or that carries no
  commit at all. That happens when VCS stamping is suppressed — a stray
  `GIT_DIR` from a hook is the usual cause — and it would otherwise file
  arbitrary code under a name no commit describes.

## Pinning an environment

```
xwing env create --name <name> --repo <path-or-name> --branch <branch> --pin
xwing tool pin --env <worktree-path>
xwing tool resolve --env <worktree-path> <tool>
```

Pinning records each tool's current revision in `pins.json` beside the
environment's state directory and writes a `bin/` of shims that resolve exactly
those revisions. Put that directory ahead of `~/.go/bin` on PATH for work in
that environment; `pin` prints the export line. Nothing is written inside the
checkout, so the worktree never goes dirty.

A pin resolves the stable `current` pointer. Use the session candidate commands
below to exercise work in progress. Ordinary tools remain available for reporting.

## When a pinned revision is gone

The shim refuses and exits 78. It does not fall back to `current`.

Falling back would hand the environment the exact substitution the pin exists to
prevent, at the moment nobody is watching for it. A warning is not a defense
either — stdout is what gets read, and a long session scrolls. So the refusal is
the behavior, and the message names the revision, the path it looked for, and
the two ways out: rebuild the revision, or run another build by its absolute
path deliberately.

## Reclaiming space

```
xwing tool gc [--grace <duration>]
```

A revision `current` resolves, or that any live environment pins, is never
deleted. A reference whose worktree no longer exists is dropped first, which is
what keeps the store from growing forever as environments come and go.

Deletion takes two passes. The first marks an unreferenced revision with the
time it was seen; a later one deletes it only if it is still unreferenced and
the mark has aged past `--grace` (default 24h). An environment that pins the
revision in between clears the mark. That is why the window where a new pin
could race a delete does not exist — the alternative, a single sweep that
decides and deletes, would eventually delete a revision an environment took a
pin on a moment earlier.

Clean linked checkouts and requested revisions other than HEAD build in a temporary
local clone. The store verifies Go VCS metadata without executing the candidate,
then removes the temporary clone. Dirty checkouts remain ineligible.


## Repository install hooks

A repository declares its installer in `.xwing-env.yaml`:

```yaml
project: bitwing
tools:
  bitwing:
    install: [bash, bin/xwing-install.sh]
    runtime: bitwing
```

Xwing executes this argv in the attached source worktree, without an implicit
shell. The hook must write one regular executable at `XWING_TOOL_DEST` and exit
successfully. Symlinked, hard-linked and non-executable artifacts are rejected.
The hook owns native assets and build metadata. It must regenerate ignored
build outputs from source, and must not invoke global installation or services.

| Hook variable | Value |
|---|---|
| `XWING_TOOL_SOURCE` | Absolute attached worktree path |
| `XWING_TOOL_DEST` | Absolute private staging executable path |
| `XWING_TOOL_NAME` | Declared tool name |
| `XWING_SESSION_ID` | Immutable environment identity |
| `XWING_SESSION_NUMBER` | Human-facing environment number |
| `XWING_SESSION_ROOT` | Absolute environment root |
| `GOBIN` | Parent directory of `XWING_TOOL_DEST`, so conventional `go install` places the tool correctly |

Install hooks are trusted repository code and share the host filesystem,
network, build caches and credentials available to the build process. This
contract provides output placement and runtime separation, not a build sandbox.

```sh
xwing tool install --session 7 --repo bitwing
xwing tool list --session 7
xwing tool resolve --session 7 bitwing
x-bitwing-7 version
xwing tool run --session 7 --tool bitwing -- version
```

Run `xwing tool install --session 7 --repo bitwing` directly, outside
`xwing env exec --scratch`. The installer owns its staging directory and process
cleanup. Nested installation conflicts with the environment lock held by exec.
Install hooks inherit ambient temporary-file settings.

Select `--tool` when a repository declares several installers. Any language can
provide the argv hook, including a script or `make install` target that honors
`XWING_TOOL_DEST`. Omitting runtime selects `build-only`: install, list and resolve
work, while execution refuses with an unconfigured-runtime explanation. An
unknown named runtime fails before the hook runs. Bitwing and Sparkwing provide
the initial runnable profiles; another tool needs its own tested runtime contract.
Shell completion and `xwing env context --session 7` expose candidate discovery.
Environment entry and context also read declared installers before a candidate
exists. Entry keeps plain stdout as one navigation path and sends hints to
stderr; no installer runs during discovery. JSON `env enter` and `context` reports add
`candidate_tools`: up to ten declarations within an 8 KiB metadata budget, with
install and inspect actions,
after-install launchers for supported runtime profiles, and explicit omitted
counts. Build-only declarations offer install and inspection. Unsupported
runtime declarations offer an explanation and manifest inspection instead.
Invalid declarations produce bounded warnings without echoing parser values;
use the reported inspection command for detailed configuration errors.
Plain `resolve` prints the safe launcher, while JSON includes the immutable
binary path, provenance and runtime description. Run the launcher for isolation.

Candidates live under `$XWING_HOME/candidates/<immutable-id>/<tool>`. Launchers
live in `~/.local/bin` as `x-<tool>-<number>`; that directory must be on PATH.
Each launcher binds the immutable session ID, so renaming an environment does
not change its target. Existing unmanaged launcher paths are never overwritten.
Launchers bind a verified manager image under `candidates/.managers/<hash>`, so
installing through a temporary or worktree Xwing binary keeps working after that
original executable disappears. Identical images share one snapshot. Linux copies
the running image through `/proc/self/exe`; other platforms copy a stable open
file descriptor and reject changes during copying. On those platforms, a binary
replaced before it is opened may differ from the already-running process.
Manager snapshots are retained with candidate history.
Protected candidate installation and execution require Linux. This includes
installer hooks for build-only candidates. On macOS, inspection of existing
artifacts remains available, but protected execution refuses before spawning.
Environment management and ordinary project/stable-store builds are separate
operations. See [refreshing retained managers](#refreshing-retained-managers)
before refreshing older candidates.
Invocations preserve the caller's working directory and relative arguments.
The attached tool source identifies the build; the caller directory selects the
project to operate on, such as a pipeline in another repository.
A private child-command directory carries the selected tool's launcher. Other
products are not automatically activated as sibling candidates.

Each successful generation records HEAD, dirty state, a SHA256 digest of
tracked and untracked nonignored source bytes, and the artifact's SHA256.
Repeated installs include uncommitted changes. Source changes during a build
fail publication, preserving the previous generation. Ignored outputs, external
dependencies and ambient build settings are not captured by the source digest;
the artifact digest identifies the actual output. Unsupported source inputs,
including submodule directories, fail instead of claiming complete provenance.
`list` reports stale or missing candidates and the most recent failed attempt.
Install keeps the new generation and the one it replaced, and removes older
generations. Install retains complete hook output in the reported build log. Successful output
is a compact summary; a failed hook prints at most 20 log lines and the full log
path.

Candidate runs hold a shared session lock. Install, removal and environment
cleanup require exclusive access and fail with a busy message while a run holds
it. Sparkwing owns a matching admission daemon for a foreground invocation and
cleans it up afterward. When its candidate dashboard is running, foreground
commands reuse that dashboard's owned daemon.
Readiness uses the `state` in Sparkwing's `daemon status` service receipt.
Inspection lists the private paths and shared host resources.

Configuration, state, logs and `TMPDIR` are private to each candidate. The
Sparkwing profile preserves the caller's `DBUS_SESSION_BUS_ADDRESS` and
`XDG_RUNTIME_DIR` when set so its local runner can reach the systemd user
manager. `HOME`, `SPARKWING_HOME` and the XDG configuration, data, state and
cache homes stay private. Without a caller runtime directory, `XDG_RUNTIME_DIR`
uses the candidate's private `run` directory. The service-manager session is a
shared host resource.

The Sparkwing pipeline cache and the Playwright browser cache are content-keyed, so
every candidate links `$SPARKWING_HOME/cache/pipelines` and
`$XDG_CACHE_HOME/ms-playwright` to one copy under
`$XWING_HOME/candidates/.shared`, apart from the host user's caches. A runtime
prepared before sharing keeps its private copy until reinstall or removal
verifies the runtime idle, which replaces the copy with the link. `TMPDIR` is
scratch: reinstall and removal clear it after verifying that no owned process
remains.

## Candidate dashboard

The Sparkwing candidate supports a private dashboard:

```sh
x-sparkwing-7 serve start
x-sparkwing-7 serve status -o json
x-sparkwing-7 serve stop
```

Start selects an available loopback port and reports the URL and log path.
`--addr 127.0.0.1:4344` selects a specific local port; an occupied port fails.
Pass `--read-only` to request Sparkwing's read-only mode. A repeated start keeps
the running service, even when unhealthy or different options are requested.
Use `serve restart` for replacement; omitted options retain their running values.
Output defaults to pretty on a terminal and JSON when piped; `-o` and `--output`
override it. Lifecycle receipts share state, ownership, effective bind/endpoints,
readiness and artifact comparison. Matching executable SHA256 establishes a
match; unavailable running-artifact evidence is unknown. Plain prints the state.
Repeated start/stop succeed; stopped status exits 1, unverified ownership or
unready status exits 2. A legacy unmanaged PID is unknown, not stopped.

`serve logs` reads the last 40 records from a 1 MiB snapshot. `--limit 0` skips
history; `--follow` emits appended lines until interrupted. Lines larger than
16 KiB carry `truncated: true` in JSON or a text marker. If the snapshot cannot
supply the requested history, reduce the limit or inspect the log file. Following
retains partial lines and reports rotation; restart follow after rotation.

The local controller serves the dashboard and stays alive after the launcher exits.
It uses the immutable candidate binary, private product state and private logs.
Xwing checks the controller's PID, version and dashboard address through
`daemon status` before reporting readiness. Status reports the owned controller and URL.
Run `x-sparkwing-7 dashboard open` for a one-time sign-in link.
Dashboard address and read-only settings live in the candidate's private config.
Host service installation uses `sparkwing daemon install` outside the candidate runtime.
Each protected execution has a private Xwing owner that remains alive through
shutdown. The owner creates a private session and adopts orphaned descendants.
Cancellation uses authenticated control and Linux process handles; a recorded
numeric process group never authorizes a fallback signal. The owner gives the
payload a graceful shutdown window, then collects surviving children with
bounded forced cleanup. It preserves the payload's exit status separately.

Completion requires the owner to reap its children and acknowledge cleanup.
An empty process scan or the owner's disappearance is not an acknowledgement
of payload completion. Retirement can release a stale record as described below.
If the owner is killed externally, a child cannot be signaled, or cleanup exceeds
its bound, the operation reports incomplete/unverified cleanup and retains
recovery metadata. Do not remove that metadata to make an ownership check pass.
This is process lifecycle protection, not a host filesystem or network sandbox.
Child reaping covers local kernel descendants, including adopted orphans. It
does not cancel work submitted to an external daemon or remote host, such as a
detached container or an SSH-side job.
A separately supervised runner, such as Sparkwing's local CI runner, starts
commands outside the enclosing owner's process tree. A nested candidate command
there is refused even when it carries the enclosing owner's environment. Run
release pipelines that push through Git hooks with the published CLI in an
isolated HOME outside the candidate wrapper.

Nested protected runs remain within their enclosing owner's lifetime. A nested
persistent service cannot detach past that owner. Validated ancestor completion
can establish cleanup of an interrupted nested owner, but cannot invent a
missing payload exit status.
Global dashboards, remote profiles, detached pipeline runs and host timers remain
outside this candidate runtime.

```sh
xwing tool remove --session 7 --tool sparkwing
```

Interrupt the owning foreground command to stop active work. Reinstall and
removal stop the owned dashboard and admission daemon first. They refuse an
active foreground invocation or an unmanaged process instead of replacing it.

Remove unpublishes the launcher and candidate record. Runtime data other than
scratch and the retained build generations remain outside the removable
environment root. Stable `tool gc`
does not collect candidates. Remove published candidates before removing their
environment; inspect retained paths before any separate data cleanup.

## Refreshing retained managers

After updating Xwing, run `xwing init` to fence managed launchers that still point
to older manager images. It updates only exact managed global/private launchers
under session locks. It retains candidate artifacts, generations, runtime data
and old manager images. Busy, edited or unverified entries are reported for
follow-up instead of being overwritten or stopped.

Legacy runtimes remain marked `refresh_required`; fencing a launcher does not
turn its old process records into protected ownership. Inspect the reported
runtime, finish active work, then run the repository's existing candidate install
command to refresh it. Reinstall refuses when legacy inactivity cannot be
established. The updated CLI rejects legacy execution before preparing private
state or adding old child launchers to PATH.

Record format 2 is a hard cut: older managers cannot read the migrated record.
Manually executing a retained old manager or a copied launcher still runs old
software. The managed-launcher fence does not rewrite arbitrary user scripts.

An installer whose cleanup is unverified retains its staging directory and a
pending owner reference. It does not replace the last verified artifact.
Pending installation ownership blocks execution and retirement until cleanup
is verified; install/remove can retry the authenticated owner cleanup. A failed
first installation remains discoverable even when no candidate was published.
Use the current Xwing for recovery; an old manager may not understand a pending
first installation that never published a candidate record.

### Dead owner recovery

`xwing env gc --apply` retries retirement of inactive environments. Retirement
releases a missing owner only when its saved boot and start identity are present,
its PID has not been reused, and no recorded payload or owner-session processes
remain. An owner from an earlier kernel boot can be released without touching
processes that reuse its PID in the current boot. The retained receipt records `released` without inventing a payload exit
status. Live or reused PIDs in the same boot, unreadable process state and incomplete
identities remain blocked.
Individual retirement failures are reported by gc rather than every environment
creation.
