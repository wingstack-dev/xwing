# env: consolidated storage and in-place archival

Archives, environment evidence, project evidence, and per-environment scratch now live under a single layout rooted at `~/.xwing`, and legacy dual-path runtime compatibility (`~/.xwing/archives/<id>`, flat `~/.xwing/evidence/<id>`, `~/evidence/<project>`, and symlinked `.scratch`) has been removed. Migration is mechanical and idempotent via `xwing env migrate` and takes a few seconds.

## consolidated-storage-and-in-place-archive

**Before:**

    ~/.xwing/archives/<session-id>/          # archived environments moved out of ~/.xwing/envs/
    ~/.xwing/evidence/<session-id>/          # flat per-environment evidence
    ~/evidence/<project>/                    # standalone project evidence root
    <env>/.scratch -> ~/.xwing/scratch/...   # symlinked or missing per-env scratch

Read-only commands also silently migrated legacy worktrees under `~/.xwing/worktrees/`.

**After:**

    ~/.xwing/envs/<number>/                  # active and archived environments stay in place
    ~/.xwing/evidence/envs/<session-id>/     # environment evidence (symlinked at <env>/.evidence)
    ~/.xwing/evidence/projects/<project>/    # cross-environment, release, and Sparkwing evidence
    <env>/.scratch/                          # real directory inside the environment root

Legacy `~/.xwing/archives/<id>`, flat `~/.xwing/evidence/<id>`, `~/evidence/<project>`, legacy `.scratch` symlinks, and legacy worktrees are no longer migrated implicitly during read commands; run `xwing env migrate` once after updating.

**Steps:**

1. Preview the migration without modifying anything on disk:

       xwing env migrate --dry-run

2. Review any reported collisions or warnings, then apply the migration:

       xwing env migrate

3. Verify your active and archived environments are visible:

       xwing env list --sessions

**Why:** Keeping active and archived environments in place under `~/.xwing/envs/<number>/` preserves `.scratch`, `.evidence`, `.exchange`, and extra files across archive/restore cycles, eliminates path churn for external tools, and removes hidden write side effects from read-only inspection commands.

**Gotchas:** `xwing env migrate` refuses to overwrite an existing destination on collision and skips that item with a warning so nothing is lost. Inspect any skipped paths and resolve or move them manually before re-running `xwing env migrate`.
