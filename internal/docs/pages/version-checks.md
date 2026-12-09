# Version and update checks

`xwing version` shows the executing CLI and its configured local source checkout.
The human card includes installed/source paths, revisions, dirtiness and commit
counts when known. JSON retains the build fields and local `check` details;
plain version prints the executing build string. This reports the CLI you invoked,
not a running service or another installation on PATH.

```sh
xwing version
xwing version --dir /path/to/xwing --output json
xwing update --check
xwing update --check --dir /path/to/xwing --output plain
```

Source selection uses `$XWING_SOURCE_DIR`, then `~/code/xwing`.
`--dir` selects another source for that invocation. Checks compare with local
HEAD and never fetch, so a normal update can build a newer commit after it
fast-forwards the checkout. They do not claim a latest remote revision. `--check` rejects `--to` and `--yes` rather than ignore them.

## Check results

`version` describes the process you invoked. Update checks and receipts describe
the native installation destination, which can differ when invoking a temporary
CLI. Checks resolve GOBIN and Go configuration without running Go; an opaque
wrapper or unreadable configuration produces unknown. A resolved missing target
with known source reports update_available.

`update --check` emits one compact record with `kind: update_check`, `tool`,
`target: cli`, `strategy: source`, `status`, `installed` and `available`.
Identity objects include known version, revision, dirty state and path fields.
`available.path` is the selected source checkout. Unknown identity fields are
omitted; `reason` explains unavailable comparisons.

| Status | Meaning | Exit |
| --- | --- | --- |
| `current` | Comparable clean identities match | 0 |
| `ahead` | Installed commit is ahead of local source | 0 |
| `update_available` | Local source is ahead, or the install target is missing | 1 |
| `diverged` | Both sides have commits absent from the other | 2 |
| `unknown` | Source or build identity cannot support comparison | 2 |

Dirty builds or source report unknown; commit names alone do not identify their
uncommitted contents. Checks also report
unknown for missing revisions, shallow/partial histories, replacement objects,
grafts, submodules, clean/process filters and hidden index flags. They never
fetch, refresh an index, install, migrate configuration or start a service.

`version` keeps source-perspective details in `check`: `same_revision`,
`source_ahead`, `source_behind`, `diverged` or `unavailable`. Its `ahead` and
`behind` counts describe the source relative to the executing build. Version
reporting exits zero when identity was reported, even if comparison is unavailable;
use `update --check` when automation needs the comparison exit code.

## Applying an update

```sh
xwing update --yes --output json
```

Normal update retains its native review, build and installation behavior. Only a
verified clean match skips installation. Before comparing, update fetches `origin`
and fast-forwards the source checkout to origin's default branch when the tree is
clean, on that branch, and has no commits of its own, and never overwrites ignored
files. A checkout behind origin that cannot move is reported with its commit count
and the reason; a missing origin or failed fetch is reported too. Update then builds
the current HEAD. `--to` builds a selected commit in a temporary worktree and
leaves the checkout alone. Those operations belong to applying an update and
cannot accompany `--check`.

Progress goes to stderr. The final JSON receipt carries `kind: update`, `tool`,
`target: cli`, `strategy: source`, status and `before`/`after` identities. The
`after` fields come from the installed executable. Unavailable identity facts
are omitted and explained. A human refusal is recorded as `declined`.
Plain output is the resulting revision or version.

`-o` and `--output` accept pretty, json and plain, including equals forms and
placement before the command. Help uses the requested output mode. Replace `version --check` calls with `update --check`.

## Native build identity

`go run ./cmd/build --out /tmp/xwing` builds a development binary;
`go run ./cmd/build --install` bootstraps the GOBIN installation. `xwing update`
uses the same metadata helper. Both ordinary and linked Git worktrees record the
exact commit, commit time and dirty state. Plain `go build` / `go install` uses Go's
own metadata fallback, which may omit the revision in a linked worktree.

Dirty means Git reports a tracked edit or an untracked, non-ignored file. This
includes new Go files, embedded documents, and personal editor rules. The
repository ignores generated editor rules under `/.cursor/rules/generated-*.mdc`.
Tracked edits remain dirty even when their names match an ignore pattern.
The source check retains its independent full Git status and read-only safeguards.

Native builds read the active working tree, including local changes. Keep it stable
while building; metadata stamping does not snapshot concurrent edits.

An update skips rebuilding only when the executing build and source are both clean
and their commits match. A dirty build can be replaced from clean source at the
same commit.
