# env: opt-in dependency installation

Spawning, attaching, adopting, entering, or running commands in an Xwing environment no longer runs `npm ci` or `pnpm install` automatically for repositories configured with `dependencies` in `~/.xwing/config.yaml`. Environments stay lightweight Git worktrees by default, matching `xwing env restore`. Migration takes seconds: pass `--install` when you want immediate installation, or run `xwing env refresh` / `xwing env repair` later.

## opt-in-dependency-install

**Before:**

    xwing env create --repo app --branch feat/x
    xwing env add --session my-env --repo app
    xwing env set --profile frontend
    xwing env adopt --pr 123
    xwing env open --session my-env
    xwing env enter --session my-env
    xwing env exec --session my-env -- git status

Each command automatically installed missing or stale `repositories.<alias>.dependencies` roots.

**After:**

    xwing env create --repo app --branch feat/x --install
    xwing env add --session my-env --repo app --install
    xwing env set --profile frontend --install
    xwing env adopt --pr 123 --install
    xwing env open --session my-env --install
    xwing env enter --session my-env --install
    xwing env exec --session my-env --install -- npm test

Without `--install`, those commands record the repository's declared dependency roots in `.xwing` without installing them, and without invoking Node or the package manager when `node_modules` is absent. An existing `node_modules` tree is still checked against its lockfile and tool identity.

**Steps:**

1. Add `--install` to any script or habit that expects `node_modules` immediately after `env create --repo ...`, `env add`, `env set`, `env attach`, `env adopt`, `env open`, `env enter`, or `env exec`.
2. Or create the environment lightweight and run `xwing env refresh` / `xwing env repair` later to install configured `config.yaml` `dependencies` (or `xwing app install` for repositories that declare `commands.install` in `.xwing-env.yaml`).

**Why:** Automatic dependency installation made spawning lightweight environments, including review worktrees, slow and disk-heavy even when the task only reads code or runs Git commands.
