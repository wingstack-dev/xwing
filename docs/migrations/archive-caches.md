# Archive cache cleanup

## Cache paths removed on archive

**Before.** Archiving kept unrecognized installs and stored worktrees with
unrecognized ignored data as full checkouts.

**After.** Archiving removes ignored `node_modules` at any depth and known
ignored build caches. Restore recovers tracked files, non-ignored untracked
files, and other ignored data.

**Steps.** Before archiving, move any work you keep in an ignored install or
cache path to a different location or track it in Git.
