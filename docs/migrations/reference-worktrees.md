# Reference worktrees

`env set` now creates detached references for configured repositories alongside
attached members. Previously, a new environment held only its selected members.
Existing environments retain their recorded memberships.

For scripts that need the previous layout and creation cost, add
`--references none` to `env set`. Use `--references repo-a,repo-b` to limit
references to configured aliases. The flag selects references during creation;
it cannot change an existing environment through `--join` or a metadata update.

Consumers of `env context` should read attached members from
`session.repositories` and optional detached references from `session.references`.
Promote a reference with `env attach --repo <alias>` before editing it. Promotion
keeps its path, HEAD and local edits while creating a task branch and applying
repository setup.

Restore an archived environment before removing one of its worktree paths directly.
