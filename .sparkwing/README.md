# .sparkwing/

This directory holds this repo's [sparkwing](https://sparkwing.dev) pipeline
definitions. Pipelines are Go programs registered in `sparkwing.yaml` and run
via `sparkwing run <name>`.

Add a pipeline:

```
sparkwing pipeline new --pipeline <name> --template minimal
```

## Layout

```
.sparkwing/
  sparkwing.yaml      registry of every pipeline (name -> entrypoint)
  jobs/               Go package holding pipeline definitions; scaffold lands one .go file per pipeline
  main.go             thin entrypoint; delegates to sparkwing.Main
  go.mod / go.sum     module + pinned SDK version
  sparkwing-pipeline  cached compiled binary (gitignored, regenerated)
```

## Pipelines

- **gate** - the pre-commit gate. Preflight runs formatting, comment, changelog,
  and surface checks before vet, build, tests, and golangci-lint. The lint job
  declares `.sparkwing/cache/golangci-lint` as a directory cache keyed by `go.sum`.
  Execution stays local through `run.route: local`.
  The `pre_commit` trigger runs the gate through Sparkwing git hooks.

## Agents

This repo uses **sparkwing** for CI/CD (https://sparkwing.dev). Pipelines are Go
programs in `.sparkwing/`. Ask the binary, don't scrape the repo:

- `sparkwing info -o json` -- context: binary, project, next steps (start here)
- `sparkwing commands` -- full CLI surface as JSON (every verb + every flag)
- `sparkwing pipeline list -o json` -- this repo's pipelines
- `sparkwing run <name>` -- run a pipeline
- `sparkwing docs read --topic <slug>` -- offline docs; full corpus: https://sparkwing.dev/llms-full.txt

Refresh this section after major sparkwing upgrades via `sparkwing info --for-agent`.
