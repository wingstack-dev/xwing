package jobs

import (
	"context"

	sw "github.com/sparkwing-dev/sparkwing/sparkwing"

	"github.com/sparkwing-dev/sparks-core/checks"
)

// Gate is xwing's pre-commit pipeline, ordered so the cheapest check fails first:
// gofmt, changelog, surface, vet, build, tests, golangci-lint.
type Gate struct{ sw.Base }

func (p Gate) ShortHelp() string {
	return "pre-commit gate: gofmt -l, check-changelog, check-surface, go vet, go build, go test, golangci-lint"
}

func (p Gate) Help() string { return p.ShortHelp() }

func (Gate) Examples() []sw.Example {
	return []sw.Example{
		{Comment: "Run locally", Command: "sparkwing run gate"},
	}
}

func (Gate) Plan(ctx context.Context, plan *sw.Plan, _ sw.NoInputs, run sw.RunContext) error {
	preflight := sw.Job(plan, "preflight", &gatePreflight{})
	sw.Job(plan, run.Pipeline, &GateJob{}).Needs(preflight).
		Cache(sw.Dir(".sparkwing/cache/golangci-lint", sw.KeyFromFile("go.sum")))
	return nil
}

type gatePreflight struct{ sw.Base }

type GateJob struct{ sw.Base }

// Paths in Bash/Exec are relative to the repo root, not .sparkwing/.
func (j *gatePreflight) Work(w *sw.Work) (*sw.WorkStep, error) {
	fmtStep := sw.Step(w, "gofmt", j.gofmt)
	commentsStep := sw.Step(w, "comments", j.comments).Needs(fmtStep)
	changelogStep := sw.Step(w, "changelog", j.changelog).Needs(commentsStep)
	sw.Step(w, "surface", j.surface).Needs(changelogStep)
	return nil, nil
}

func (j *GateJob) Work(w *sw.Work) (*sw.WorkStep, error) {
	vetStep := sw.Step(w, "vet", j.vet)
	buildStep := sw.Step(w, "build", j.build).Needs(vetStep)
	testStep := sw.Step(w, "test", j.test).Needs(buildStep)
	sw.Step(w, "golangci-lint", j.golangciLint).Needs(testStep)
	return nil, nil
}

func (gatePreflight) gofmt(ctx context.Context) error {
	return sw.Bash(ctx, "gofmt -l .").Env("GOMAXPROCS", "1").MustBeEmpty("gofmt found unformatted files")
}

// commentGatePaths are repo-root-relative, matching checks.Comments' own
// resolution against WorkDir().
var commentGatePaths = []string{"cmd", "internal", ".sparkwing"}

func (gatePreflight) comments(ctx context.Context) error {
	return checks.Comments(ctx, commentGatePaths...)
}

func (gatePreflight) changelog(ctx context.Context) error {
	_, err := sw.Bash(ctx, "bash bin/check-changelog.sh").Run()
	return err
}

func (gatePreflight) surface(ctx context.Context) error {
	_, err := sw.Bash(ctx, "bash bin/check-surface.sh").Env("GOMAXPROCS", "1").Run()
	return err
}

func (GateJob) vet(ctx context.Context) error {
	_, err := sw.Bash(ctx, "go vet ./...").Run()
	return err
}

func (GateJob) build(ctx context.Context) error {
	_, err := sw.Bash(ctx, "go build ./...").Run()
	return err
}

func (GateJob) test(ctx context.Context) error {
	_, err := sw.Bash(ctx, "go test ./...").Run()
	return err
}

// Heaviest check, so it runs last.
func (GateJob) golangciLint(ctx context.Context) error {
	return runGolangciLint(ctx)
}

func init() {
	sw.Register[sw.NoInputs]("Gate", func() sw.Pipeline[sw.NoInputs] { return &Gate{} })
}
