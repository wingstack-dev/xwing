# Project application configuration

Xwing manages project profiles for an ordinary checkout or a worktree. These profiles select application values. `xwing config profile` selects repositories for a work session and is a different setting.

```sh
xwing config env init --path /absolute/checkout --profiles local,prod
xwing config env inspect --path /absolute/checkout --profile local
source /absolute/checkout/.env-load local
xwing config env exec --path /absolute/checkout --profile local -- npm run dev
```

Track `.xwing-env.yaml` and `.env-load`. Ignore `.env-*` except `.env-load`. Values stay in `$XDG_CONFIG_HOME/<project>` or `~/.config/<project>` as `.env-local` and `.env-<profile>-overrides`, mode 0600. Init creates only missing files, preserves existing values and declarations, and links profiles into the checkout. `init --dry-run` previews setup. To replace a reviewed older loader, use `init --force`. `link --dry-run` previews stale link repairs. Regular checkout files require explicit `adopt --file .env-local`; adoption refuses an existing central file.

The tracked project name keeps all worktrees on the same central store. Without a manifest, setup uses Git's common directory, then the directory name for a non-Git project. `--repo` supplies an explicit stable name during setup. It must agree with an existing manifest.

A minimal declaration is:

```yaml
project: example-app
profiles: [local, prod]
variables:
  PORT: {secret: false, default: "3000"}
  DATABASE_URL: {required: true, secret: true}
services:
  backend: {port_env: PORT, audience: server}
```

Variables not declared in the manifest are secrets by default. Tracked defaults must be explicitly non-secret. Services are optional documentation, not a supervisor. A service port must reference a declared non-secret variable. Do not put credentials in URLs or defaults. Browser frameworks still own which variables enter their build: do not prefix server secrets with VITE_, NEXT_PUBLIC_, or other browser-public prefixes. Use separate application stores/declarations for frontend and backend when they have different credentials.

Resolution, highest priority first, is ambient environment, selected profile file, base file, declared defaults. An explicitly empty ambient value wins; a required empty value is missing. Files accept blank lines, comments, optional `export `, and literal NAME=value assignments with single/double quotes, including quoted multiline values. They never execute shell code or expand variables, backticks, or command substitutions. Convert computed legacy assignments to literal values before migrating. Applications retain their own flag handling and runtime loading; project profiles do not replace a tool's `~/.config/<tool>/env`.

## Repository commands

Declare repeatable commands in the same `.xwing-env.yaml`:

```yaml
commands:
  install:
    argv: [npm, ci]
  build:
    argv: [npm, run, build]
  test:
    argv: [npm, test, --]
  run:
    argv: [npm, run, dev, --]
  check-types:
    argv: [npm, run, typecheck]
    dir: web
    description: Check frontend types
```

