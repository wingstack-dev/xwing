# Default base selection

A new branch whose base is the default branch no longer always forks from the
fetched `origin` tip. Xwing compares the local default branch with `origin`:

| Local default branch | New branch forks from |
| --- | --- |
| equal to or behind `origin` | the fetched `origin` tip, as before |
| ahead of `origin` | the local tip, carrying its unpushed commits |
| diverged from `origin` | nothing; `env add` fails and `env set` leaves the repository pending |

This covers `env add`, `env set`, the `env create --repo --branch` form and
promotion of a reference worktree. Refresh still compares the branch with
`origin`, so carried commits count as ahead.

To keep the previous result, pass `--base origin/<branch>`. To fork from the
local tip of a diverged branch, pass `--base refs/heads/<branch>`. Otherwise
reconcile the primary checkout with `origin` first.

`env adopt --copy` of the default branch now starts at its local tip, and
refresh compares that copy with the local branch.
