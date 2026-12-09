# Staying current

`go install` puts a binary on your PATH and then stops tracking source. A later
merge lands, nobody reinstalls, and the tool you run is no longer the code that
was built - silently, because a stale binary behaves exactly like a current one
until it does not.

xwing detects that and tells you, at most once an hour per checkout.

## The source-dir contract

`XWING_SOURCE_DIR` points at your xwing checkout. Every run compares the
binary's build commit against that checkout's HEAD and prints one line to
stderr when the binary has fallen behind:

```
xwing: binary is 1 commit behind /path/to/xwing (abc123 → def456) - run: xwing update
```

The notice prints at most once an hour per source checkout. A stamp file under
the Xwing home records the last print and is read before any git call, so a
suppressed notice costs nothing.

It only detects. It never pulls or rebuilds, and it stays silent whenever that
path is not a git checkout that has fallen behind.

An unset `XWING_SOURCE_DIR` falls back to the conventional checkout location, so
the check works before you configure anything.

`XWING_HOME` relocates the Xwing home that holds sessions and legacy state.
`XWING_FRESHNESS` and `XWING_PUBLISHED` seed new-session refresh policy; each
session persists its selected values in its manifest.

## init

```
xwing init [--force]
```

`init` creates the state directories and adds the `XWING_SOURCE_DIR` export to
your shell profile. It is idempotent and leaves an existing export alone;
`--force` rewrites an existing export to the default.

## update

```
xwing update
```

`update` fast-forwards the source checkout to origin when it is clean and on the
default branch, then rebuilds and reinstalls xwing from it, which is what the
staleness line is asking for. A checkout it cannot safely move is reported as
behind, with the reason, and its current HEAD is built.

## completion

```
xwing config completion --shell zsh
xwing config completion --shell bash
```

Emits a completion script on stdout. Wire zsh by sourcing it from your profile:

```
[[ $commands[xwing] ]] && source <(xwing config completion --shell zsh)
```

## version

`xwing version` prints the installed build - the commit, the build time, and
whether the tree was dirty when it was built. The commit is the identity: two
binaries reporting the same commit are the same tool.
