# Versioning policy

Xwing identifies releases by build commit. `xwing version` reports that commit
when build metadata is available, along with the CLI's version string. Use the
commit to identify or pin a build.

## Stability contract

| Surface | Breaking change |
|---|---|
| Documented CLI commands and flags | Removing or renaming a command or flag, or changing its default behavior incompatibly. |
| Covered environment variables | Removing or renaming a variable, or changing its meaning or default incompatibly. |
| Documented state paths | Moving or renaming a path that scripts or other tools rely on. |

The covered environment variables match [the environment snapshot](.apisnapshot/env.txt).

- `XWING_CONFIG`
- `XWING_FRESHNESS`
- `XWING_HOME`
- `XWING_PROJECT_ENV_STATE`
- `XWING_PUBLISHED`
- `XWING_SHELL_ACTIVE`
- `XWING_SOURCE_DIR`
- `XWING_TOOLSTORE`

New environments live at `~/.xwing/envs/<number>` by default. The paths
`~/.xwing/sessions/<id>`, `~/.xwing/envs/<id>`,
`~/.xwing/worktrees/<repo>/<branch>`, and `~/.xwing/state/<repo>/<branch>` are
legacy layouts. See [environment storage](internal/docs/pages/environments.md)
for legacy discovery and migration.

Xwing documents incompatible changes and can make them in a single commit.
Pin a build when you need a stable target. Implementation details, tests,
fixtures, help wording, prose, and surfaces outside this contract may change
as the tool evolves.

## Changes and upgrades

Record user-facing changes under `[Unreleased]` in [CHANGELOG.md](CHANGELOG.md).
Mark breaks with `(Breaking)`, link a [migration guide](docs/migrations/) with
the old and new behavior and upgrade steps, and mark the commit with a
Conventional Commit breaking-change marker such as `fix(cli)!:`.

When Git history connects the installed build to the target commit, `xwing
update` uses those commit markers to detect and announce breaks before
installing. Check the migration guides before switching between unrelated
histories or replacing a build without commit metadata.

## Surface snapshot

Run `bash bin/gen-surface.sh` after changing the top-level command list or
covered environment variables. Commit the regenerated files with the change.
`bash bin/check-surface.sh` checks those two sets for drift. The snapshot
covers membership only. Flag changes, changes to defaults or semantics, and
path changes need the author's changelog and migration entries.
