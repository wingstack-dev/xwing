# Archive cache cleanup

## Cache paths removed on archive

**Before.** Archiving kept unrecognized installs and stored worktrees with
unrecognized ignored data as full checkouts.

**After.** Archiving removes ignored `node_modules` at any depth and known
ignored build caches. Outside ignored `node_modules`, archives preserve
repositories inside caches and declared generated directories. Restore recovers
tracked files, non-ignored untracked files, and other ignored data.

Archive cleanup recognizes `node_modules`, `.build-state`, `.next`,
`.terraform`, `build`, `coverage`, `dist`, `next-out`, `out`, `target`,
`.claude-scratch`, `.golangci-cache`, `.lint-cache`, `.lintcache`, `.tmp`,
`.vite`, `.turbo`, `.expo`, `.astro`, and `.parcel-cache`.
Git must report the cache directory or one of its parents as ignored. A rule
such as `dist/*` can leave files in the snapshot when Git lists them individually.

**Steps.** Before archiving, move any work you keep in an ignored install or
cache path to a different location or track it in Git.
