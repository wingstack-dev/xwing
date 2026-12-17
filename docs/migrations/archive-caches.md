# Archive cache cleanup

## Cache paths removed on archive

**Before.** Archiving kept unrecognized installs and stored worktrees with
unrecognized ignored data as full checkouts.

**After.** Archiving removes `node_modules` at any depth and known build-cache
paths, protecting files tracked by Git. Restore recovers other ignored data
from the snapshot.

**Steps.** Before archiving, move any work you keep in an install or cache path
to a different location or track it in Git.
