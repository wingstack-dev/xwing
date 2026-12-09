//go:build !unix

package env

import "testing"

// Process groups and signal delivery are not observable here; for a git blocked on
// an unanswered request, only cancellation causes failure.
func assertKilledByCancellation(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("canceled git call reported success")
	}
}
