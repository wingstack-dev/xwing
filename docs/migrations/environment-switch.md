# environment switch: `xwing env browse` becomes `xwing switch`

The interactive environment picker moves to a top-level verb with a direct-jump
form and a way back. The migration is a spelling change; refresh the shell
integration and completion once.

## env-browse-to-switch

**Before:**

    xwing env browse
    xwing env browse --query QUERY
    xwing env browse --recent
    xwing env browse --all

**After:**

    xwing switch                 # every environment, most recently used first
    xwing switch QUERY           # jump when QUERY matches exactly, else filter
    xwing switch -               # return to the environment you left
    xwing switch --all           # include archived environments

**Steps:**

1. Replace every `xwing env browse` invocation with `xwing switch`; `--query`
   becomes the positional argument and `--recent` is the default order.
2. Reload shell integration: `eval "$(xwing config shell-init --shell zsh --output plain)"`.
   The function now records `XWING_PREVIOUS` for `switch -`.
3. Regenerate completion with `xwing config completion --shell zsh --output plain`
   (or `bash`).

**Why:** Switching is the most frequent human action, and a one-word verb with
kubectx-style jump and return fits how it is used.

**Gotchas:** `xwing switch --repo NAME` lands in that repository's worktree;
the default remains the environment root. JSON output lists candidates rather
than choosing one, so scripts keep `xwing switch -o json` as the listing.
