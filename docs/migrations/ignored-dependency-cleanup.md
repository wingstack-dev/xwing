# Dependency cleanup

## Git-ignored node_modules

**Before.** Reclaim required evidence that an install could be rebuilt.
Permanent deletion could also treat ignored dependency trees as protected data.

**After.** A Git-ignored `node_modules` at any depth qualifies for
`xwing env reclaim --dependencies --apply` in eligible environments.
Reclaim keeps tracked files and storage that changed after its report.
Permanent deletion and archive expiry can proceed when the only otherwise
blocking data in a worktree is Git-ignored `node_modules`.

**Steps.**

1. Move work out of ignored dependency directories or track files you need.
   Move any nested repositories you want to retain out of those directories.
2. Preview `xwing env reclaim --dependencies` before running it with
   `--apply`. Update scripts that read the `skipped` count or
   `skipped-dependencies` records to read the reported items instead.

## Reclaim respects holds and pins

**Before.** Reclaim could report and remove storage belonging to held or pinned
environments.

**After.** Reclaim skips those environments for every storage kind and checks
holds again under the environment lock before removing each item.
Storage-budget maintenance uses the same reclaim checks.

**Steps.** Release the hold or unpin the environment before reclaiming its
storage. Run the report again after releasing the protection.
