# What xwing is

xwing provides optional isolated development sessions with stable identities.
Use one when a human and their lead Claude or Codex agent benefit from
isolation, resumability, or coordinated multi-repository work. An ordinary
checkout, a short-lived branch, or direct work on main remains valid.

A session may be ticket-backed, named for a group, or ticketless. It can start
empty, then contain worktrees from several repositories, each wired with the
artifacts and state it needs to run independently. Xwing owns the environment,
not the agent, ticket lifecycle, checks, review, merge, or release.

Xwing also runs declared repository commands, manages local application processes,
and serves a browser dashboard. The Roadmap page describes remaining intent.
Every other page describes behavior the binary has.

## Start here

```
xwing init      # create the state dirs and the shell export, once
xwing info      # what build is running, where state lives, what to run next
xwing docs      # these pages, in the terminal
```

New session roots use the canonical `~/.xwing/envs/<number>` path. Older opaque
roots under `~/.xwing/envs/<id>` and `~/.xwing/sessions/<id>`, plus worktree-only
layouts, remain discoverable in place for compatibility.

`xwing info` is the read-only orientation command. It reports the running
build and whether it has fallen behind your source checkout, the Xwing home with
its session and legacy roots, how many sessions and repositories exist, and what
to run next. It reads legacy inventory without migrating it or acquiring a state lock:
a machine with no xwing home yet gets a valid answer and no directory appears
as a side effect. Use `xwing env migrate` when migration is intended.

`xwing info --for-agent` prints current discovery context that teaches an AI agent
the command surface, the environment-variable contract, and session identity.

## The command surface

- `init` — ensure the state dirs and the shell export exist. Idempotent.
- `env` — create, populate, discover, refresh, and remove sessions. See Environments.
- `info` — orient: build, state roots, session count, staleness.
- `docs` — read these pages, in the terminal or a browser.
- `config` - manage configuration and emit shell integration or completion.
- `app` - discover and run declared commands, inspect applications, and read logs.
- `tool` - install and inspect candidate tools.
- `serve` - start and manage the local browser dashboard. See Dashboard.
- `update` — rebuild and reinstall xwing from your source checkout.
- `version` — print the installed build.

Run any command with `--help` for its own flags.

## Output

Human-readable on a terminal, JSON when stdout is piped, and an explicit
`-o pretty`, `-o json`, or `-o plain` always wins. Scripts get a stable object without
asking; people get prose without configuring anything.

A listing answers with one complete JSON object per line, never an array. The
only sizing tool a caller has is `head`, and `head` is line-oriented: a
single-line array truncates into invalid JSON and yields nothing at all, while
a truncated stream of lines loses whole records and stays parseable. So
`xwing switch -o json | head -20` is twenty whole environments, and `jq`
filters the stream as it always did. An empty listing is empty output rather
than `[]`.

A listing also carries what a reader needs to choose, not the thing itself:
`xwing docs` lists slug, title and blurb, and `xwing docs <slug>` is where a
page is read.

## Reading these docs

The dashboard serves this same embedded set at `/docs`.

`xwing docs` lists the pages, `xwing docs <slug>` prints one, and
`xwing docs --web` serves them on localhost for reading in a browser. The
pages are compiled into the binary, so they describe the build you are
running rather than whatever the source tree says today.

`--web` serves every page as HTML, so it takes neither a slug nor `-o`, and
refuses both by name rather than ignoring them. Piping it still works —
`-o` only conflicts when you write it.
