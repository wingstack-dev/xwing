# Dashboard

Inspect and manage local environments, application runs, and candidate tools in a browser.

## Start the server

Run `xwing serve start`, then open the URL it reports. The default address is
`127.0.0.1:7777`. Use `--addr 127.0.0.1:0` to choose a free port. The listener
accepts loopback addresses only and uses the invoking process's `XWING_HOME`.

Starting an existing server leaves it running. `xwing serve status` reports its
address, process ownership, readiness, and build identity. After rebuilding,
use `xwing serve restart` to replace the server. Restart retains the address
unless you supply another one. `xwing serve stop` stops the owned process.
Managed start and stop require Linux process handles (pidfds). Xwing verifies
the recorded boot, process birth, and executing binary before signaling the
process through its handle. An unverified live process is left running.
`xwing serve run` serves in the foreground until interrupted.

`xwing update` reports when the dashboard still runs a previous binary. Use
`xwing serve restart` to load the installed build.

Server state and logs live under `$XWING_HOME/serve`. `xwing serve logs` reads
recent server output, and `--follow` follows it. Application output lives with
each managed run and appears in the dashboard's Apps tab.

## Environments

Choose Active, Archived, or All to focus the list. Search matches the same
fields as `xwing switch`: names, numbers, tickets, pull requests, note text,
link titles, repositories, recorded branches, agent session IDs, and commit
subjects past each repository's base. Every word must match one field, and a
word can match exactly, as a word prefix, as a substring, or as letters in
order. A search lists better matches first and uses the selected sort among
equal matches. Excluding text matches recorded environment fields only. Combine
multiple repository or state selections with branch text, ticket presence, and
an updated-within window. Repository and state selections each match any
selected value. Other filters combine with them.

Filters update as you type or select values. Applied filters appear as removable
chips. Clear filters keeps the selected scope and ordering. The URL retains the
view through reload, pagination, and opening an environment. Sort by newest,
oldest, recently updated, last used, or name. Last used falls back to the update
or creation time when no entry time is recorded. Catalog state and branches
come from saved metadata. Open an environment for live repository checks.

Environment cards and details show Created and Last activity with exact UTC
timestamps and relative ages. Last activity is the latest recorded environment
update or entry, falling back to creation. It does not track file edits or
application log output, and viewing the dashboard does not update it.

Cards and the environment overview also show the next automatic lifecycle step.
An active environment shows when it archives automatically:
`maintenance.archive_after_days` (default 14) after its last activity, counting
recorded times, the newest activity-log event other than agent presence
(including a hold being registered or released), and the newest commit on each attached repository's HEAD.
An archive shows when it is
deleted automatically, `maintenance.delete_archive_after_days` (default 30) after archiving. An archive whose deletion is
blocked shows a **Cleanup blocked** badge and lists each reason, such as
uncommitted, untracked, or unpushed work. The state filter carries
`cleanup-blocked` and `due-soon`, which selects environments whose next
automatic step falls within one day (or half the configured window when it is
one day or less). Only the listed page is assessed,
because assessment reads each environment's activity log and runs Git.

**Keep active** on the environment overview records activity, the same entry
the CLI records, so automatic archiving waits its full period again.

**Clean up** beside the catalog previews `xwing env gc`: which environments
would be archived, which archives would be deleted, and which are blocked with
their reasons. Applying it runs `xwing env gc --apply` after you type `APPLY`.
Blocked environments are left unchanged, and the preview changes nothing. The
applied pass assesses the environments again, so an environment that comes due
between the preview and the apply is included.

The closing dialog offers three levels. **Stop apps** stops managed application
runs and keeps the workspace active. **Archive** stops apps and candidate
services, retires candidate launchers, and retains worktrees for reopening.
**Delete permanently** removes the worktrees and the environment record from
both active and archived lists. Archived cards offer deletion beside Reopen.

