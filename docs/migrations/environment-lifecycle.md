# Environment lifecycle: retirement by age

Landing no longer archives environments. Xwing archives an environment after 2
days without activity and permanently deletes an archive 7 days after it was
archived when no work would be lost. The migration is mechanical: remove the
flags and manifest keys listed below.

## `env land --keep` and landing archive fields

**Before:**

    xwing env land --session 103 --keep
    # result: archive_requested, archived, archive_path, cleanup_deferred

**After:**

    xwing env land --session 103
    # result: no archive fields; the environment stays active

**Steps:**

1. Drop `--keep` from scripts; landing always leaves the environment active.
2. Stop reading archive fields from the landing result. Read `lifecycle` from
   `xwing env show -o json` to see when the environment archives.

## `landing.archive` and `landing.retention_days`

**Before:**

    landing:
      branch: main
      verify: verify
      archive: false
      retention_days: 7

**After:**

    landing:
      branch: main
      verify: verify

**Steps:**

1. Delete `archive` and `retention_days` from `.xwing-env.yaml`. The manifest
   rejects unknown keys, so a manifest that still declares them fails to load.
2. Commit the change on the landing target branch.

**Why:** retention is fixed: 2 days of inactivity before archiving and 7 days
in the archive before safe deletion.

## `env gc` flags and reclaim reasons

**Before:**

    xwing env gc --grace 24h --fetch --apply   # reclaim merged or ticket-done sessions
    xwing env gc --archived --apply            # remove expired archive worktrees

**After:**

    xwing env gc            # list environments due for archiving or deletion
    xwing env gc --apply    # archive and delete the eligible ones

**Steps:**

1. Remove `--grace`, `--fetch`, and `--archived` from scripts.
2. Read the new JSON shape: a summary with `scanned`, `eligible`, `blocked`,
   `applied`, `archived`, and `deleted`, then one object per due environment
   with `action` (`archive` or `delete`), `due_at`, `blocked`, and `blockers`.
3. Stop reading `reclaimable` from `xwing info`.

**Gotchas:** manual archives from `env close` and `env archive` are deleted
after 7 days too, when their worktrees are clean and their commits are pushed.
Unrecognized ignored files, such as `.env`, block deletion and appear in
`env gc`. See the [deletion rules](../../internal/docs/pages/environments.md#deletion-rules)
for disposable worktree paths and root scratch directories.
Existing manifests may still carry `archive_after` or
`auto_archive`. Xwing ignores both, and an archive without `archived_at` counts from its
`updated_at`. `xwing env edit` rejects those stale keys, so delete them if it
reports an unknown field.
