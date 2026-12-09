# Structured version output

## Non-terminal version records

**Before:** `xwing version` always printed a build string.

**After:** stdout that is not a terminal receives one compact JSON record.
A terminal receives pretty text. `xwing update --check` compares the executing
build with the local update checkout without installing or fetching.

**Steps:**

1. Text consumers must call `xwing version --output plain`.
2. JSON consumers can read `tool`, `version`, `commit`, and `executable` directly.
3. Read `xwing docs version-checks` before interpreting local check states.

Missing build metadata leaves normal version `check.state` unavailable.
`update --check` reports `unknown` with exit 2; local HEAD is the source target.
