# Migration guides

One section per breaking change. Because xwing has no release tags (see
[../../VERSIONING.md](../../VERSIONING.md)), guides are named by the change they
describe, not by a target version — a break lives in a file named for its
surface, e.g. `env-source-dir.md` or `env-home.md`.

Each `(Breaking)` entry in [../../CHANGELOG.md](../../CHANGELOG.md) links to a
section here. `xwing update` points a human at this directory when it finds a
breaking commit in the range it is about to install.

## Convention

- One file per breaking change (or per closely-related set touching one
  surface). Name it for the surface, lowercase-hyphenated.
- Inside, one `##` heading per break. The heading's anchor slug is what the
  CHANGELOG entry links to, so keep slugs stable.
- Each break carries **Before**, **After**, and **Steps**; add **Why** and
  **Gotchas** when they earn their place.
- Append a row to the index below so the set is scannable in order.

## Template

```markdown
# <surface>: <what changed>

One-paragraph summary: what broke, whether the migration is mechanical, and
roughly how long it takes.

## <specific change, stable anchor>

**Before:**

    <old flag / command / environment variable>

**After:**

    <new shape>

**Steps:**

1. <do this>
2. <then this>

**Why:** <one paragraph, optional>

**Gotchas:** <anything the CHANGELOG line couldn't fit, optional>
```

## Index

| Change | Date | Surface | Summary |
|---|---|---|---|
| [output mode canon](output-mode-canon.md) | 2026-07 | CLI | `-o` documents `pretty\|json\|plain` and rejects an unrecognised value instead of ignoring it; `human` stays as a hidden alias |
| [version output](version-output.md) | 2026-09-09 | CLI | Non-TTY version identity is JSON; text callers request `--output plain`. |

| [candidate service lifecycle](candidate-service-lifecycle.md) | 2026-09-10 | Candidate CLI | Serve verbs, explicit replacement, owned receipts and bounded logs. |
| [candidate process ownership](candidate-process-owner.md) | 2026-09-10 | Candidate runtime | Protected Linux owners, legacy launcher fencing and record format 2. |
| [environment switch](environment-switch.md) | 2026-09-11 | CLI | `xwing env browse` becomes top-level `xwing switch` with direct jump and `switch -`. |
| [environment lifecycle](environment-lifecycle.md) | 2026-09-17 | CLI, project manifest | Inactivity archives and safe delayed deletion replace landing archives; `--keep`, `gc --archived/--fetch/--grace`, `landing.archive` and `landing.retention_days` are removed. |
| [update source sync](update-source-sync.md) | 2026-09-29 | CLI | `xwing update` fast-forwards a safe source checkout by default; `--pull` is removed. |
| [opt-in dependency install](opt-in-dependency-install.md) | 2026-12-03 | CLI | `env create`, `add`, `set`, `attach`, `adopt`, `open`, `enter`, and `exec` no longer install configured dependencies unless `--install` is passed. |
| [consolidated storage and in-place archive](consolidated-storage-and-in-place-archive.md) | 2026-12-03 | Storage layout, CLI | Archives stay in place under `~/.xwing/envs/<number>`, evidence consolidates under `~/.xwing/evidence/{envs,projects}`, `.scratch` is an env-local directory, and legacy paths migrate via `xwing env migrate`. |
| [Go module path](module-path.md) | 2026-12 | Build, update | Rebuild from the new source checkout once. |
| [Archive cache cleanup](archive-caches.md#cache-paths-removed-on-archive) | 2026-12 | CLI | Move or track work kept in install and cache paths before archiving. |
| [Dependency cleanup](ignored-dependency-cleanup.md#git-ignored-node_modules) | 2026-12 | CLI | Reclaim and permanent deletion accept Git-ignored dependency directories without a rebuildability check. |
