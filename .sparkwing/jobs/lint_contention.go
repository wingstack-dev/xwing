package jobs

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	sw "github.com/sparkwing-dev/sparkwing/sparkwing"
)

// lintLockWait bounds the entire lint step. --allow-serial-runners on its own
// waits forever, so one wedged linter anywhere on the machine would pin every gate
// that queues behind it.
const lintLockWait = 5 * time.Minute

// golangciContention is what golangci-lint prints when it gives up on the lock. An
// older binary, or a config that re-enables the default, still produces it, and it
// must not read as a finding.
const golangciContention = "parallel golangci-lint is running"

// lintCommand keeps --allow-serial-runners: without it a run that cannot take the
// box-wide lock retries for 5s and exits, charging a neighbor's build to the change
// under test.
const lintCommand = "golangci-lint run --allow-serial-runners ./..."

// runGolangciLint waits out any other golangci-lint on the box for up to
// lintLockWait. The returned error already reads as a gate failure line.
func runGolangciLint(ctx context.Context) error {
	lintCtx, cancel := context.WithTimeout(ctx, lintLockWait)
	defer cancel()

	start := time.Now()
	_, err := sw.Bash(lintCtx, lintCommand).
		Env("GOLANGCI_LINT_CACHE", filepath.Join(sw.WorkDir(), ".sparkwing", "cache", "golangci-lint")).
		Run()
	if err == nil {
		return nil
	}
	return errors.New(describeLintFailure(lintCtx, time.Since(start), err))
}

// describeLintFailure exists because the bare exec error, "command failed
// (exit 1)", reads as a lint finding in a clean tree. Contention is named only
// where golangci-lint reported it; an expired wait establishes only that the step
// did not finish.
func describeLintFailure(ctx context.Context, waited time.Duration, err error) string {
	var execErr *sw.ExecError
	if errors.As(err, &execErr) && strings.Contains(execErr.Stdout+execErr.Stderr, golangciContention) {
		return "golangci-lint: could not run -- another golangci-lint holds the box-wide " +
			"lock. That is contention, not a finding in this tree."
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Sprintf("golangci-lint: could not run -- no result after %s. Most often "+
			"that is the box-wide golangci-lint lock held by another run; either way "+
			"nothing was learned about this tree.", waited.Round(time.Second))
	}
	return fmt.Sprintf("golangci-lint: %v", err)
}
