# One update-check command

Replace `xwing version --check` with `xwing update --check`. The version flag is
removed. Ordinary `xwing version` now includes local source context, while plain
version keeps its build string.

| Previous plain state | New check status | Exit |
| --- | --- | --- |
| same_revision, clean | current | 0 |
| source_ahead | update_available | 1 |
| source_behind | ahead | 0 |
| diverged | diverged | 2 |
| unavailable, or matching dirty source | unknown | 2 |

Check JSON now uses `kind: update_check` with `installed` and `available` identity
objects. Use `available.path` and `available.revision` for the local source.
Normal version JSON preserves its build fields and source-perspective `check`.

Checks reject `--to` and `--yes`. Use an ordinary update to apply those
options. Normal update stdout is a structured receipt when piped; request
`--output plain` for the resulting revision/version, or pretty for human output.
Build progress remains on stderr. Successful update receipts read the installed
artifact for their `after` identity.
