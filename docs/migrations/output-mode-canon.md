# cli: -o names pretty|json|plain, and rejects anything else

`-o` documents the wing-family canon `pretty | json | plain`, and an
unrecognised value now fails instead of rendering. The migration is mechanical:
nothing that spelled a real mode changes, and `-o human` still resolves. Fixing
a typo a script has been carrying costs one edit.

## output-mode-rejects-unknown-values

**Before:**

    xwing info -o bogus     # printed the terminal rendering, exit 0
    xwing env list -o yaml    # printed the terminal rendering, exit 0

**After:**

    xwing info -o bogus
    error: unknown output format "bogus"; valid formats: pretty, json, plain

    xwing info -o ""
    error: unknown output format ""; valid formats: pretty, json, plain

**Steps:**

1. Run any script that passes `-o` and read the exit code. A script that
   already passes `pretty`, `json`, `plain` or `human` needs no change.
2. Replace an unrecognised value with one of the three. There is no value that
   used to mean anything else — an unrecognised `-o` was ignored, so the
   command was rendering its default.
3. Where a script builds the flag from a variable, as in `-o "$FMT"`, make sure
   the variable is set. An empty one is now rejected instead of falling back to
   the audience-detected shape. To keep detection, leave `-o` off entirely.

**Why:** an ignored flag is worse than a rejected one. `-o josn` produced the
terminal rendering and exit 0, so a pipeline expecting JSON parsed prose and
failed somewhere further along, with nothing pointing back at the typo.

**Gotchas:** `-o human` is kept as an undocumented alias for `pretty` and
appears in no help text or completion. `-o plain` is accepted as part of the
canon; per-command one-value-per-line renderings are not wired up yet, so
`plain` currently renders as `pretty` rather than erroring. An explicit
`-o ""` is a written value, not an absent flag, so it is rejected like any
other unrecognised one; only omitting `-o` detects the audience.
