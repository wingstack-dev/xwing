# Contributing to Xwing

Use the prerequisites in the [README](README.md). From the repository root,
build and test the CLI with Go.

```sh
go build ./...
go test ./...
```

If Xwing is already installed, `xwing app commands` lists the tasks declared in
`.xwing-env.yaml`. Run `xwing app build` or `xwing app test` for the matching task.

## Run the gate

The full gate requires Sparkwing, golangci-lint, and the Go version declared in
`.sparkwing/go.mod`. From the repository root, run `sparkwing run gate` or
`xwing app run --command verify`. The gate checks formatting, comments,
changelog, and the surface snapshot before running vet, build, tests, and lint.
For changes to the gate itself, run `go -C .sparkwing test ./...` or
`xwing app run --command test-pipeline`.

## Prepare a change

- Format changed Go files with `gofmt`. Add a regression test for a behavior fix.
- Update the README, embedded docs, or CLI help wherever they describe changed
  behavior. Exercise stateful commands with a temporary home and repositories.
- Add a changelog entry for user-facing changes. Follow
  [VERSIONING.md](VERSIONING.md) for breaking changes and snapshot updates.
- Include the commands you ran and their results when submitting the change.