Each command requires an `argv` array with a nonempty executable. `dir` is
optional and defaults to the manifest directory. It must remain inside the
project, including after resolving symlinks. `description` is optional.
Only `install` may declare `outputs`, a list of exact repository-relative files
it creates. These must be ignored, untracked regular empty files to qualify for
cleanup. Globs, traversal paths and directories are refused. Declaring an output
does not make its parent directory disposable. See the
[deletion rules](environments.md#deletion-rules).

Commands use this mapping form; strings and bare argv lists are not shorthand.
Names start with a lowercase letter and use lowercase letters, digits, and
single hyphens between segments.

The top-level `generated` list declares exact regenerable directories:

```yaml
generated:
  - apps/mobile/.generated
  - apps/desktop/dist-electron
```

These paths use the same syntax as install outputs: repository-relative paths
with `/` separators, without globs, `..`, absolute paths or backslashes. Cleanup
accepts a directory only when the manifest is tracked, Git ignores the directory,
nothing inside is tracked, and neither the path nor its contents contains a
symlink. Other entries under an ignored parent stay protected. No install command
is required. Declare build output here. Keep application databases and other
state out of this list.

```sh
xwing app commands --path /absolute/checkout
xwing app commands --name check-types --path /absolute/checkout
xwing app install --path /absolute/checkout
xwing app build --session 103 --repo app
xwing app test --path /absolute/checkout -- --watch
xwing app run --path /absolute/checkout --profile local -- --port 3100
xwing app run --command check-types --path /absolute/checkout --dry-run
```

`install`, `build`, `test`, and `run` select the command of the same name.
A missing declaration is an error; Xwing does not guess a package manager or
script. Custom names are selected explicitly with `xwing app run --command NAME`,
so they do not replace Xwing's built-in commands. `xwing app commands` lists at
most 40 definitions; use `--limit N`, `--limit 0` for all, or `--name NAME`
for one definition including its argv.

Choose an ordinary checkout with `--path`, or a worktree with `--session`
and, for a session with several repositories, `--repo`. These selectors are
shared by command execution and discovery. Without either selector, discovery
starts in the current directory. It finds the nearest `.xwing-env.yaml`,
including one at the Git root, and stops at that root instead of borrowing
another repository's declaration. A missing manifest is an error.

`--profile` selects the existing project profile. Required-value checks and
environment precedence apply before execution. `--dry-run` previews the
selected command without starting it. Arguments after `--` are appended
literally, without shell expansion. The npm examples include a trailing `--`
where npm should forward those arguments to its script.

Use each tool's own executable and cache behavior. A Go test declaration such
as `argv: [go, test, ./...]` retains Go's default test-result cache. For a
Python virtual environment, declare its executable explicitly, for example
`argv: [.venv/bin/python, -m, app]`. Xwing runs the selected command only:
it does not implicitly refresh a session, install dependencies, add caching,
or publish a candidate.

Commands run in the foreground through the same process runner as
`xwing config env exec`. `-o` and `--output` select `pretty`, `json`, or `plain`.
JSON streams stdout/stderr events followed by an exit record; plain mode
passes child output through. Cancellation and exit status follow that runner's
contract below.

`xwing app install` executes the repository's declared application setup command.
`xwing tool install --session ... --repo ...` is the separate candidate-tool
workflow using `tools.<name>.install`; see [Pinned tools](pinned-tools.md).

## Landing and environment lifecycle

Declare a repository-specific verification command and landing policy on the
source checkout's target branch:

```yaml
commands:
  verify:
    argv: [go, test, ./...]
landing:
  branch: main
  verify: verify
  push: true
```

`landing.verify` names a declared command. Choose the checks the repository
requires. Xwing reads both policy and verification argv from the source
branch's committed manifest. Edits to the candidate's command declarations
cannot select a different verifier for their own landing. Verification runs
in the candidate checkout with the selected project profile.

For repositories without a committed landing policy, set a fallback in
`~/.xwing/config.yaml` or in the file selected by `XWING_CONFIG`:

```yaml
landing:
  verify: [git, diff, --check, '{base}', HEAD]
```

The fallback runs the configured argv from the candidate root and targets
the repository's default branch. Xwing replaces an argument equal to
`{base}` with the source commit. The example checks committed changes for
whitespace errors. Choose a command that covers the checks you want for
repositories without their own policy.
Set `push: true` in the fallback to push after the local fast-forward.
An invalid committed manifest still blocks landing. `xwing env publish`
requires a committed landing policy.

For machine defaults managed by dotfiles, put `verify` and optionally `push`
at the top level of `landing.yaml` beside the global config.
An inline `landing` block in the global config takes precedence for verification
and push. Set `disable_fast_forward: true` in `landing.yaml` or in the
inline `landing` block to prevent fast-forward delivery through `env land`
and `env publish`, including repositories with a committed landing policy.
Configured pull-request delivery remains available.

```sh
xwing env land --session 103 --repo app --dry-run
xwing env land --session 103 --repo app
```

Without `--session`, use the current environment. Both checkouts must be
Git-clean, and the candidate must contain the current target commit.
Verification succeeds before the fast-forward. Xwing rechecks commits,
branches, cleanliness, and push destination afterward; Git hooks remain
active. `landing.push: true` adds an ordinary push to origin. If that push
fails, the completed local merge remains and can be retried. Landing never
resets, stashes, or force-pushes. `--dry-run` previews without running
verification, hooks, merge, or push.

Landing leaves the environment active. Xwing archives an environment in place
after `maintenance.archive_after_days` (default 14) without activity and
permanently deletes an archive after `maintenance.delete_archive_after_days`
(default 30) when no work would be lost; see
[Automatic archiving and deletion](environments.md#automatic-archiving-and-deletion).

```sh
xwing env gc
xwing env gc --apply
xwing env gc --apply --discard-orphaned
xwing env restore --session <environment-id> [--install]
```

Archiving preserves environment data for restore, while permanent deletion follows
the [deletion rules](environments.md#deletion-rules).

## Publishing repository branches

`xwing env publish --session 103` preflights every attached repository, pushes
all member branches to origin, then delivers each by its committed
`landing.delivery` or configured owner default. Fast-forward delivery runs
`env land` with its existing verifier and `landing.push` behavior.
Pull-request delivery uses `gh pr create` or updates the open PR for the head
and base through `gh pr edit`. Authenticate `gh` before publishing.

```yaml
landing:
  branch: main
  verify: verify
  delivery: pull-request
  template: .github/PULL_REQUEST_TEMPLATE.md
  required_sections: [Summary, Validation]
```

The template defaults to `.github/PULL_REQUEST_TEMPLATE.md`. Policy and template
come from the source branch's committed files. A missing default template gives
an empty body; an explicitly configured missing template is an error.
New PRs use the latest commit subject and the template body. Existing PRs retain
their title and body. `--title` and `--body-file` replace those values.
Required sections are ATX Markdown headings (`## Summary`, for example) with
nonempty content. HTML comments and headings alone do not count as content.
If a template has empty sections, fill a body file and retry:

```sh
xwing env publish --session 103 --repo app --body-file /absolute/pr-body.md --dry-run
xwing env publish --session 103 --repo app --body-file /absolute/pr-body.md
```

Without `--repo`, the title and body apply to every PR in the environment.
All selected repositories must pass preflight before any branch is pushed.
Dirty worktrees and branch mismatches fail preflight. `--dry-run` checks policy
and bodies without pushing, verification or delivery. A later delivery failure
preserves earlier pushes and deliveries. Fix the reported error and retry.
`gh pr create` remains available for direct use.

`env doctor` reports `branch.unpushed` when commits on HEAD occur on no local
remote-tracking branch. Fetch before treating this local observation as proof
that another machine can reconstruct the work.

## Shell loading and inspection

With no positional arguments in the calling shell, `source .env-load` uses the manifest default. Bash and zsh inherit the caller's positional arguments when a sourced file receives none. Scripts and functions with positional arguments must pass the profile explicitly, for example `source .env-load local`.

The Bash/zsh loader changes only resolved exports and `XWING_PROJECT_ENV_STATE`, its shell restoration state. It preflights assignments in a subshell so a readonly variable rejects the whole load before any exports change. It preserves shell options and leaves no helper variables/functions. Switching profiles or projects restores previous managed values before loading new ones. Manual changes made after loading remain ambient overrides. State contains original export values and must never be logged or committed. No file writes occur while sourcing. Run `link` after moving a checkout between machines. Shell loading and exec use the same resolver. Exec starts from the selected checkout and does not require an interactive profile.

`inspect` is read-only and reports project, profile, machine, store, file links, variable sources, required missing values and optional service metadata. Only declared non-secret values are shown. `list` emits available application profiles. `audit` reads central file permissions and emits a summary plus findings with source `config-perms` and the existing `config-perms:<relative-path>` fingerprints. It does not chmod or write the Bitwing ledger. A caller that records drift findings must record the complete successful report through Bitwing; a failed audit must be recorded as could-not-run so prior findings stay open.

Data output is compact NDJSON without a TTY, pretty with a TTY, and `-o`/`--output pretty|json|plain` overrides it. Each list item is a complete line. `shell` emits a structured script artifact by default; only explicit `--output plain` emits sourceable code. This command carries configuration values and is intended for evaluation, not logging. Exec resolves executables using the selected environment's PATH, including paths relative to the checkout. Cancellation terminates its child process group; terminal passthrough replaces Xwing to retain foreground job control. Signal exits use 128 plus the signal number. Exec emits stdout/stderr events and a final exit record in JSON mode, renders pretty events when piped, or passes child streams through on a terminal or with explicit plain. UTF8 text remains intact across bounded events. Events with non-UTF8 bytes use `encoding: "base64"` and `data` instead of `text`. Use `--` to protect child flags from Xwing parsing.

For another machine, clone the tracked files, run init, and provision the central credentials independently. Symlinks do not transfer credentials. Inspect until required settings are present. No credential values belong in a handoff, Git, or this manifest.

The manifest is one YAML mapping, at most 1 MiB, in a regular file. Unknown
fields, duplicate keys and multiple documents fail validation. Existing comments
survive `init`. Convert and remove `.xwing-env.json` before using the YAML file;
keeping both is an error. CLI JSON output and internal state formats are unchanged.

## Detached application runs

Start a declared foreground command as an environment-owned background run:

```sh
xwing app run --session 103 --repo app --detach --name api
xwing app list --session 103
xwing app show --session 103 --run api
xwing app logs --session 103 --run api --since 10m --search request --follow
xwing app stop --session 103 --run api
```

A run name selects its latest invocation. The immutable ID selects an older
invocation and its logs. An active name cannot be replaced; stop it first.
`xwing app stop --all --session 103` stops the environment's owned runs.
Multiple repositories or named commands can run independently in one environment.
Each command uses its declared directory, arguments and selected profile. For commands without an `app` declaration, set
application ports through that profile or the invocation environment. Xwing
never kills an unknown process to free a port.

Running means a process started, not that a service is ready. The application
owns readiness and should log its effective listening address. There is no
restart loop, dependency graph or health scheduler. Keep the declared command
in the foreground so Xwing can own detachment and stop its process group.

Log capture retains stdout/stderr with timestamps in private files beneath
`~/.xwing/runs/<session-id>/`. Two rotated files keep at most 20 MiB per run.
Logs and run metadata survive environment archival. Resolved profile values
travel to the supervisor over a pipe and are not written into metadata; command
arguments and application output can still contain sensitive values.

Filters apply before the bounded tail. `--since` uses capture time; `--level`
matches explicit JSON `level` or `severity`; `--search` matches literal text in
a captured record. Oversized lines are split into bounded fragments. Use
`--limit 0` for all retained records and `--follow` for new output. No severity
is inferred from unstructured text. `xwing app logs --help` explains the filters
and output modes.

Active runs hold the environment open. Stop them before archive/removal;
automatic retirement defers while they run. Foreground build/test commands
retain their normal cache settings and also work outside an Xwing environment.

## Local applications

An optional `app` declaration makes `xwing app run` manage the project's
foreground `commands.run` inside an active environment. Without a declaration,
run keeps its foreground behavior; `--detach --name NAME` remains available.
App profiles default to `[local]`. All variables mapped by `app` must be
listed under `variables` with `secret: false`.

For a backend named `acme-ws`:

```yaml
project: acme-ws
profiles: [local]
commands:
  run: {argv: [go, run, .]}
variables:
  PORT: {secret: false}
  ACME_WS_HOST: {secret: false}
  ALLOWED_ORIGINS: {secret: false}
app:
  ports:
    http: {preferred: 6999, env: PORT}
  env:
    ACME_WS_HOST: "127.0.0.1"
    ALLOWED_ORIGINS: {project: acme-web, port: http, value: url}
```

Its frontend can declare:

```yaml
project: acme-web
profiles: [local]
commands:
  run: {argv: [npm, run, dev]}
  build: {argv: [npm, run, build]}
variables:
  PORT: {secret: false}
  NEXT_PUBLIC_BACKEND_URL: {secret: false}
app:
  ports:
    http: {preferred: 3000, env: PORT}
  env:
    NEXT_PUBLIC_BACKEND_URL: {project: acme-ws, port: http, value: url}
```

The commands must honor these variables; a script with a hardcoded port still
uses that port. Bindings accept a literal string or a port reference with
`value: port`, `host`, or `url`. Omit `project` to refer to the current project.
URLs use HTTP and host `127.0.0.1`; no proxy or TLS service is created.

From a repository, `xwing app run` selects that app; `--all` selects all apps.
From the environment root, or with explicit `--session` and no `--repo`, it
selects all declared apps. Matching active runs are reused. `--name` applies
to manual detached commands. `xwing app build` receives the same bindings
inside the environment. Dry runs validate configuration but allocate no ports.

The first allocation prefers declared ports when free and otherwise chooses
available ports. Assignments persist per environment. An occupied existing
assignment, uncertain process ownership, or changed configuration while an
app is active blocks startup. Xwing does not hold a permanent socket reservation
or kill another process to obtain a port. A running process is not a readiness
check; applications must report and handle their own startup errors.
