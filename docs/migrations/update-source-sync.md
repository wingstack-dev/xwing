# update: source sync by default

`xwing update` now fetches and fast-forwards a safe source checkout on every run,
so `--pull` is removed. The migration is mechanical: drop the flag.

## pull-removed

**Before:**

    xwing update --yes --pull

**After:**

    xwing update --yes

**Steps:**

1. Remove `--pull` from scripts and aliases; it now fails as an unknown flag.
2. Keep the source checkout clean and on its default branch if update should
   move it. Otherwise update reports how far behind it is and builds its HEAD.

**Why:** without `--pull`, update compared against a stale local HEAD and
reported "already current" while origin had newer commits.

**Gotchas:** `--to <commit>` does not fetch or move the checkout, so fetch first
when naming a remote ref.
