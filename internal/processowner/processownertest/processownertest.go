// Package processownertest gates tests on the protected candidate runtime,
// using the same support check the product uses before it executes a candidate.
package processownertest

import (
	"testing"

	"github.com/wingstack-dev/xwing/internal/processowner"
)

// Require skips t when this platform cannot run protected candidates or
// install hooks. Call it first in a test that executes them.
func Require(t testing.TB) {
	t.Helper()
	if err := processowner.Supported(); err != nil {
		t.Skip(err)
	}
}

// Refusal skips t when this platform can run protected candidates and
// otherwise returns the error the product reports instead. Tests use it to
// assert that unsupported platforms refuse execution rather than degrade.
func Refusal(t testing.TB) error {
	t.Helper()
	err := processowner.Supported()
	if err == nil {
		t.Skip("protected candidate runtime is available on this platform")
	}
	return err
}
