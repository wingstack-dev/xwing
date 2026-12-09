# Tracker and owner configuration

`links.tickets` has been removed. Move each prefix to `trackers` and declare its
service kind before running commands that load configuration.

Before:

```yaml
links:
  tickets:
    ENG: https://linear.app/acme/issue/{key}
  default_host: https://github.com
```

After:

```yaml
trackers:
  ENG:
    kind: linear
    link: https://linear.app/acme/issue/{key}
    show: [issue-reader, --key, "{key}"]
owners:
  acme:
    branch: "{prefix}-{number}-{slug}"
    delivery: pull-request
    tracker: ENG
links:
  default_host: https://github.com
```

Remove `show` unless that executable is installed. Its argv runs without a shell,
substitutes `{key}`, `{prefix}`, and `{number}`, and must emit a JSON object with
`title` and `status` fields. The title supplies the branch slug; `--slug` overrides
it. Without either, the default branch name is the lowercase ticket key.

Owner names match the origin owner case-insensitively. Branch patterns accept
`{prefix}`, `{number}`, `{ticket}`, and `{slug}`. Ticket substitutions are lowercase;
slug punctuation becomes hyphens. Patterns require `{ticket}` or `{number}` and accept at most one `{slug}`.

For `env add` and `env attach`, an explicit `--branch` wins over the committed
`.xwing-env.yaml` `landing.branch_pattern`, then `owners.<owner>.branch`, then
`{ticket}-{slug}`. Ticketless environments keep their existing branch defaults.
`landing.branch` remains the destination branch used by landing.

`env land --delivery` wins over committed `landing.delivery`, then owner delivery,
then `fast-forward`. A `pull-request` rule refuses a fast-forward unless explicitly
overridden. Committed `landing.tracker` overrides the owner's expected tracker;
a mismatch warns and proceeds.

Unknown tracker prefixes prompt once for a JSON tracker stanza on a terminal and
save the validated stanza. Noninteractive calls report the configuration needed.
Existing `links.tickets` files fail with migration guidance and remain unchanged;
this replacement uses a hard cut because the new service kind needs a choice.

`env adopt --ticket <key>` reads configured repositories' origin branches, matches
the owner pattern, and attaches each unique match. It reuses an existing ticket
environment or accepts `--join`. Multiple branches in one repository or multiple
ticket environments require an explicit selection. A failed remote query is an
error; zero matches create an empty ticket environment. Occupied branches require
an explicit branch adoption to resolve the collision.
