# Session handoffs

Xwing sessions have a private exchange directory for concise handoffs that
survive process exits, provider changes, and context exhaustion. Session JSON
advertises its authoritative `exchange_path`; scripts must not reconstruct it.
Entries outside `envelopes`, `receipts`, and `artifacts` are scratch that reclaim
and maintain may remove.

```
xwing env handoff path --session <id|name|ticket>
xwing env handoff attach --session <ref> --file <path> -o json
xwing env handoff create --session <ref> --request-file request.json -o json
xwing env handoff list --session <ref> -o json
xwing env handoff show --session <ref> --id <handoff-id> -o json
xwing env handoff accept --session <ref> --id <handoff-id>
xwing env handoff reject --session <ref> --id <handoff-id> --reason "needs tests"
xwing env handoff supersede --session <ref> --id <handoff-id> --request-file replacement.json --reason "scope changed"
```

The `--session` flag is optional inside a worktree. `--request-file -` reads one
JSON object from stdin. A request carries sender judgment:

```
{
  "intended_role": "reviewer",
  "objective": "Review the cache invalidation change",
  "work_completed": "Implementation and focused tests are committed",
  "work_remaining": "Independent review and the pre-push gate",
  "message_for_next_agent": "Concentrate on concurrent writers",
  "recommended_next_action": "Run the race-focused test first",
  "open_risks": ["The Windows path has not run locally"],
  "open_decisions": [],
  "artifact_references": [
    {"kind": "repository", "repository": "xwing", "path": "internal/env/session.go"}
  ],
  "verification_references": [
    {"system": "pipeline", "reference": "run-example"}
  ],
  "ticket": "project-ref",
  "stage": "review"
}
```

Xwing derives the envelope ID, timestamp, actor, immutable session identity,
repository branches and revisions, and dirty state from the live environment.
`BITWING_AGENT` supplies the family-wide actor name; the operating-system user
is the fallback. The sender records verification references as logical IDs so
the envelope does not copy logs. During a Sparkwing node, Xwing also derives a
reference from `SPARKWING_RUN_ID` and `SPARKWING_NODE_ID`.

Use `attach` to copy a private attachment under the exchange root, then put the
returned `{kind,path}` object in a request. Repository references name
one session member and a relative existing file. Absolute paths, `..` escapes,
missing files, and ambiguous repository names are refused.

Envelope JSON is never edited. Accept, reject, and supersede write one immutable
disposition receipt; acceptance is evidence only, not a work claim or workflow
transition. Superseding creates a new envelope linked to the old one. A
transport can carry the envelope ID, and a tracker can record that pointer,
without either becoming a requirement for ticketless Xwing sessions.