Deletion preserves original repositories, all Git branches, application logs,
and candidate runtime data outside the workspace. Its preview shows local work
and blockers. Type `DELETE` to confirm. Modified, untracked, and unsafe ignored
work blocks deletion unless you explicitly select discard. Reference work,
detached member HEADs, unknown files at the environment root, foreground
commands, and unverified ownership remain protected. Attach detached work to
a branch before deleting its worktree.

The CLI provides `xwing env delete --session <environment> --dry-run` for the
same preview. Actual deletion requires `--confirm <immutable-id>` and accepts
`--discard-work` for member worktrees. Failed operations report completed
steps and keep their record available for retry. Original repositories and
branches are kept even with discard enabled.

Archive remains available through `xwing env close --session <environment>`.
Modified and untracked work, branches, logs, and candidate runtime data remain.
Reopen restores the workspace to the active list. Rebuild candidate tools after
reopening.

Archive restores completed moves when an earlier step fails, so a locked or
missing worktree can be corrected and closure retried. If the archive has
already been committed, a cleanup error reports its location and retains any
unknown files in the old root. Failed rollback reports the retained paths.

Close preserves the normal ownership and foreground-command guards. If a step
fails, its result names the completed steps and the blocker. Resolve the blocker
and retry. Closing an archived environment succeeds without changing it.

Environment cards list every linked ticket key. An unnamed environment shows
its first recorded ticket or pull-request title. Cards read recorded titles and
never look them up.

The environment overview lists each linked ticket and pull request with its
recorded title and reference. A reference opens in a new tab when a configured
tracker, a GitHub reference, or an explicit URL resolves it. The Notes section
shows the note journal newest first with the time each note was added.

The overview's **Agent sessions and commits** section reads the activity log
and Git instead of the environment manifest. It lists each recorded agent
session with its harness, session ID, and first and last sighting. Claude Code
and Codex sessions show a resume command such as `claude --resume <id>` or
`codex resume <id>`; click it to copy. Each attached repository lists up to 50
commit subjects past its base, newest first.

**Add a ticket, pull request, or note** matches `xwing env set --ticket`, `--pr`,
and `--description` and looks up titles for the new links. A bare pull-request
number resolves against the environment's only GitHub repository. **Refresh
titles and find pull requests** matches `xwing env links --refresh`: it refetches
recorded titles and links pull requests opened from attached branches and
tickets their names lead with. A failed title lookup appears as a warning on the
action result and keeps any title already recorded.

Create an environment with a name and optional ticket or repository. Inside an
environment, add repositories, rename it, refresh repositories, or repair
incomplete setup. Archive requires apps to be stopped and candidate tools removed
first. Remove is a separate action that deletes clean worktrees and refuses
dirty worktrees.

## Apps and tools

The Apps tab lists commands declared in attached repositories' `.xwing-env.yaml`
files. Choose a profile and optional run name, then start a command as a managed
background run. Inspect its status, open its reported URLs, stop it, or read
its latest retained output. A running process has started. Check its URL to
verify application readiness. Refresh logs to read new output.
Managed app runs survive dashboard restart and stop. Stop them from the Apps
tab or with `xwing app stop` when they are no longer needed.

The Tools tab shows candidate launchers, build identity, stale or failed state,
and runtime details. Install a declared tool, rebuild an existing candidate, or
remove its launcher. Removal retains runtime data. Tool installers come from
the repository's `tools` declaration, separate from application commands.

## Action results

Browser actions invoke the same CLI commands as terminal use. Link and note
actions call the same code in the server process against the selected
environment. An action page shows progress, retained command output, warnings,
and whether the action succeeded.
Open the updated environment after completion. The dashboard runs one mutation
at a time and refuses another while it is busy.

The dashboard follows the system dark or light appearance. The Documentation
link serves the documentation embedded in the running binary.

## Performance measurements

`GET /metrics` reports each observed route's request count, first-request handler
time, p95 handler time, and largest response body in its latest 128 requests.
Job identifiers share one route label. Unobserved routes are omitted. These
measurements exclude network transfer and browser rendering.

The repository's `perf/budgets.json` records fixture baselines and coverage
limits. The Go fixture check asserts handler time and response size. Browser
paint and interaction measurements require a separate browser run.
